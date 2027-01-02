package homeworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

// Orders is the API for the publisher. Only it gets here: see internal/home. It is
// the part of the worker's (internal/worker/api.go) that makes sense at home. An order
// that says more than it may is refused, so that the publisher learns that it
// isn't followed.
func (w *Worker) Orders() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, h func(http.ResponseWriter, *http.Request) (any, error), query ...string) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			var answer any
			err := onlyKnown(r, query)
			if err == nil {
				answer, err = h(rw, r)
			}
			if err != nil {
				w.fail(rw, r, err)
			} else if answer != nil {
				reply(rw, http.StatusOK, answer)
			}
		})
	}
	ok := m{"ok": true}

	handle("GET /v1/apps", func(http.ResponseWriter, *http.Request) (any, error) { return w.state(), nil })
	// The body is the source, a .tar.gz.
	handle("PUT /v1/apps/{app}/deployments/{version}", func(rw http.ResponseWriter, r *http.Request) (any, error) {
		version, err := number(r.PathValue("version"))
		if err != nil {
			return nil, err
		}
		if err := w.Deploy(r.Context(), r.PathValue("app"), version, r.Body); err != nil {
			return nil, err
		}
		reply(rw, http.StatusAccepted, ok)
		return nil, nil
	})
	handle("GET /v1/apps/{app}/deployments/{version}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		version, err := number(r.PathValue("version"))
		if err != nil {
			return nil, err
		}
		return w.deployment(r.PathValue("app"), version)
	})
	handle("POST /v1/apps/{app}/rollback/{version}", func(rw http.ResponseWriter, r *http.Request) (any, error) {
		version, err := number(r.PathValue("version"))
		if err != nil {
			return nil, err
		}
		output, err := w.Rollback(detached(r), r.PathValue("app"), version)
		if err != nil && output != "" {
			reply(rw, http.StatusUnprocessableEntity, m{"error": err.Error(), "output": output})
			return nil, nil
		}
		return ok, err
	})
	handle("POST /v1/apps/{app}/stop", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok, w.Stop(detached(r), r.PathValue("app"))
	})
	handle("POST /v1/apps/{app}/start", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok, w.Start(detached(r), r.PathValue("app"))
	})
	handle("DELETE /v1/apps/{app}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok, w.Delete(detached(r), r.PathValue("app"))
	})
	handle("GET /v1/usage", func(http.ResponseWriter, *http.Request) (any, error) { return w.usage() })
	// The body is a sealed.Set.
	handle("PUT /v1/apps/{app}/secrets", func(rw http.ResponseWriter, r *http.Request) (any, error) {
		set := &sealed.Set{}
		if err := decode(rw, r, sealed.Max*(maxSecret+sealed.Overhead)*4/3+64<<10, set); err != nil {
			return nil, refuse(http.StatusBadRequest, "not a set of sealed secrets")
		}
		problem, err := w.SetSecrets(detached(r), r.PathValue("app"), set)
		if err != nil {
			return nil, err
		}
		answer := m{"revision": set.Revision, "started": problem == nil}
		if problem != nil {
			answer["error"] = problem.Error()
		}
		return answer, nil
	})
	handle("POST /v1/apps/{app}/secrets/seal", func(rw http.ResponseWriter, r *http.Request) (any, error) {
		var order struct {
			Key      string
			Revision int64 // for secrets that aren't sealed yet, which there never are here
		}
		if err := decode(rw, r, 4<<10, &order); err != nil {
			return nil, refuse(http.StatusBadRequest, "not an order to seal secrets")
		}
		set, err := w.Seal(r.PathValue("app"), order.Key)
		if err != nil {
			return nil, err
		}
		return set, nil
	})
	handle("GET /v1/apps/{app}/logs", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		lines := 200
		if s := r.URL.Query().Get("lines"); s != "" {
			n, err := number(s)
			if err != nil || n > 5000 {
				return nil, refuse(http.StatusBadRequest, "bad number of lines")
			}
			lines = n
		}
		return w.logs(r.Context(), r.PathValue("app"), lines)
	}, "lines")
	mux.HandleFunc("GET /v1/apps/{app}/data", func(rw http.ResponseWriter, r *http.Request) {
		begun := false
		err := w.Export(r.Context(), r.PathValue("app"), func() io.Writer {
			begun = true
			rw.Header().Set("Content-Type", "application/x-tar")
			return rw
		})
		if err != nil && begun {
			panic(http.ErrAbortHandler) // so that the caller sees it broke off
		} else if err != nil {
			w.fail(rw, r, err)
		}
	})
	return mux
}

func onlyKnown(r *http.Request, query []string) error {
	for key := range r.URL.Query() {
		if !slices.Contains(query, key) {
			return refuse(http.StatusBadRequest, "an order here can't say %.40q: only the computer's owner decides that", key)
		}
	}
	return nil
}

func decode(rw http.ResponseWriter, r *http.Request, most int64, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(rw, r.Body, most))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("more after the end")
	}
	return nil
}

// detached outlives the request: a change that has begun is finished even if the
// connection is lost.
func detached(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }

func number(s string) (int, error) {
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil || n == 0 {
		return 0, refuse(http.StatusBadRequest, "bad number")
	}
	return int(n), nil
}

func reply(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

func (w *Worker) fail(rw http.ResponseWriter, r *http.Request, err error) {
	var u *userError
	if errors.As(err, &u) {
		reply(rw, u.status, m{"error": u.text})
		return
	}
	w.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	reply(rw, http.StatusInternalServerError, m{"error": err.Error()})
}

type limits struct {
	MemoryMB int64 `json:"memory_mb"`
	MilliCPU int64 `json:"milli_cpu"`
	DataMB   int64 `json:"data_mb"`
}

// each is what one app may use, as the computer's owner decides.
func (w *Worker) each(c *Config) limits {
	all, _ := w.limits(c)
	return limits{MemoryMB: min(c.AppMemoryMB, all>>20), MilliCPU: 1000, DataMB: c.AppDataMB}
}

type appStatus struct {
	Name            string   `json:"name"`
	State           string   `json:"state"` // new, running, stopped
	Current         int      `json:"current"`
	Last            int      `json:"last"`
	Versions        []int    `json:"versions"`
	Limits          limits   `json:"limits"`
	Secrets         []string `json:"secrets"`          // their names
	SecretsRevision int64    `json:"secrets_revision"` // 0 without any
	SecretsDigest   string   `json:"secrets_digest,omitempty"`
	SecretsError    string   `json:"secrets_error,omitempty"`
	Exceptions      int      `json:"exceptions"` // devices and ports that the owner opened for it
}

type state struct {
	Apps     []appStatus `json:"apps"`
	Keys     []string    `json:"secret_keys"`
	Version  string      `json:"version"`  // of this program
	Firewall bool        `json:"firewall"` // false: the owner turned it off for apps
	Problem  string      `json:"problem,omitempty"`
	Limits   limits      `json:"limits"`    // of each app
	MemoryMB int64       `json:"memory_mb"` // for all apps together
	Update   *Update     `json:"update,omitempty"`
}

// Update is what its owner should know about newer versions of this program. The
// command that installs them writes it, into a file beside the apps.
type Update struct {
	Waiting string `json:"waiting,omitempty"` // a version that isn't installed, as updates are off
	Problem string `json:"problem,omitempty"` // why the newest was taken back, or not installed
}

// UpdateFile is where it is, in Settings.Dir.
const UpdateFile = "update.json"

func (w *Worker) state() *state {
	keys, err := w.keys()
	if err != nil {
		w.log.Error("reading the keys for secrets", "err", err)
	}
	w.mu.Lock()
	c, allowed := w.config, w.allowed(w.config)
	s := &state{Apps: []appStatus{}, Keys: append([]string{}, slices.Sorted(maps.Keys(keys))...), Version: w.set.Version, Firewall: c.Firewall, Limits: w.each(c)}
	all, _ := w.limits(c)
	s.MemoryMB = all >> 20
	if w.closed != nil {
		s.Problem = w.closed.Error()
	}
	w.mu.Unlock()
	u := &Update{}
	if err := files.ReadJSON(w.path(UpdateFile), u); err == nil && *u != (Update{}) {
		s.Update = u
	}
	for _, a := range w.all() {
		one := appStatus{Name: a.Name, State: "running", Current: a.Current, Last: a.Last, Limits: w.each(c), Versions: append([]int{}, slices.Sorted(maps.Keys(a.Versions))...), Secrets: []string{}}
		if a.Current == 0 {
			one.State = "new"
		} else if a.Stopped {
			one.State = "stopped"
		}
		for _, x := range allowed {
			if x.App == a.Name {
				one.Exceptions++
			}
		}
		if set, err := w.sealedSet(a.Name); err != nil {
			w.log.Error("reading secrets", "app", a.Name, "err", err)
			one.SecretsError = "the computer's copy of its secrets can't be read"
		} else if set != nil {
			one.SecretsRevision, one.SecretsDigest = set.Revision, set.Digest()
			one.Secrets = append(one.Secrets, slices.Sorted(maps.Keys(set.Secrets))...)
			if set.Missing(keys) != "" {
				one.SecretsError = "this computer has no key to open the app's secrets with"
			}
		}
		s.Apps = append(s.Apps, one)
	}
	return s
}

func (w *Worker) deployment(name string, version int) (*Deployment, error) {
	e, err := w.entry(name)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if e.deploy != nil && e.deploy.Version == version {
		d := *e.deploy
		d.Log = d.log.String()
		return &d, nil
	}
	// This program started again since. What it knows is how it ended.
	switch v := e.app.Versions[version]; {
	case version > e.app.Last:
		return nil, refuse(http.StatusNotFound, "no such deployment")
	case v != nil && v.Live:
		return &Deployment{Version: version, State: "live"}, nil
	}
	return &Deployment{Version: version, State: "failed", Error: "the deployment failed or was interrupted: try again"}, nil
}

func (w *Worker) logs(ctx context.Context, name string, lines int) (any, error) {
	e, err := w.entry(name)
	if err != nil {
		return nil, err
	}
	out, err := w.docker.Logs(ctx, containerName(name), lines, maxLog)
	if docker.IsStatus(err, http.StatusNotFound) {
		if !w.get(e).Crashed {
			return nil, refuse(http.StatusConflict, "the app is not running")
		}
		b, err := os.ReadFile(w.lastLog(name))
		if err != nil {
			return nil, err
		}
		all := strings.SplitAfter(strings.TrimSuffix(string(b), "\n"), "\n")
		out = strings.Join(all[max(0, len(all)-lines):], "")
	} else if err != nil {
		return nil, err
	}
	return m{"log": out}, nil
}

type appUse struct {
	Name       string   `json:"name"`
	Limits     limits   `json:"limits"`
	Set        struct{} `json:"set"`
	Memory     int64    `json:"memory"`
	MemoryPeak int64    `json:"memory_peak"`
	MilliCPU   int64    `json:"milli_cpu"`
	HeldBack   float64  `json:"held_back"`
	IOWait     float64  `json:"io_wait"`
	Data       int64    `json:"data"`
	Disk       int64    `json:"disk"`
	Crashed    bool     `json:"crashed"`
	Events     []Event  `json:"events"`
}

func (w *Worker) usage() (any, error) {
	w.mu.Lock()
	looked := w.looked
	w.mu.Unlock()
	if looked.IsZero() {
		return nil, refuse(http.StatusServiceUnavailable, "the computer hasn't looked yet")
	}
	each, all := w.each(w.owners()), []appUse{}
	for _, a := range w.all() {
		e, err := w.entry(a.Name)
		if err != nil {
			continue
		}
		w.mu.Lock()
		u := &e.use
		one := appUse{Name: a.Name, Limits: each, Memory: u.memory, MemoryPeak: u.memory, MilliCPU: u.milliCPU, Data: u.data,
			Disk: u.data + a.images(), Crashed: a.Crashed, Events: append([]Event{}, a.Events...)}
		var held, waited float64
		for _, l := range u.looks {
			one.MemoryPeak = max(one.MemoryPeak, l.memory)
			held, waited = held+l.held, waited+l.io
		}
		w.mu.Unlock()
		one.HeldBack, one.IOWait = share(held), share(waited)
		all = append(all, one)
	}
	return m{"at": looked.Unix(), "enforced": list{"memory", "cpu", "pids", "data", "crashes"}, "apps": all, "owners": list{}}, nil
}
