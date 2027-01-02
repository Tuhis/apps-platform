package relay

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/check"
)

// What a visitor sees if the app doesn't get the visit.
var (
	pageNone    = check.NewPage("No app here", "There is no app here.")
	pageAway    = check.NewPage("This app is away", "It runs on its author's own computer, and that isn't connected right now. Try again later.")
	pageStopped = check.NewPage("This app is stopped", "Its author or the operator has to start it again.")
	pageBusy    = check.NewPage("This app is busy", "The computer that it runs on has too many visits at a time. Try again in a moment.")
	pageWait    = check.NewPage("Try again in a moment", "The way to this app is just being set up.")
)

// The login's cookies, as in internal/worker/caddy.go. The proxy removes them
// before a request gets here. This is the second lock on the same door.
var loginCookies = regexp.MustCompile(`(?i)(^|;)\s*(apps_at|apps_id|OauthHMAC|OauthExpires|RefreshToken|OauthNonce|CodeVerifier)[^;]*`)

// Visits is for the proxy only, after the login and the access check. It answers
// every method and path, so it must not be behind a ServeMux, which redirects some.
func (g *Relay) Visits() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		p := &patient{rw, http.NewResponseController(rw), g.cfg.Patience}
		defer p.renew() // what is left is sent after this
		app := check.AppName(r.Host, g.cfg.Domain)
		g.mu.Lock()
		told, at, here := !g.told.IsZero(), spot{}, false
		if app != "" {
			at, here = g.where[app]
		}
		l := g.links[way{forVisits, at.computer}]
		g.mu.Unlock()
		switch {
		case !told:
			g.away.Add(1)
			pageWait.Send(rw, r, http.StatusServiceUnavailable)
			return
		case !here:
			g.none.Add(1)
			pageNone.Send(rw, r, http.StatusNotFound)
			return
		case !at.open:
			g.none.Add(1)
			pageStopped.Send(rw, r, http.StatusServiceUnavailable)
			return
		case l == nil:
			g.away.Add(1)
			pageAway.Send(rw, r, http.StatusServiceUnavailable)
			return
		}
		ctx, end := context.WithCancel(r.Context())
		defer end()
		done, ok := l.begins(app, end)
		if !ok {
			g.busy.Add(1)
			pageBusy.Send(rw, r, http.StatusServiceUnavailable)
			return
		}
		defer done()
		// The app may have left between the two looks, and then nobody would have
		// ended this visit.
		g.mu.Lock()
		still := g.where[app] == at && g.links[way{forVisits, at.computer}] == l
		g.mu.Unlock()
		if !still {
			g.away.Add(1)
			pageWait.Send(rw, r, http.StatusServiceUnavailable)
			return
		}
		g.passed.Add(1)
		l.proxy.ServeHTTP(p, r.WithContext(ctx))
	})
}

func (g *Relay) proxyTo(l *link) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext:            func(ctx context.Context, _, _ string) (net.Conn, error) { return l.stream(ctx) },
			MaxResponseHeaderBytes: maxHeader, // as in the VM
			MaxIdleConnsPerHost:    maxIdle,
			IdleConnTimeout:        30 * time.Second,
			DisableCompression:     true,
		},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: "home"})
			r.Out.Host = r.In.Host
			// Not the visitor's address, as in the VM.
			r.Out.Header.Set("X-Forwarded-Host", r.In.Host)
			r.Out.Header.Set("X-Forwarded-Proto", "https")
			if all := r.Out.Header.Values("Cookie"); len(all) > 0 {
				rest := strings.TrimLeft(loginCookies.ReplaceAllString(strings.Join(all, "; "), ""), "; ")
				r.Out.Header.Del("Cookie")
				if rest != "" {
					r.Out.Header.Set("Cookie", rest)
				}
			}
		},
		FlushInterval: -1,
		ErrorLog:      quiet,
		ErrorHandler: func(rw http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil && l.ctx.Err() == nil {
				pageWait.Send(rw, r, http.StatusServiceUnavailable) // the visitor left, or the app
				return
			}
			g.log.Info("a visit got no answer", "computer", l.id, "err", err)
			pageAway.Send(rw, r, http.StatusServiceUnavailable)
		},
	}
}

// patient gives up on a visitor who takes nothing for a minute, as they count
// among the computer's visits.
type patient struct {
	http.ResponseWriter
	rc       *http.ResponseController
	patience time.Duration
}

func (p *patient) renew() { p.rc.SetWriteDeadline(time.Now().Add(p.patience)) }

func (p *patient) Write(b []byte) (int, error) {
	p.renew()
	return p.ResponseWriter.Write(b)
}

func (p *patient) FlushError() error {
	p.renew()
	return p.rc.Flush()
}

func (p *patient) Unwrap() http.ResponseWriter { return p.ResponseWriter }
