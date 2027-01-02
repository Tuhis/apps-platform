package homeworker

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

const maxVisits = 100 // of one app, at a time

type addrKey struct{}

// Visits passes on what the relay sends. The proxy has checked the login and who may
// open the app, and the relay which computer it is on.
func (w *Worker) Visits() http.Handler {
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			MaxResponseHeaderBytes: 16 << 10, // as in the VM
			MaxIdleConnsPerHost:    8,
			IdleConnTimeout:        30 * time.Second,
			DisableCompression:     true,
		},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: r.In.Context().Value(addrKey{}).(string)})
			r.Out.Host = r.In.Host
			for _, h := range []string{"X-Forwarded-Host", "X-Forwarded-Proto"} { // as the relay set them
				if v := r.In.Header[h]; v != nil {
					r.Out.Header[h] = v
				}
			}
		},
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(slog.DiscardHandler, 0),
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(rw, "The app doesn't answer. Try again in a moment.", http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		name, _, _ := strings.Cut(r.Host, ".")
		w.mu.Lock()
		e, addr := w.apps[name], ""
		if e != nil {
			addr = e.addr
		}
		w.mu.Unlock()
		if addr == "" {
			http.Error(rw, "The app isn't running. Try again in a moment.", http.StatusServiceUnavailable)
			return
		}
		select {
		case e.visits <- struct{}{}:
			defer func() { <-e.visits }()
		default:
			http.Error(rw, "The app has too many visits at a time. Try again in a moment.", http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), addrKey{}, addr)))
	})
}
