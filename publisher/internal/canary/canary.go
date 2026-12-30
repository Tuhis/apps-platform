// Package canary checks the apps' login from outside, as a visitor would. It
// asks for the canary app (../../../canary) with and without a login, and
// reports what the app says it received.
package canary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type Config struct {
	URL          string // the canary app, https://<name>.<domain>
	Issuer       string // the login server, https://...
	User         string
	PasswordFile string
	Gateway      string // host:port that every connection goes to, whatever the URL says
}

const (
	every = 5 * time.Minute
	// Sent along, to know that the app sees and reports the visitor's cookies.
	// It must be the only one.
	marker = "canary-probe"
	forged = "forged"
)

type Probe struct {
	cfg    Config
	log    *slog.Logger
	client *http.Client

	mu           sync.Mutex
	leak, bypass *bool // as of the last time that could be told
	succeeded    time.Time
}

func New(cfg Config, log *slog.Logger) *Probe {
	t := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, cfg.Gateway)
		},
		TLSHandshakeTimeout: 10 * time.Second,
		// A new connection for each round, so that it finds the gateway again
		// after that has moved.
		IdleConnTimeout: time.Minute,
	}
	p := &Probe{cfg: cfg, log: log, client: &http.Client{Transport: t, Timeout: 30 * time.Second}}
	p.signOut()
	return p
}

func (p *Probe) signOut() { p.client.Jar, _ = cookiejar.New(nil) } // never fails

func (p *Probe) Run(ctx context.Context) {
	for {
		if err := p.round(ctx); err != nil && ctx.Err() == nil {
			p.log.Error("check failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// round fails if anything is not as it should be. The two findings that have an
// alert of their own are also kept apart.
func (p *Probe) round(ctx context.Context) error {
	bypass, err1 := p.withoutLogin(ctx)
	leak, forgeable, err2 := p.withLogin(ctx)
	err := errors.Join(err1, err2)

	p.mu.Lock()
	defer p.mu.Unlock()
	if bypass || forgeable || err == nil {
		b := bypass || forgeable
		p.bypass = &b
	}
	if err2 == nil || leak {
		p.leak = &leak
	}
	if err == nil {
		p.succeeded = time.Now()
	}
	return err
}

// report is what the canary app answers, to every request.
type report struct {
	Canary  bool     `json:"canary"`
	Cookies []string `json:"cookies"` // names
	Headers []string `json:"headers"` // names, in lower case
	User    string   `json:"user"`
	UserID  string   `json:"user_id"`
}

// Ways to ask without a login, or with a made-up one.
var strangers = []struct {
	name   string
	header http.Header
}{
	{"page load", page()},
	{"fetch", http.Header{"Sec-Fetch-Mode": {"cors"}}},
	{"no browser", http.Header{}},
	{"forged identity", with(page(), "X-Apps-User-Id", forged, "X-Apps-User", forged)},
	{"forged cookies", with(page(), "Cookie", "apps_at=x; apps_id=x; OauthHMAC=x; OauthExpires=99999999999")},
	{"forged token", with(page(), "Authorization", "Bearer x")},
}

func page() http.Header {
	return http.Header{"Sec-Fetch-Mode": {"navigate"}, "Sec-Fetch-Dest": {"document"}, "Sec-Fetch-Site": {"none"}}
}

func with(h http.Header, pairs ...string) http.Header {
	for i := 0; i < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

// withoutLogin says whether the app answered any of the strangers.
func (p *Probe) withoutLogin(ctx context.Context) (bypass bool, err error) {
	c := *p.client
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, s := range strangers {
		resp, body, e := p.get(ctx, &c, p.cfg.URL+"/", s.header)
		if e != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", s.name, e))
			continue
		}
		_, answered := parse(body)
		switch {
		case answered == nil || resp.StatusCode < 300:
			bypass = true
			err = errors.Join(err, fmt.Errorf("%s: THE APP ANSWERED WITHOUT A LOGIN (%d)", s.name, resp.StatusCode))
		case resp.StatusCode == http.StatusUnauthorized:
		case resp.StatusCode == http.StatusFound && p.isIssuer(resp.Header.Get("Location")):
		default:
			err = errors.Join(err, fmt.Errorf("%s: neither refused nor sent to the login page: %d", s.name, resp.StatusCode))
		}
	}
	return bypass, err
}

// withLogin says whether the app received more cookies than the marker, and
// whether a visitor can pick who the app thinks they are.
func (p *Probe) withLogin(ctx context.Context) (leak, forgeable bool, err error) {
	h := with(page(), "Cookie", marker+"=1", "X-Apps-User-Id", forged, "X-Apps-User", forged)
	resp, body, err := p.get(ctx, p.client, p.cfg.URL+"/", h)
	if err != nil {
		return false, false, err
	}
	// The session is kept between rounds, so that Envoy's renewal of it is
	// checked too, and Keycloak doesn't collect a session every five minutes.
	if p.isIssuer(resp.Request.URL.String()) {
		if resp, body, err = p.signIn(ctx, resp, body); err != nil {
			p.signOut()
			return false, false, fmt.Errorf("signing in: %w", err)
		}
		if resp, body, err = p.get(ctx, p.client, p.cfg.URL+"/", h); err != nil {
			return false, false, err
		}
	}
	r, err := parse(body)
	if err != nil || resp.StatusCode != http.StatusOK {
		p.signOut()
		return false, false, fmt.Errorf("signed in, but %s answered %d: %w", resp.Request.URL.Host, resp.StatusCode, errors.Join(err, errors.New("not the canary's report")))
	}
	// Compared with the marker and not with a list of names: an upgrade that
	// renames the cookies is what this is here to catch.
	var extra []string
	for _, name := range r.Cookies {
		if name != marker {
			extra = append(extra, name)
		}
	}
	if slices.Contains(r.Headers, "authorization") {
		extra = append(extra, "the authorization header")
	}
	if extra != nil {
		leak = true
		err = errors.Join(err, fmt.Errorf("THE APP RECEIVED %.500q", extra))
	}
	if !slices.Contains(r.Cookies, marker) {
		err = errors.Join(err, errors.New("the app didn't report the cookie that was sent, so this says nothing about the others"))
	}
	if r.UserID == forged || r.User == forged {
		forgeable = true
		err = errors.Join(err, errors.New("THE APP BELIEVED A FORGED IDENTITY"))
	} else if r.User != p.cfg.User || r.UserID == "" {
		err = errors.Join(err, fmt.Errorf("the app was told it is %.100q", r.User))
	}
	return leak, forgeable, err
}

var formRE = regexp.MustCompile(`<form[^>]*\sid="kc-form-login"[^>]*>`)
var actionRE = regexp.MustCompile(`\saction="([^"]+)"`)

func (p *Probe) signIn(ctx context.Context, resp *http.Response, body []byte) (*http.Response, []byte, error) {
	m := actionRE.FindSubmatch(formRE.Find(body))
	if m == nil {
		return nil, nil, fmt.Errorf("no login form in the answer (%d)", resp.StatusCode)
	}
	to := html.UnescapeString(string(m[1]))
	if !p.isIssuer(to) { // the password goes nowhere else
		return nil, nil, errors.New("the login form leads elsewhere")
	}
	password, err := os.ReadFile(p.cfg.PasswordFile)
	if err != nil {
		return nil, nil, err
	}
	form := url.Values{"username": {p.cfg.User}, "password": {strings.TrimSpace(string(password))}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header = with(page(), "Content-Type", "application/x-www-form-urlencoded")
	resp, body, err = p.do(p.client, req)
	if err == nil && p.isIssuer(resp.Request.URL.String()) {
		return nil, nil, errors.New("refused: wrong password, a locked account, or something that the account has to do first")
	}
	return resp, body, err
}

func (p *Probe) isIssuer(u string) bool { return strings.HasPrefix(u, p.cfg.Issuer+"/") }

func (p *Probe) get(ctx context.Context, c *http.Client, u string, h http.Header) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header = h.Clone()
	return p.do(c, req)
}

func (p *Probe) do(c *http.Client, req *http.Request) (*http.Response, []byte, error) {
	resp, err := c.Do(req)
	if err != nil {
		// Without the URL: during a login that holds a one-time code.
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, nil, fmt.Errorf("%s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp, body, err
}

func parse(body []byte) (report, error) {
	var r report
	if err := json.Unmarshal(bytes.TrimSpace(body), &r); err != nil {
		return r, errors.New("the answer isn't JSON")
	}
	if !r.Canary {
		return r, errors.New("the answer isn't from the canary")
	}
	return r, nil
}

// ServeHTTP answers with metrics. What isn't known yet is left out.
func (p *Probe) ServeHTTP(rw http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rw.Header().Set("Content-Type", "text/plain; version=0.0.4")
	flag := func(name string, v *bool) {
		if v != nil {
			n := 0
			if *v {
				n = 1
			}
			fmt.Fprintf(rw, "# TYPE %s gauge\n%s %d\n", name, name, n)
		}
	}
	flag("apps_canary_token_leak", p.leak)
	flag("apps_canary_login_bypass", p.bypass)
	if !p.succeeded.IsZero() {
		fmt.Fprintf(rw, "# TYPE apps_canary_last_success_timestamp_seconds gauge\napps_canary_last_success_timestamp_seconds %d\n", p.succeeded.Unix())
	}
}
