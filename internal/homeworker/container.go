package homeworker

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
)

const (
	slice        = "appshome.slice" // of all apps and builds together
	labelApp     = "apps.home"
	labelVersion = "apps.home.version"
	labelSecrets = "apps.home.secrets" // the digest of the set that it has
	labelImage   = "apps.home.image"   // of all images that were built here: see build.sh
	ordinary     = "10001:10001"       // for an image that wants to be root
)

var dns = list{"1.1.1.1", "9.9.9.9"} // as in the rule

// limits are those for all together, with the defaults filled in.
func (w *Worker) limits(c *Config) (memory int64, processors float64) {
	memory, processors = c.MemoryMB<<20, c.Processors
	if memory == 0 {
		memory = w.memory / 2
	}
	if processors == 0 {
		processors = float64(max(1, runtime.NumCPU()-1))
	}
	return memory, processors
}

// confineAll sets the limits for all together, which hold at once. They are in the
// kernel's hands, and gone after a reboot.
func (w *Worker) confineAll(ctx context.Context) error {
	memory, processors := w.limits(w.owners())
	return w.limit(ctx, memory, processors)
}

func (w *Worker) slice(ctx context.Context, memory int64, processors float64) error {
	// Starting it again does nothing.
	for _, args := range [][]string{
		{"start", slice},
		{"set-property", "--runtime", slice, fmt.Sprintf("MemoryMax=%d", memory), "MemorySwapMax=0", fmt.Sprintf("CPUQuota=%.0f%%", processors*100), "CPUWeight=50", "TasksMax=8192"},
	} {
		if out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("setting the limits for all apps: %w: %.300s", err, out)
		}
	}
	// A limit that doesn't hold would be worse than an error.
	b, err := os.ReadFile(filepath.Join(w.set.Cgroups, slice, "memory.max"))
	if err != nil {
		return fmt.Errorf("the limits for all apps don't hold: %w", err)
	}
	if got, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err != nil || got > memory {
		return fmt.Errorf("the limits for all apps don't hold: the memory limit is %s", strings.TrimSpace(string(b)))
	}
	return nil
}

// network makes the app's own, with the bridge that the rule knows it by.
func (w *Worker) network(ctx context.Context, name, bridge string) error {
	const option = "com.docker.network.bridge.name"
	var there struct {
		Driver  string
		Options map[string]string
	}
	err := w.docker.Call(ctx, "GET", "/networks/"+name, nil, &there)
	if docker.IsStatus(err, http.StatusNotFound) {
		return w.docker.Call(ctx, "POST", "/networks/create", m{"Name": name, "Driver": "bridge", "EnableIPv6": false, "Options": m{option: bridge}, "Labels": m{labelApp: ""}}, nil)
	}
	if err == nil && (there.Driver != "bridge" || there.Options[option] != bridge) {
		return fmt.Errorf("Docker's network %s isn't ours: the firewall rule wouldn't see it. Remove it", name)
	}
	return err
}

// start replaces the app's container. Everything that confines it is decided here,
// nothing by the order or the image.
func (w *Worker) start(ctx context.Context, e *entry, version int, secrets map[string]string) error {
	a := w.get(e)
	v := a.Versions[version]
	if v == nil {
		return refuse(http.StatusNotFound, "version %d is no longer here", version)
	}
	digest := ""
	if set, err := w.sealedSet(a.Name); err != nil {
		return err
	} else if set != nil {
		digest = set.Digest()
	}
	if err := w.halt(ctx, e); err != nil {
		return err
	}
	// Before the owner's file is looked at, which may change from here on.
	w.mu.Lock()
	w.mark(e, false)
	w.mu.Unlock()
	name := containerName(a.Name)
	if err := errors.Join(w.ready(ctx), w.confineAll(ctx), w.network(ctx, name, bridge(a.Name))); err != nil {
		return err
	}
	env := []string{"PORT=8080"}
	for k, value := range secrets {
		env = append(env, k+"="+value)
	}
	c := w.owners()
	memory, _ := w.limits(c)
	memory = min(memory, c.AppMemoryMB<<20)
	if err := w.docker.Call(ctx, "POST", "/containers/create?name="+name, m{
		"Image":        v.Image,
		"User":         v.User,
		"Hostname":     a.Name,
		"Env":          env,
		"Labels":       m{labelApp: a.Name, labelVersion: strconv.Itoa(version), labelSecrets: digest},
		"ExposedPorts": m{},
		"Healthcheck":  m{"Test": list{"NONE"}},
		"HostConfig": m{
			"ReadonlyRootfs": true,
			"CapDrop":        list{"ALL"},
			"SecurityOpt":    list{"no-new-privileges"},
			"Memory":         memory,
			"MemorySwap":     memory,
			"NanoCpus":       int64(1e9),
			"PidsLimit":      256,
			"OomScoreAdj":    500, // what else the computer does goes first
			"CgroupParent":   slice,
			"Tmpfs":          m{"/tmp": "size=64m,mode=1777"},
			"Binds":          list{w.dataDir(a.Name) + ":/data"},
			"Dns":            dns, // else Docker asks the computer's, which is outside the rule
			"NetworkMode":    name,
			// Docker starts none by itself: after a reboot, the rule comes first.
			"RestartPolicy": m{"Name": "no"},
			"LogConfig":     m{"Type": "json-file", "Config": m{"max-size": "5m", "max-file": "2"}},
		},
	}, nil); err != nil {
		return err
	}
	// As late as possible.
	if err := w.guard(ctx); err != nil {
		return err
	}
	if err := w.docker.Call(ctx, "POST", "/containers/"+name+"/start", nil, nil); err != nil {
		return err
	}
	return w.findAddress(ctx, e)
}

// findAddress notes where the app's container is, for its visits.
func (w *Worker) findAddress(ctx context.Context, e *entry) error {
	name := containerName(e.name)
	var c struct {
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	if err := w.docker.Call(ctx, "GET", "/containers/"+name+"/json", nil, &c); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	e.addr = ""
	if ip := c.NetworkSettings.Networks[name].IPAddress; ip != "" {
		e.addr = ip + ":" + w.port
	}
	return nil
}

func (w *Worker) halt(ctx context.Context, e *entry) error {
	w.mu.Lock()
	e.addr = ""
	w.mu.Unlock()
	name := containerName(e.name)
	if err := w.docker.Stop(ctx, name); err != nil {
		return err
	}
	return w.docker.Remove(ctx, name)
}

// waitReady returns when the app answers over HTTP, whatever the answer is.
func (w *Worker) waitReady(ctx context.Context, e *entry) error {
	deadline := time.Now().Add(startWithin)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for {
		w.mu.Lock()
		addr := e.addr
		w.mu.Unlock()
		if addr != "" {
			if res, err := client.Get("http://" + addr + "/"); err == nil {
				res.Body.Close()
				return nil
			}
		}
		c, err := w.docker.Inspect(ctx, containerName(e.name))
		if err != nil {
			return err
		}
		if c.State.OOMKilled {
			return errors.New("the app ran out of memory while starting")
		}
		if !c.State.Running {
			return fmt.Errorf("the app exited while starting, with code %d", c.State.ExitCode)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the app didn't answer on port 8080 within %s: it must listen on 0.0.0.0:$PORT", startWithin)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// userOf says as whom an image runs: as what it says, but never as root. In the
// cloud root inside gVisor is nobody outside it. Here it would be root's number on the
// computer. So a name is looked up now, and only the number is used.
func (w *Worker) userOf(ctx context.Context, i *imageInfo) (string, error) {
	user, group, _ := strings.Cut(i.Config.User, ":")
	if user == "" {
		return ordinary, nil
	}
	if s := numbers(user, group); s != "" {
		return s, nil
	}
	const name = lookContainer // never started, and one at a time: see builds
	if err := w.docker.Remove(ctx, name); err != nil {
		return "", err
	}
	if err := w.docker.Call(ctx, "POST", "/containers/create?name="+name, m{"Image": i.ID, "Cmd": list{"none"}, "HostConfig": m{"NetworkMode": "none"}}, nil); err != nil {
		return "", err
	}
	defer w.docker.Remove(context.WithoutCancel(ctx), name)
	res, err := w.docker.Do(ctx, "GET", "/containers/"+name+"/archive?"+url.Values{"path": {"/etc/passwd"}}.Encode(), nil, "")
	if docker.IsStatus(err, http.StatusNotFound) {
		return ordinary, nil
	} else if err != nil {
		return "", err
	}
	defer res.Body.Close()
	in := tar.NewReader(io.LimitReader(res.Body, 1<<20))
	if h, err := in.Next(); err != nil || h.Typeflag != tar.TypeReg {
		return ordinary, nil
	}
	for lines := bufio.NewScanner(in); lines.Scan(); {
		if f := strings.Split(lines.Text(), ":"); len(f) >= 4 && f[0] == user {
			if s := numbers(f[2], f[3]); s != "" {
				return s, nil
			}
			break
		}
	}
	return ordinary, nil
}

// numbers is "" unless user is a number. Nobody gets root's.
func numbers(user, group string) string {
	u, err := strconv.ParseUint(user, 10, 31)
	if err != nil {
		return ""
	}
	if u == 0 {
		return ordinary
	}
	g, err := strconv.ParseUint(group, 10, 31)
	if err != nil || g == 0 {
		g = u
	}
	return fmt.Sprintf("%d:%d", u, g)
}

// rule is the one that should hold now.
func (w *Worker) rule() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return rule(w.config, w.allowed(w.config))
}

// errGone ends a build that may have got past the rule.
var errGone = errors.New("the computer's firewall rule was away for a moment: try again")

// guard sees that the rule holds. Without it no app and no build runs.
func (w *Worker) guard(ctx context.Context) error {
	gone := false
	// What ran may have used the moment, and the rule looks only at new connections.
	// See tend.
	away := func() {
		gone = true
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.stop != nil && w.building {
			w.stop(errGone)
		}
		for _, e := range w.apps {
			w.mark(e, true)
		}
	}
	err := w.fence.keep(ctx, w.rule, away)
	if err != nil {
		away()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if (err == nil) != (w.closed == nil) || gone && err == nil {
		w.log.Info("the firewall rule", "holds", err == nil, "was gone", gone, "err", err)
	}
	w.closed = err
	return err
}

// mark notes whether an app has to start again, also for a later process. It needs w.mu.
func (w *Worker) mark(e *entry, stale bool) {
	if e.app.Stale == stale {
		return
	}
	// It counts even if it can't be written. If that was false, the app starts once
	// more than it has to.
	e.app.Stale = stale
	if err := files.WriteJSON(filepath.Join(w.appDir(e.name), "app.json"), &e.app); err != nil {
		w.log.Warn("noting that an app has to start again", "app", e.name, "err", err)
	}
}

// allowed are the exceptions that count: not those of an app that was deleted, until
// the owner has taken them out of the file. Call it with w.mu held.
func (w *Worker) allowed(c *Config) (all []Allow) {
	for _, a := range c.Allow {
		over := false
		for _, x := range w.ended {
			over = over || x == a
		}
		if !over {
			all = append(all, a)
		}
	}
	return all
}

type imageInfo struct {
	ID       string `json:"Id"`
	RepoTags []string
	Size     int64
	Config   struct {
		User    string
		Volumes map[string]struct{}
	}
}

func (w *Worker) image(ctx context.Context, id string) (*imageInfo, error) {
	i := &imageInfo{}
	return i, w.docker.Call(ctx, "GET", "/images/"+id+"/json", nil, i)
}

// tidy ends, once, what an earlier process was building: it would go on without its
// limits.
func (w *Worker) tidy(ctx context.Context) {
	if w.tidied || !w.builds.TryLock() {
		return // if a build of this process runs, later
	}
	defer w.builds.Unlock()
	// Without an answer from Docker, ready says so.
	w.tidied = errors.Join(w.docker.Remove(ctx, buildContainer), w.docker.Remove(ctx, lookContainer)) == nil
}

// sweepImages removes those that no app has, as an earlier process was ended. Builds and
// deployments get their turn between two of them.
func (w *Worker) sweepImages(ctx context.Context) error {
	tried := map[string]bool{}
	var problems []error
	for {
		ref, err := w.unwanted(ctx, tried)
		if ref == "" {
			return errors.Join(append(problems, err)...)
		}
		tried[ref] = true
		problems = append(problems, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// unwanted removes one image that no app has and that wasn't tried, and returns it. It
// looks only at images that were built here: the computer's owner has others.
func (w *Worker) unwanted(ctx context.Context, tried map[string]bool) (ref string, err error) {
	w.builds.Lock()
	defer w.builds.Unlock()
	var all []imageInfo
	if err := w.docker.Call(ctx, "GET", "/images/json?"+url.Values{"filters": {`{"label":["` + labelImage + `"]}`}}.Encode(), nil, &all); err != nil {
		return "", err
	}
	wanted := map[string]bool{}
	w.mu.Lock()
	for _, e := range w.apps {
		for n := range e.app.Versions {
			wanted[imageName(e.name, n)] = true
		}
		if e.deploy != nil { // it may have its image, and not be noted yet
			wanted[imageName(e.name, e.deploy.Version)] = true
		}
	}
	w.mu.Unlock()
	for _, i := range all {
		names := i.RepoTags
		if len(names) == 0 {
			names = []string{i.ID}
		}
		for _, name := range names {
			ours := name == i.ID || strings.HasPrefix(name, "apps-home/") && !wanted[name]
			if ours && !tried[name] {
				return name, w.docker.RemoveImage(ctx, name)
			}
		}
	}
	return "", nil
}

// dropNameless removes an image that no app has. By its ID alone, another app's with
// the same content would go too.
func (w *Worker) dropNameless(ctx context.Context, id string) {
	if i, err := w.image(ctx, id); err != nil || len(i.RepoTags) > 0 {
		return
	}
	if err := w.docker.RemoveImage(ctx, id); err != nil {
		w.log.Warn("removing an image", "err", err)
	}
}
