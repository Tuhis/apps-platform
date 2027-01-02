package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"

	"github.com/Tuhis/apps-platform/internal/files"
)

// The login cookies, by the start of their names. The edge removes them before
// a request gets here; this is the second lock on the same door.
const tokenCookies = `(?i)(^|;)\s*(apps_at|apps_id|OauthHMAC|OauthExpires|RefreshToken|OauthNonce|CodeVerifier)[^;]*`

// Bytes of headers that an app can answer with. Above it, the visitor gets the
// page of an app that doesn't answer.
const maxAppHeaders = 16 << 10

func page(status int, text string) m {
	return m{"handler": "static_response", "status_code": status, "body": text + "\n",
		"headers": m{"Content-Type": list{"text/plain; charset=utf-8"}, "Cache-Control": list{"no-store"}}}
}

var busyLogFields = func() m {
	fields := m{}
	for _, f := range strings.Fields("request>remote_ip request>remote_port request>client_ip request>proto request>method request>uri " +
		"request>headers request>tls bytes_read user_id duration size status resp_headers") {
		fields[f] = m{"filter": "delete"}
	}
	return fields
}()

func (w *Worker) caddyConfig(apps []App) m {
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	routes := list{m{"handle": list{
		m{"handler": "vars", "log_skip": true},
		m{
			"handler": "headers",
			"request": m{"replace": m{"Cookie": list{m{"search_regexp": tokenCookies, "replace": ""}}}},
		},
	}}}
	for _, a := range apps {
		handle := page(503, "This app is stopped.")
		if a.Crashed {
			handle = page(503, "This app kept crashing, so it was stopped. Its author has to look at it and start it again.")
		}
		if a.Current == 0 {
			handle = page(503, "This app has not been published yet.")
		} else if !a.Stopped {
			handle = m{
				"handler":   "reverse_proxy",
				"transport": m{"protocol": "http", "max_response_header_size": maxAppHeaders},
				"upstreams": list{m{"dial": fmt.Sprintf("127.0.0.1:%d", a.Port), "max_requests": w.cfg.MaxRequests}},
			}
		}
		routes = append(routes, m{
			"match":  list{m{"host": list{a.Name + "." + w.cfg.Domain}}},
			"handle": list{handle}, "terminal": true,
		})
	}
	routes = append(routes, m{"handle": list{page(404, "There is no app here.")}})
	return m{
		"admin": m{"listen": "unix/" + w.cfg.CaddySocket},
		// The worker repeats the config every minute, which is three lines at INFO.
		"logging": m{"logs": m{
			"default": m{"level": "WARN", "exclude": list{"http.log.access"}},
			// One line for each request that a busy app didn't get, which the worker
			// counts (refused.go). It says for which app, and nothing about the visitor.
			"busy": m{
				"include": list{"http.log.access"},
				"writer":  m{"output": "file", "filename": w.cfg.CaddyBusyLog, "roll_size_mb": 5, "roll_keep": 1, "roll_gzip": false},
				"encoder": m{"format": "filter", "wrap": m{"format": "json"}, "fields": busyLogFields},
			},
		}},
		"apps": m{"http": m{"servers": m{"apps": m{
			"listen":          list{":8080"},
			"automatic_https": m{"disable": true},
			"routes":          routes,
			"logs":            m{},
			"errors": m{"routes": list{
				// Caddy's own 503 means that there was no room (max_requests). An app
				// that can't be reached is a 502 or 504.
				m{
					"match": list{m{"vars": m{"{http.error.status_code}": list{"503"}}}},
					"handle": list{
						m{"handler": "vars", "log_skip": false},
						page(503, "This app is busy: it has too many requests at a time. Try again in a moment."),
					},
					"terminal": true,
				},
				m{"handle": list{page(503, "This app is not answering. If it was just updated, try again in a moment.")}},
			}},
		}}}},
	}
}

// route makes Caddy serve what the apps' state says. Call it without holding a
// lock on an app.
func (w *Worker) route(ctx context.Context) error {
	w.routeMu.Lock()
	defer w.routeMu.Unlock()
	b, err := json.Marshal(w.caddyConfig(w.appStates()))
	if err != nil {
		return err
	}
	// First the file: it is what Caddy reads when it restarts.
	if err := files.WriteFile(w.cfg.CaddyConfig, b, 0o644); err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", w.cfg.CaddySocket)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/load", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("caddy: %s: %s", res.Status, msg)
	}
	return nil
}
