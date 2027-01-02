// Package docker is the little of Docker's Engine API that the workers need.
package docker

import (
	"bufio"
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

// Client talks to Docker. Not through the CLI: it would take an app's secrets from its own environment, where a secret named
// DOCKER_HOST or LD_PRELOAD changes what the CLI does.
type Client struct {
	http         *http.Client
	base, socket string
}

// New takes the version of the API to speak, such as "v1.51".
func New(socket, api string) *Client {
	return &Client{base: "http://docker/" + api, socket: socket, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

// Error is a refusal of Docker's.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return "docker: " + e.Message }

func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

func (d *Client) Do(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, body)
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
		return nil, &Error{res.StatusCode, e.Message}
	}
	return res, nil
}

// Call sends in as JSON and decodes the answer into out. Both may be nil.
func (d *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(b), "application/json"
	}
	res, err := d.Do(ctx, method, path, body, contentType)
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

type m = map[string]any

// Container is what the workers look at of one.
type Container struct {
	ID           string `json:"Id"`
	Image        string
	RestartCount int
	State        struct {
		Running, Paused, Restarting, OOMKilled bool
		ExitCode                               int
		StartedAt                              string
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

func (d *Client) Inspect(ctx context.Context, name string) (*Container, error) {
	c := &Container{}
	if err := d.Call(ctx, "GET", "/containers/"+name+"/json", nil, c); err != nil {
		return nil, err
	}
	return c, nil
}

// Stop waits up to 10 s for the app to finish, then kills it.
func (d *Client) Stop(ctx context.Context, name string) error {
	return Ignore(d.Call(ctx, "POST", "/containers/"+name+"/stop?t=10", nil, nil), 404)
}

// Remove asks again when Docker fails: it does if the container ends just as
// it is killed, and an app would be down until the next round.
func (d *Client) Remove(ctx context.Context, name string) error {
	for try := 1; ; try++ {
		err := Ignore(d.Call(ctx, "DELETE", "/containers/"+name+"?force=1&v=1", nil, nil), 404)
		if try == 3 || !IsStatus(err, 500) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (d *Client) EnsureNetwork(ctx context.Context, name string) error {
	err := d.Call(ctx, "GET", "/networks/"+name, nil, nil)
	if !IsStatus(err, 404) {
		return err
	}
	return d.Call(ctx, "POST", "/networks/create", m{"Name": name, "Driver": "bridge"}, nil)
}

func (d *Client) RemoveNetwork(ctx context.Context, name string) error {
	return Ignore(d.Call(ctx, "DELETE", "/networks/"+name, nil, nil), 404)
}

// Image is what the workers look at of one.
type Image struct {
	ID      string `json:"Id"`
	Size    int64
	Created time.Time
	Config  struct {
		Env     []string
		Volumes map[string]struct{}
	}
}

func (d *Client) Image(ctx context.Context, id string) (*Image, error) {
	i := &Image{}
	if err := d.Call(ctx, "GET", "/images/"+id+"/json", nil, i); err != nil {
		return nil, err
	}
	return i, nil
}

func (d *Client) Tag(ctx context.Context, id, repo, tag string) error {
	q := url.Values{"repo": {repo}, "tag": {tag}}
	return d.Call(ctx, "POST", "/images/"+id+"/tag?"+q.Encode(), nil, nil)
}

// AddLayer makes an image of base and the files in the archive, and returns its
// ID. It has no name yet. No program runs for it.
func (d *Client) AddLayer(ctx context.Context, base, container string, files io.Reader) (string, error) {
	if err := d.Call(ctx, "POST", "/containers/create?name="+container, m{"Image": base}, nil); err != nil {
		return "", err
	}
	defer d.Remove(context.WithoutCancel(ctx), container)
	res, err := d.Do(ctx, "PUT", "/containers/"+container+"/archive?path=/", files, "application/x-tar")
	if err != nil {
		return "", err
	}
	res.Body.Close()
	var made struct {
		ID string `json:"Id"`
	}
	err = d.Call(ctx, "POST", "/commit?container="+container, m{}, &made)
	return made.ID, err
}

func (d *Client) RemoveImage(ctx context.Context, ref string) error {
	return Ignore(d.Call(ctx, "DELETE", "/images/"+ref, nil, nil), 404)
}

// Tags returns the names of images that match a pattern and begin with prefix.
func (d *Client) Tags(ctx context.Context, pattern, prefix string) ([]string, error) {
	var images []struct{ RepoTags []string }
	q := url.Values{"filters": {`{"reference":["` + pattern + `"]}`}}
	if err := d.Call(ctx, "GET", "/images/json?"+q.Encode(), nil, &images); err != nil {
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

// PruneNameless removes the images without a name that no container uses.
func (d *Client) PruneNameless(ctx context.Context) error {
	q := url.Values{"filters": {`{"dangling":["true"]}`}}
	return d.Call(ctx, "POST", "/images/prune?"+q.Encode(), nil, nil)
}

func (d *Client) Load(ctx context.Context, archive io.Reader) error {
	res, err := d.Do(ctx, "POST", "/images/load?quiet=1", archive, "application/x-tar")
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

// Logs returns the last lines of a container's output, at most max bytes.
func (d *Client) Logs(ctx context.Context, name string, lines int, max int64) (string, error) {
	res, err := d.Do(ctx, "GET", fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&tail=%d", name, lines), nil, "")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	t := &Tail{Max: int(max)}
	err = split(res.Body, t, t)
	return t.String(), err
}

// split takes apart what a container wrote to its two outputs.
func split(r io.Reader, stdout, stderr io.Writer) error {
	// Each chunk has a header of 8 bytes: the stream, three zeros, the length.
	var header [8]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		to := stdout
		if header[0] == 2 {
			to = stderr
		}
		if _, err := io.CopyN(to, r, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return err
		}
	}
}

// Attached is a container's input and both outputs.
type Attached struct {
	conn net.Conn
	r    *bufio.Reader
}

// Attach connects to a container that hasn't been started yet, and so misses nothing.
func (d *Client) Attach(ctx context.Context, name string) (*Attached, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", d.socket)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req, err := http.NewRequest("POST", d.base+"/containers/"+name+"/attach?stream=1&stdin=1&stdout=1&stderr=1", nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	req.Header = http.Header{"Connection": {"Upgrade"}, "Upgrade": {"tcp"}}
	r := bufio.NewReader(conn)
	if err = req.Write(conn); err == nil {
		var res *http.Response
		if res, err = http.ReadResponse(r, req); err == nil && res.StatusCode != http.StatusSwitchingProtocols {
			err = &Error{res.StatusCode, "attaching: " + res.Status}
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &Attached{conn, r}, nil
}

// Send writes the container's input, and ends it.
func (a *Attached) Send(in io.Reader) error {
	_, err := io.Copy(a.conn, in)
	return errors.Join(err, a.conn.(*net.UnixConn).CloseWrite())
}

// Receive returns when the container has ended.
func (a *Attached) Receive(stdout, stderr io.Writer) error { return split(a.r, stdout, stderr) }

func (a *Attached) Close() error { return a.conn.Close() }

// Ignore drops a refusal with this status.
func Ignore(err error, status int) error {
	if IsStatus(err, status) {
		return nil
	}
	return err
}

// Tail keeps the last Max bytes written to it.
type Tail struct {
	Max int
	buf []byte
	cut bool
}

func (t *Tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*t.Max {
		t.trim()
	}
	return len(p), nil
}

func (t *Tail) trim() {
	if len(t.buf) > t.Max {
		t.buf, t.cut = append([]byte(nil), t.buf[len(t.buf)-t.Max:]...), true
	}
}

func (t *Tail) String() string {
	t.trim()
	s := strings.ToValidUTF8(string(t.buf), "\uFFFD")
	if t.cut {
		s = "[earlier output cut]\n" + s
	}
	return s
}
