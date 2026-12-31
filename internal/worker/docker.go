package worker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// docker is the little of the Engine API the worker needs. Not the CLI: it
// would take an app's secrets from its own environment, where a secret named
// DOCKER_HOST or LD_PRELOAD changes what the CLI does.
type docker struct{ http *http.Client }

const dockerAPI = "http://docker/v1.51"

func newDocker(socket string) *docker {
	return &docker{&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

type dockerError struct {
	status  int
	message string
}

func (e *dockerError) Error() string { return "docker: " + e.message }

func isStatus(err error, status int) bool {
	var e *dockerError
	return errors.As(err, &e) && e.status == status
}

func (d *docker) do(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, dockerAPI+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := d.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var e struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		if json.Unmarshal(b, &e) != nil || e.Message == "" {
			e.Message = res.Status
		}
		return nil, &dockerError{res.StatusCode, e.Message}
	}
	return res, nil
}

// call sends in as JSON and decodes the answer into out. Both may be nil.
func (d *docker) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(b), "application/json"
	}
	res, err := d.do(ctx, method, path, body, contentType)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(res.Body).Decode(out)
}

type (
	m    = map[string]any
	list = []any
)

type containerInfo struct {
	ID           string `json:"Id"`
	Image        string
	RestartCount int
	State        struct {
		Running, Paused, Restarting, OOMKilled bool
		ExitCode                               int
	}
	Config struct {
		Labels map[string]string
		Env    []string
	}
	HostConfig struct {
		CgroupParent     string
		Memory, NanoCpus int64
	}
}

func (d *docker) inspect(ctx context.Context, name string) (*containerInfo, error) {
	c := &containerInfo{}
	if err := d.call(ctx, "GET", "/containers/"+name+"/json", nil, c); err != nil {
		return nil, err
	}
	return c, nil
}

// stop waits up to 10 s for the app to finish, then kills it.
func (d *docker) stop(ctx context.Context, name string) error {
	return ignore(d.call(ctx, "POST", "/containers/"+name+"/stop?t=10", nil, nil), 404)
}

// remove asks again when Docker fails: it does if the container ends just as
// it is killed, and an app would be down until the next round.
func (d *docker) remove(ctx context.Context, name string) error {
	for try := 1; ; try++ {
		err := ignore(d.call(ctx, "DELETE", "/containers/"+name+"?force=1&v=1", nil, nil), 404)
		if try == 3 || !isStatus(err, 500) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (d *docker) ensureNetwork(ctx context.Context, name string) error {
	err := d.call(ctx, "GET", "/networks/"+name, nil, nil)
	if !isStatus(err, 404) {
		return err
	}
	return d.call(ctx, "POST", "/networks/create", m{"Name": name, "Driver": "bridge"}, nil)
}

func (d *docker) removeNetwork(ctx context.Context, name string) error {
	return ignore(d.call(ctx, "DELETE", "/networks/"+name, nil, nil), 404)
}

type imageInfo struct {
	ID      string `json:"Id"`
	Size    int64
	Created time.Time
	Config  struct {
		Env     []string
		Volumes map[string]struct{}
	}
}

func (d *docker) image(ctx context.Context, id string) (*imageInfo, error) {
	i := &imageInfo{}
	if err := d.call(ctx, "GET", "/images/"+id+"/json", nil, i); err != nil {
		return nil, err
	}
	return i, nil
}

func (d *docker) tag(ctx context.Context, id, repo, tag string) error {
	q := url.Values{"repo": {repo}, "tag": {tag}}
	return d.call(ctx, "POST", "/images/"+id+"/tag?"+q.Encode(), nil, nil)
}

// addLayer makes an image of base and the files in the archive, and returns its
// ID. It has no name yet. No program runs for it.
func (d *docker) addLayer(ctx context.Context, base, container string, files io.Reader) (string, error) {
	if err := d.call(ctx, "POST", "/containers/create?name="+container, m{"Image": base}, nil); err != nil {
		return "", err
	}
	defer d.remove(context.WithoutCancel(ctx), container)
	res, err := d.do(ctx, "PUT", "/containers/"+container+"/archive?path=/", files, "application/x-tar")
	if err != nil {
		return "", err
	}
	res.Body.Close()
	var made struct {
		ID string `json:"Id"`
	}
	err = d.call(ctx, "POST", "/commit?container="+container, m{}, &made)
	return made.ID, err
}

func (d *docker) removeImage(ctx context.Context, ref string) error {
	return ignore(d.call(ctx, "DELETE", "/images/"+ref, nil, nil), 404)
}

// apps/<name>:<version> of every image that has such a name.
func (d *docker) appImages(ctx context.Context) ([]string, error) {
	return d.tags(ctx, "apps/*", "apps/")
}

// tags returns the names of images that match a pattern and begin with prefix.
func (d *docker) tags(ctx context.Context, pattern, prefix string) ([]string, error) {
	var images []struct{ RepoTags []string }
	q := url.Values{"filters": {`{"reference":["` + pattern + `"]}`}}
	if err := d.call(ctx, "GET", "/images/json?"+q.Encode(), nil, &images); err != nil {
		return nil, err
	}
	var tags []string
	for _, i := range images {
		for _, t := range i.RepoTags {
			if strings.HasPrefix(t, prefix) {
				tags = append(tags, t)
			}
		}
	}
	return tags, nil
}

// pruneNameless removes the images without a name that no container uses.
func (d *docker) pruneNameless(ctx context.Context) error {
	q := url.Values{"filters": {`{"dangling":["true"]}`}}
	return d.call(ctx, "POST", "/images/prune?"+q.Encode(), nil, nil)
}

func (d *docker) load(ctx context.Context, archive io.Reader) error {
	res, err := d.do(ctx, "POST", "/images/load?quiet=1", archive, "application/x-tar")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	dec := json.NewDecoder(res.Body)
	for {
		var line struct{ Error string }
		if err := dec.Decode(&line); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if line.Error != "" {
			return errors.New("docker: " + line.Error)
		}
	}
}

// logs returns the last lines of a container's output, at most max bytes.
func (d *docker) logs(ctx context.Context, name string, lines int, max int64) (string, error) {
	res, err := d.do(ctx, "GET", fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&tail=%d", name, lines), nil, "")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	t := &tail{max: int(max)}
	// Each chunk has a header of 8 bytes: the stream, three zeros, the length.
	var header [8]byte
	for {
		if _, err := io.ReadFull(res.Body, header[:]); err == io.EOF {
			return t.String(), nil
		} else if err != nil {
			return t.String(), err
		}
		if _, err := io.CopyN(t, res.Body, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return t.String(), err
		}
	}
}

func ignore(err error, status int) error {
	if isStatus(err, status) {
		return nil
	}
	return err
}

// tail keeps the last max bytes written to it.
type tail struct {
	max int
	buf []byte
	cut bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*t.max {
		t.trim()
	}
	return len(p), nil
}

func (t *tail) trim() {
	if len(t.buf) > t.max {
		t.buf, t.cut = append([]byte(nil), t.buf[len(t.buf)-t.max:]...), true
	}
}

func (t *tail) String() string {
	t.trim()
	s := strings.ToValidUTF8(string(t.buf), "\uFFFD")
	if t.cut {
		s = "[earlier output cut]\n" + s
	}
	return s
}
