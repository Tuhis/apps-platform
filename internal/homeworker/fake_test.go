package homeworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocker has as much of Docker as an app's life takes. An image's name decides what
// its containers do: "good" ones answer, "bad" ones write to /data and end with code 3.
// What the real one does with our orders is for nixos/tests/home.nix.
type fakeDocker struct {
	mu         sync.Mutex
	containers map[string]*fakeContainer
	networks   map[string]map[string]any
	info       map[string]any
	removed    []string         // images
	images     []map[string]any // that are there, by what is asked with a label
	slow       chan struct{}    // it holds up what is asked about images until this is closed
	stuck      bool             // it doesn't stop containers
	starts     int
}

type fakeContainer struct {
	ID, Started string
	Running     bool
	Paused      bool
	Code        int
	Order       struct {
		Image, User string
		Env         []string
		Labels      map[string]string
		HostConfig  map[string]any
	}
	raw map[string]any
}

func (d *fakeDocker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if d.slow != nil && strings.Contains(r.URL.Path, "/images/") {
		select {
		case <-d.slow:
		case <-r.Context().Done():
			return
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1.44/"), "/")
	no := func() { rw.WriteHeader(404); io.WriteString(rw, `{"message":"none"}`) }
	var c *fakeContainer
	if path[0] == "containers" && len(path) > 1 && path[1] != "create" {
		if c = d.containers[path[1]]; c == nil {
			no()
			return
		}
	}
	switch what := r.Method + " " + path[0] + " " + path[len(path)-1]; {
	case what == "GET info info":
		json.NewEncoder(rw).Encode(d.info)
	case path[0] == "networks" && r.Method == "GET":
		if n := d.networks[path[1]]; n != nil {
			json.NewEncoder(rw).Encode(n)
		} else {
			no()
		}
	case path[0] == "networks" && r.Method == "POST":
		var n map[string]any
		json.NewDecoder(r.Body).Decode(&n)
		d.networks[n["Name"].(string)] = n
		io.WriteString(rw, "{}")
	case path[0] == "networks":
		delete(d.networks, path[1])
	case what == "POST containers create":
		c = &fakeContainer{ID: fmt.Sprintf("id%d", len(d.containers)+d.starts)}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &c.Order)
		json.Unmarshal(b, &c.raw)
		d.containers[r.URL.Query().Get("name")] = c
		io.WriteString(rw, "{}")
	case what == "POST containers start":
		d.starts++
		c.Started, c.Running = time.Now().Format(time.RFC3339Nano), true
		if c.Order.Image == "bad" {
			data, _, _ := strings.Cut(c.Order.HostConfig["Binds"].([]any)[0].(string), ":")
			os.WriteFile(filepath.Join(data, "notes"), []byte("spoiled"), 0o600)
			c.Running, c.Code = false, 3
		}
	case what == "POST containers pause" || what == "POST containers unpause":
		c.Paused = path[2] == "pause"
	case what == "POST containers stop" && d.stuck:
		rw.WriteHeader(500)
	case what == "POST containers stop":
		c.Running = false
	case what == "GET containers json":
		ip := ""
		if c.Running {
			ip = "127.0.0.1"
		}
		json.NewEncoder(rw).Encode(map[string]any{"Id": c.ID, "State": map[string]any{"Running": c.Running, "Paused": c.Paused, "ExitCode": c.Code, "StartedAt": c.Started},
			"Config": map[string]any{"Labels": c.Order.Labels}, "HostConfig": map[string]any{},
			"NetworkSettings": map[string]any{"Networks": map[string]any{path[1]: map[string]any{"IPAddress": ip}}}})
	case what == "GET containers logs":
		rw.Write(append([]byte{2, 0, 0, 0, 0, 0, 0, 6}, "output"...))
	case path[0] == "containers" && r.Method == "DELETE":
		delete(d.containers, path[1])
	case what == "GET images json" && len(path) == 2 && strings.Contains(r.URL.Query().Get("filters"), "label"):
		json.NewEncoder(rw).Encode(d.images)
	case path[0] == "images" && r.Method == "DELETE":
		d.removed = append(d.removed, strings.Join(path[1:], "/"))
	case path[0] == "images" || path[0] == "containers":
		io.WriteString(rw, "{}")
	default:
		no()
	}
}

func (d *fakeDocker) get(app string) *fakeContainer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.containers[containerName(app)]
}

// fakeNft is a table that can be taken away.
type fakeNft struct {
	mu     sync.Mutex
	text   string
	broken bool
	loads  int
}

func (n *fakeNft) run(_ context.Context, stdin string, args ...string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.broken {
		return "", errors.New("nft doesn't work")
	}
	if args[0] == "list" {
		if n.text == "" {
			return "", errors.New("no such table")
		}
		return n.text, nil
	}
	n.text, n.loads = stdin, n.loads+1
	return "", nil
}

type env struct {
	*Worker
	t      *testing.T
	docker *fakeDocker
	nft    *fakeNft
	set    Settings
	image  string // that the next build makes
}

func setup(t *testing.T) *env {
	t.Helper()
	t.Parallel()
	dir, err := os.MkdirTemp("", "hw") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{t: t, image: "good", nft: &fakeNft{}, docker: &fakeDocker{containers: map[string]*fakeContainer{}, networks: map[string]map[string]any{},
		info: map[string]any{"OSType": "linux", "CgroupDriver": "systemd", "CgroupVersion": "2", "MemoryLimit": true, "PidsLimit": true, "CPUCfsQuota": true, "SecurityOptions": []string{"name=seccomp,profile=builtin"}, "DockerRootDir": dir}}}
	in, err := net.Listen("unix", dir+"/d.sock")
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: e.docker}
	go s.Serve(in)
	t.Cleanup(func() { s.Close() })
	app := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(rw, "%s %s %s", r.Host, r.URL.Path, r.Header.Get("X-Apps-User"))
	}))
	t.Cleanup(app.Close)
	e.set = Settings{Dir: dir + "/state", File: dir + "/config.toml", Socket: dir + "/d.sock", Cgroups: dir, Version: "test", Every: time.Second}
	_, port, _ := net.SplitHostPort(app.Listener.Addr().String())
	e.restart(port)
	return e
}

// restart is a new process, on the same state.
func (e *env) restart(port string) {
	e.t.Helper()
	w, err := New(e.set, slog.New(slog.DiscardHandler))
	if err != nil {
		e.t.Fatal(err)
	}
	w.port, w.fence.run = port, e.nft.run
	w.limit = func(context.Context, int64, float64) error { return nil }
	w.make = func(context.Context, string, io.Writer) (*Version, error) {
		if e.image == "" {
			return nil, errors.New("the build failed")
		}
		return &Version{Image: e.image, User: ordinary, Size: 1}, nil
	}
	w.disk, w.cache = e.set.Dir, 0
	e.Worker = w
}

func (e *env) config(text string) {
	e.t.Helper()
	if err := os.WriteFile(e.set.File, []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// publish waits for the end of a deployment.
func (e *env) publish(app string, version int, image string) *Deployment {
	e.t.Helper()
	e.image = image
	if err := e.Deploy(e.t.Context(), app, version, strings.NewReader("source")); err != nil {
		e.t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		d, err := e.deployment(app, version)
		if err != nil {
			e.t.Fatal(err)
		}
		if d.done() {
			return d
		}
		if time.Now().After(end) {
			e.t.Fatal("the deployment doesn't end: ", d.State)
		}
	}
}

func (e *env) live(app string, version int) {
	e.t.Helper()
	if d := e.publish(app, version, "good"); d.State != "live" {
		e.t.Fatalf("%+v", d)
	}
}

func (e *env) notes(app string) string {
	b, _ := os.ReadFile(filepath.Join(e.dataDir(app), "notes"))
	return string(b)
}

func (e *env) ask(method, path, body string) (int, string) {
	e.t.Helper()
	rw := httptest.NewRecorder()
	e.Orders().ServeHTTP(rw, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rw.Code, rw.Body.String()
}

func has(list any, want string) bool {
	all, _ := list.([]any)
	return slices.Contains(all, any(want))
}
