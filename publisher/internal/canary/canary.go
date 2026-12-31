// Package canary checks the apps' login from outside, as a visitor would. It
// asks for the canary app (../../../canary) without a login, with one, and with
// two that may not open it, and reports what the app says it received.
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

	"github.com/Tuhis/apps-platform/publisher/internal/check"
)

type Config struct {
	URL          string // the canary app, https://<name>.<domain>
	Issuer       string // the login server, https://...
	User         string
	PasswordFile string
	// Someone who can sign in but has no role, so that no app may answer them.
	// Empty as long as roles aren't enforced.
	NoRoleUser         string
	NoRolePasswordFile string
	// Someone who has a role but isn't a guest of the canary app, which is
	// invite-only. Empty as long as it isn't.
	UninvitedUser         string
	UninvitedPasswordFile string

	Gateway string // host:port that every connection goes to, whatever the URL says
}

const (
	every = 5 * time.Minute
	// Sent along, to know that the app sees and reports the visitor's cookies.
	// It must be the only one.
	marker = "canary-probe"
	forged = "forged"
)

type Probe struct {
	cfg     Config
	log     *slog.Logger
	viewer  *visitor // may open the canary app
	refused []refused

	mu           sync.Mutex
	leak, bypass *bool // as of the last time that could be told
	succeeded    time.Time
}

// visitor is one of the probe's users, with their session. It is kept between
// rounds, so that Envoy's renewal of it is checked too, and Keycloak doesn't
// collect a session every five minutes.
type visitor struct {
	user, passwordFile string
	client             *http.Client
}

// refused is a visitor who may not open the canary app.
type refused struct {
	*visitor
	who  string // for the log
	says string // what they are told
}

func (v *visitor) signOut() { v.client.Jar, _ = cookiejar.New(nil) } // never fails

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
	visitor := func(user, file string) *visitor {
		v := &visitor{user, file, &http.Client{Transport: t, Timeout: 30 * time.Second}}
		v.signOut()
		return v
	}
	p := &Probe{cfg: cfg, log: log, viewer: visitor(cfg.User, cfg.PasswordFile)}
	if cfg.NoRoleUser != "" {
		p.refused = append(p.refused, refused{visitor(cfg.NoRoleUser, cfg.NoRolePasswordFile), "without a role", check.NoRoleText})
	}
	if cfg.UninvitedUser != "" {
		p.refused = append(p.refused, refused{visitor(cfg.UninvitedUser, cfg.UninvitedPasswordFile), "without an invitation", check.NotYoursText})
	}
	return p
}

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
	for _, r := range p.refused {
		answered, e := p.refusedTo(ctx, r)
		bypass, err = bypass || answered, errors.Join(err, e)
	}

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
	// Empty from a canary app from before they were sent.
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

// Ways to ask without a login, or with a made-up one.
var strangers = []struct {
	name   string
	header http.Header
}{
	{"page load", page()},
	{"fetch", http.Header{"Sec-Fetch-Mode": {"cors"}}},
	{"no browser", http.Header{}},
	{"forged identity", with(page(), "X-Apps-User-Id", forged, "X-Apps-User", forged, "X-Apps-First-Name", forged, "X-Apps-Last-Name", forged)},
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
	c := *p.viewer.client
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
	h := with(page(), "Cookie", marker+"=1", "X-Apps-User-Id", forged, "X-Apps-User", forged, "X-Apps-First-Name", forged, "X-Apps-Last-Name", forged)
	resp, body, err := p.open(ctx, p.viewer, h)
	if err != nil {
		return false, false, err
	}
	r, err := parse(body)
	if err != nil || resp.StatusCode != http.StatusOK {
		p.viewer.signOut()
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
	if slices.Contains([]string{r.UserID, r.User, r.FirstName, r.LastName}, forged) {
		forgeable = true
		err = errors.Join(err, errors.New("THE APP BELIEVED A FORGED IDENTITY"))
	} else if r.User != p.cfg.User || r.UserID == "" {
		err = errors.Join(err, fmt.Errorf("the app was told it is %.100q", r.User))
	}
	return leak, forgeable, err
}

// refusedTo says whether the app answered someone who may not open it.
func (p *Probe) refusedTo(ctx context.Context, r refused) (bypass bool, err error) {
	resp, body, err := p.open(ctx, r.visitor, page())
	if err != nil {
		return false, fmt.Errorf("%s: %w", r.who, err)
	}
	if _, answered := parse(body); answered == nil || resp.StatusCode < 300 && strings.HasPrefix(resp.Request.URL.String(), p.cfg.URL+"/") {
		return true, fmt.Errorf("THE APP ANSWERED SOMEONE %s (%d)", strings.ToUpper(r.who), resp.StatusCode)
	}
	// 403 also comes from elsewhere, and says nothing about access then.
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(html.UnescapeString(string(body)), r.says) {
		r.signOut()
		return false, fmt.Errorf("%s: %s answered %d, and not that this person can't open it", r.who, resp.Request.URL.Host, resp.StatusCode)
	}
	return false, nil
}

// open asks for the app as a visitor, and signs them in if they aren't.
func (p *Probe) open(ctx context.Context, v *visitor, h http.Header) (*http.Response, []byte, error) {
	resp, body, err := p.get(ctx, v.client, p.cfg.URL+"/", h)
	if err != nil || !p.isIssuer(resp.Request.URL.String()) {
		return resp, body, err
	}
	if _, _, err = p.signIn(ctx, v, resp, body); err != nil {
		v.signOut()
		return nil, nil, fmt.Errorf("signing in: %w", err)
	}
	return p.get(ctx, v.client, p.cfg.URL+"/", h)
}

var formRE = regexp.MustCompile(`<form[^>]*\sid="kc-form-login"[^>]*>`)
var actionRE = regexp.MustCompile(`\saction="([^"]+)"`)

func (p *Probe) signIn(ctx context.Context, v *visitor, resp *http.Response, body []byte) (*http.Response, []byte, error) {
	m := actionRE.FindSubmatch(formRE.Find(body))
	if m == nil {
		return nil, nil, fmt.Errorf("no login form in the answer (%d)", resp.StatusCode)
	}
	to := html.UnescapeString(string(m[1]))
	if !p.isIssuer(to) { // the password goes nowhere else
		return nil, nil, errors.New("the login form leads elsewhere")
	}
	password, err := os.ReadFile(v.passwordFile)
	if err != nil {
		return nil, nil, err
	}
	form := url.Values{"username": {v.user}, "password": {strings.TrimSpace(string(password))}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header = with(page(), "Content-Type", "application/x-www-form-urlencoded")
	resp, body, err = p.do(v.client, req)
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
