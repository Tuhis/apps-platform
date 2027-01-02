package worker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

// Handler is the API for the publisher. Who may call it is TLSConfig's job.
func (w *Worker) Handler() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, h func(http.ResponseWriter, *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			answer, err := h(rw, r)
			if err != nil {
				w.fail(rw, r, err)
				return
			}
			if answer != nil {
				reply(rw, http.StatusOK, answer)
			}
		})
	}
	ok := m{"ok": true}

	handle("GET /v1/apps", func(http.ResponseWriter, *http.Request) (any, error) {
		keys, err := w.secretKeys()
		if err != nil {
			w.log.Error("reading the keys for secrets", "err", err)
		}
		return m{"apps": w.list(), "secret_keys": append([]string{}, slices.Sorted(maps.Keys(keys))...)}, nil
	})
	// The body is the source, a .tar.gz.
	handle("PUT /v1/apps/{app}/deployments/{version}", func(rw http.ResponseWriter, r *http.Request) (any, error) {
		version, err := number(r.PathValue("version"))
		if err != nil {
			return nil, err
		}
		var asked Asked
		var owner int64
		for key, to := range map[string]*int64{
			"memory_mb": &asked.Limits.MemoryMB, "milli_cpu": &asked.Limits.MilliCPU, "data_mb": &asked.Limits.DataMB,
			"owner": &owner, "owner_memory_mb": &asked.OwnerLimits.MemoryMB, "owner_disk_mb": &asked.OwnerLimits.DiskMB,
		} {
			if s := r.URL.Query().Get(key); s != "" {
				n, err := number(s)
				if err != nil {
					return nil, err
				}
				*to = int64(n)
			}
		}
		asked.Owner = int(owner)
		if err := w.Deploy(r.Context(), r.PathValue("app"), version, asked, r.Body); err != nil {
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
	handle("PUT /v1/apps/{app}/limits", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		var asked Asked
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&asked); err != nil {
			return nil, refuse(http.StatusBadRequest, "bad limits")
		}
		return ok, w.SetLimits(detached(r), r.PathValue("app"), asked)
	})
	handle("GET /v1/usage", func(http.ResponseWriter, *http.Request) (any, error) {
		return w.report()
	})
	handle("DELETE /v1/apps/{app}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok, w.Delete(detached(r), r.PathValue("app"))
	})
	// The body is a sealed.Set.
	handle("PUT /v1/apps/{app}/secrets", func(rw http.ResponseWriter, r *http.Request) (any, error) {
		set := &sealed.Set{}
		limit := sealed.Max*(w.cfg.MaxSecret+sealed.Overhead)*4/3 + 64<<10
		if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, limit)).Decode(set); err != nil {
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
			Revision int64
		}
		if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<10)).Decode(&order); err != nil {
			return nil, refuse(http.StatusBadRequest, "not an order to seal secrets")
		}
		set, err := w.Seal(r.PathValue("app"), order.Key, order.Revision)
		if err != nil {
			return nil, err
		}
		return set, nil
	})
	// The body is the value.
	handle("PUT /v1/apps/{app}/secrets/{name}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		b, err := io.ReadAll(io.LimitReader(r.Body, w.cfg.MaxSecret+1))
		if err != nil {
			return nil, refuse(http.StatusBadRequest, "the value broke off")
		}
		value := string(b)
		return ok, w.SetSecret(detached(r), r.PathValue("app"), r.PathValue("name"), &value)
	})
	handle("DELETE /v1/apps/{app}/secrets/{name}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok, w.SetSecret(detached(r), r.PathValue("app"), r.PathValue("name"), nil)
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
		e, err := w.entry(r.PathValue("app"))
		if err != nil {
			return nil, err
		}
		out, err := w.docker.Logs(r.Context(), containerName(r.PathValue("app")), lines, w.cfg.MaxLog)
		if docker.IsStatus(err, http.StatusNotFound) && w.get(e).Crashed {
			b, err := os.ReadFile(w.lastLog(r.PathValue("app")))
			all := strings.SplitAfter(strings.TrimSuffix(string(b), "\n"), "\n")
			return m{"log": strings.Join(all[max(0, len(all)-lines):], "")}, err
		}
		if docker.IsStatus(err, http.StatusNotFound) {
			return nil, refuse(http.StatusConflict, "the app is not running")
		}
		return m{"log": out}, err
	})
	handle("GET /v1/apps/{app}/output", w.output)
	handle("GET /v1/journal", w.journal)
	mux.HandleFunc("GET /v1/alarms", w.alarms)
	handle("POST /v1/drill/{id}", w.drill)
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

// detached outlives the request: a change that has begun is finished even if
// the publisher hangs up.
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

type appStatus struct {
	Name     string   `json:"name"`
	State    string   `json:"state"` // new, running, stopped
	Current  int      `json:"current"`
	Last     int      `json:"last"`
	Versions []int    `json:"versions"`
	Limits   Limits   `json:"limits"`
	Secrets  []string `json:"secrets"` // their names
	// Of the sealed set, 0 without one.
	SecretsRevision int64  `json:"secrets_revision"`
	SecretsDigest   string `json:"secrets_digest,omitempty"`
	SecretsError    string `json:"secrets_error,omitempty"`
	// There is a file from before secrets were sealed, which stays until the
	// publisher has shown that it has what is in it.
	SecretsPlaintext bool `json:"secrets_plaintext,omitempty"`
}

func (w *Worker) list() []appStatus {
	all := []appStatus{}
	keys, _ := w.secretKeys()
	for _, a := range w.appStates() {
		s := appStatus{Name: a.Name, State: state(a), Current: a.Current, Last: a.Last, Limits: a.limits(w.cfg.DefaultLimits), Versions: []int{}, Secrets: []string{}}
		for n := range a.Versions {
			s.Versions = append(s.Versions, n)
		}
		w.describeSecrets(&s, keys)
		sort.Ints(s.Versions)
		all = append(all, s)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all
}

func state(a App) string {
	switch {
	case a.Current == 0:
		return "new"
	case a.Stopped:
		return "stopped"
	}
	return "running"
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
	// The worker restarted since. What it knows is how it ended.
	switch {
	case version > e.app.Last:
		return nil, refuse(http.StatusNotFound, "no such deployment")
	case e.app.Versions[version] != nil:
		return &Deployment{Version: version, State: "live"}, nil
	}
	return &Deployment{Version: version, State: "failed", Error: "the deployment failed or was interrupted: try again"}, nil
}

// TLSConfig admits one client. The files are read for each connection, so that
// a renewed certificate needs no restart.
func (w *Worker) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			cert, err := tls.LoadX509KeyPair(w.cfg.CertFile, w.cfg.KeyFile)
			if err != nil {
				return nil, err
			}
			ca, err := os.ReadFile(w.cfg.CAFile)
			if err != nil {
				return nil, err
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(ca) {
				return nil, fmt.Errorf("%s: no certificate", w.cfg.CAFile)
			}
			return &tls.Config{
				MinVersion:             tls.VersionTLS13,
				Certificates:           []tls.Certificate{cert},
				ClientAuth:             tls.RequireAndVerifyClientCert,
				ClientCAs:              pool,
				SessionTicketsDisabled: true,
				VerifyConnection: func(s tls.ConnectionState) error {
					// Not VerifyHostname, which would also take a wildcard.
					for _, name := range s.PeerCertificates[0].DNSNames {
						if name == w.cfg.ClientName {
							return nil
						}
					}
					return errors.New("not the publisher's certificate")
				},
			}, nil
		},
	}
}

func (w *Worker) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(rw http.ResponseWriter, _ *http.Request) {
		states := map[string]int{"new": 0, "running": 0, "stopped": 0}
		for _, a := range w.appStates() {
			states[state(a)]++
		}
		fmt.Fprintln(rw, "# HELP apps_worker_apps Apps by the state they should be in.\n# TYPE apps_worker_apps gauge")
		for _, s := range []string{"new", "running", "stopped"} {
			fmt.Fprintf(rw, "apps_worker_apps{state=%q} %d\n", s, states[s])
		}
		fmt.Fprintln(rw, "# HELP apps_worker_deployments_total Deployments since the worker started.\n# TYPE apps_worker_deployments_total counter")
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, r := range []string{"live", "failed"} {
			fmt.Fprintf(rw, "apps_worker_deployments_total{result=%q} %d\n", r, w.counters[r])
		}
		w.useMetrics(rw)
	})
	return mux
}

// Server has timeouts that suit both a slow upload and a caller that went away.
func Server(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
}
