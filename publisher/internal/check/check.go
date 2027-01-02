// Package check answers the proxy in front of the apps, which asks before each
// request whether this person may open that app (docs/02-app-access.md). 200 lets
// the request through. Anything else is shown to the person instead of the app.
package check

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

//go:embed refused.html
var refusedHTML string

// NoRoleText is what someone without a role is told. The canary probe looks for
// it. The page escapes its apostrophe.
const NoRoleText = "You are signed in, but you haven't been given access yet. Ask the person who invited you."

// NotYoursText is the same for an app that one may not open and for one that
// isn't there, or the address bar would tell which apps there are. The canary
// probe looks for it.
const NotYoursText = "There is no app at this address, or it isn't shared with you."

type refusal struct{ Title, Text, Console string }

var (
	noRole = render(refusal{Title: "No access yet", Text: NoRoleText})
	// 403 and not a 5xx, which the proxy would take for a broken check and
	// answer with an error of its own.
	noAnswer = render(refusal{Title: "Try again later", Text: "Access can't be checked right now. Try again in a few minutes."})
)

// Page is what is shown instead of an app.
type Page struct{ html, text []byte }

// NewPage is for other programs between a visitor and an app.
func NewPage(title, text string) Page { return render(refusal{Title: title, Text: text}) }

func render(r refusal) Page {
	var b bytes.Buffer
	if err := template.Must(template.New("").Parse(refusedHTML)).Execute(&b, r); err != nil {
		panic(err)
	}
	text := r.Text
	if r.Console != "" {
		text += " If someone wants to share it with you, open the console once, so that they can find you: " + r.Console
	}
	return Page{b.Bytes(), []byte(text + "\n")}
}

type asker interface {
	MayOpen(ctx context.Context, user, app string) (apps, this bool, err error)
}

// Handler answers every method and path: they are those of the request that it
// is asked about. So it must not be behind a ServeMux, which redirects some.
//
// Apps are <name>.<domain>, and console is the address of the console. With its
// answer goes where the app is, by which the proxy sends the request on.
func Handler(a asker, places *Places, domain, console string, log *slog.Logger) http.Handler {
	notYours := render(refusal{"You can't open this", NotYoursText, console})
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// The proxy sets it from a checked login. Without exactly one, MayOpen gets
		// an ID that isn't one, which counts as no answer.
		var user string
		if ids := r.Header.Values("X-Apps-User-Id"); len(ids) == 1 && access.UserID.MatchString(ids[0]) {
			user = ids[0]
		} else {
			log.Error("the proxy asked without one user's ID", "ids", len(ids), "host", r.Host)
		}
		app := AppName(r.Host, domain)
		apps, this, err := a.MayOpen(r.Context(), user, app)
		switch {
		case err != nil:
			noAnswer.Send(rw, r, http.StatusForbidden)
		case !apps:
			log.Info("refused", "user", user, "host", r.Host, "why", "no role")
			noRole.Send(rw, r, http.StatusForbidden)
		case !this:
			log.Info("refused", "user", user, "host", r.Host, "why", "not theirs to open, or no app")
			notYours.Send(rw, r, http.StatusForbidden)
		default:
			// Always set, so that it takes the place of one that a visitor sent.
			place := "cloud"
			if places.AtHome(app) {
				place = "home"
			}
			rw.Header().Set("X-Apps-Place", place)
			rw.WriteHeader(http.StatusOK)
		}
	})
}

var appRE = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`) // as in the publisher and the worker

// AppName is the app that a request is for, or "" if its host isn't an app's.
// Whatever the VM would also take for that app must not matter here: anything
// but the plain form is refused.
func AppName(host, domain string) string {
	host = strings.ToLower(host)
	if name, port, ok := strings.Cut(host, ":"); ok && strings.Trim(port, "0123456789") == "" {
		host = name
	}
	name, ok := strings.CutSuffix(host, "."+domain)
	if !ok || !appRE.MatchString(name) {
		return ""
	}
	return name
}

// Send answers with it, as a page if the visitor would see one.
func (a Page) Send(rw http.ResponseWriter, r *http.Request, status int) {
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
	rw.WriteHeader(status)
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
