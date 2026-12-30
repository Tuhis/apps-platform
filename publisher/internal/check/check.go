// Package check answers the proxy in front of the apps, which asks before each
// request whether this person may make it (docs/01-roles.md, D4). 200 lets the
// request through. Anything else is shown to the person instead of the app.
package check

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

//go:embed refused.html
var refusedHTML string

// NoRoleText is what someone without a role is told. The canary probe looks for
// it. The page escapes its apostrophe.
const NoRoleText = "You are signed in, but you haven't been given access yet. Ask the person who invited you."

type refusal struct{ Title, Text string }

var (
	noRole = render(refusal{"No access yet", NoRoleText})
	// 403 and not a 5xx, which the proxy would take for a broken check and
	// answer with an error of its own.
	noAnswer = render(refusal{"Try again later", "Access can't be checked right now. Try again in a few minutes."})
)

type answer struct{ html, text []byte }

func render(r refusal) answer {
	var b bytes.Buffer
	if err := template.Must(template.New("").Parse(refusedHTML)).Execute(&b, r); err != nil {
		panic(err)
	}
	return answer{b.Bytes(), []byte(r.Text + "\n")}
}

type asker interface {
	May(ctx context.Context, user string, q access.Question) (bool, error)
}

// Handler answers every method and path: they are those of the request that it
// is asked about. So it must not be behind a ServeMux, which redirects some.
func Handler(a asker, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// The proxy sets it from a checked login. Without exactly one, May gets
		// an ID that isn't one, which counts as no answer.
		var user string
		if ids := r.Header.Values("X-Apps-User-Id"); len(ids) == 1 && access.UserID.MatchString(ids[0]) {
			user = ids[0]
		} else {
			log.Error("the proxy asked without one user's ID", "ids", len(ids), "host", r.Host)
		}
		ok, err := a.May(r.Context(), user, access.OpenApps)
		switch {
		case err != nil:
			refuse(rw, r, noAnswer)
		case !ok:
			log.Info("refused", "user", user, "host", r.Host)
			refuse(rw, r, noRole)
		default:
			rw.WriteHeader(http.StatusOK)
		}
	})
}

func refuse(rw http.ResponseWriter, r *http.Request, a answer) {
	h := rw.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	body := a.text
	if r.Header.Get("Sec-Fetch-Mode") == "navigate" {
		body = a.html
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	} else {
		h.Set("Content-Type", "text/plain; charset=utf-8")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	rw.WriteHeader(http.StatusForbidden)
	rw.Write(body)
}

// Server is for Handler.
func Server(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
		// Go would answer `OPTIONS *` by itself, with 200.
		DisableGeneralOptionsHandler: true}
}

// Status serves the metrics, and whether this copy can do its work.
func Status(c *access.Client) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/plain; version=0.0.4")
		c.WriteMetrics(rw, "apps_access_check")
	})
	mux.HandleFunc("GET /ready", Ready(c.Ready))
	mux.HandleFunc("GET /alive", func(rw http.ResponseWriter, _ *http.Request) { fmt.Fprintln(rw, "alive") })
	return mux
}

// Ready answers a readiness probe.
func Ready(ready func() bool) http.HandlerFunc {
	return func(rw http.ResponseWriter, _ *http.Request) {
		if !ready() {
			http.Error(rw, "OpenFGA or the model isn't there yet", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(rw, "ready")
	}
}
