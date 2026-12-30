package canary

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// world stands in for the gateway, the login server and the canary app. Each
// field breaks one thing.
type world struct {
	open       string // let requests with this header through without a login
	openStatus int
	leak       string // a cookie that reaches the app
	authHeader bool
	trust      bool // the visitor's own identity headers
	eat        bool // cookies don't reach the app at all
	formTo     string
	down       bool // the app
	logins     int
	posted     []string // hosts that got the password
}

func (w *world) app(rw http.ResponseWriter, r *http.Request, user string) {
	if w.down {
		http.Error(rw, "bad gateway", http.StatusBadGateway)
		return
	}
	rep := report{Canary: true, Cookies: []string{}, User: user, UserID: "id-" + user, Headers: []string{"accept"}}
	for _, c := range r.Cookies() {
		if c.Name != "session" && !w.eat {
			rep.Cookies = append(rep.Cookies, c.Name)
		}
	}
	if w.leak != "" {
		rep.Cookies = append(rep.Cookies, w.leak)
	}
	if w.authHeader {
		rep.Headers = append(rep.Headers, "authorization")
	}
	if w.trust {
		rep.UserID = r.Header.Get("X-Apps-User-Id")
	}
	if user == "" && w.openStatus != 0 {
		rw.WriteHeader(w.openStatus)
	}
	json.NewEncoder(rw).Encode(rep)
}

func (w *world) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		r.ParseForm()
		w.posted = append(w.posted, r.Host)
		if r.PostForm.Get("username") != "canary" || r.PostForm.Get("password") != "secret" {
			fmt.Fprint(rw, "wrong password")
			return
		}
		w.logins++
		http.Redirect(rw, r, "https://auth.apps.example.com/oauth2/callback?code=1", http.StatusFound)
		return
	}
	switch r.Host {
	case "login.example.com":
		to := "https://login.example.com/realms/apps/do?a=1&amp;b=2"
		if w.formTo != "" {
			to = w.formTo
		}
		fmt.Fprintf(rw, `<form id="other" action="https://evil.example.com/"></form><form id="kc-form-login" class="x" action="%s" method="post">`, to)
	case "auth.apps.example.com":
		http.SetCookie(rw, &http.Cookie{Name: "session", Value: "good", Domain: "apps.example.com", Path: "/", Secure: true})
		http.Redirect(rw, r, "https://canary.apps.example.com/", http.StatusFound)
	case "canary.apps.example.com":
		c, err := r.Cookie("session")
		switch {
		case err == nil && c.Value == "good":
			w.app(rw, r, "canary")
		case w.open != "" && r.Header.Get(w.open) != "":
			w.app(rw, r, "")
		case r.Header.Get("Sec-Fetch-Mode") == "cors":
			http.Error(rw, "no", http.StatusUnauthorized)
		default:
			http.Redirect(rw, r, "https://login.example.com/realms/apps/auth", http.StatusFound)
		}
	default:
		http.NotFound(rw, r)
	}
}

func setup(t *testing.T, w *world) (*Probe, *bytes.Buffer) {
	s := httptest.NewTLSServer(w)
	t.Cleanup(s.Close)
	file := t.TempDir() + "/password"
	if err := os.WriteFile(file, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	p := New(Config{URL: "https://canary.apps.example.com", Issuer: "https://login.example.com/realms/apps", User: "canary", PasswordFile: file, Gateway: s.Listener.Addr().String()}, slog.New(slog.NewTextHandler(&log, nil)))
	p.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	return p, &log
}

func metrics(p *Probe) string {
	rw := httptest.NewRecorder()
	p.ServeHTTP(rw, nil)
	var out []string
	for line := range strings.Lines(rw.Body.String()) {
		if !strings.HasPrefix(line, "#") {
			out = append(out, strings.TrimPrefix(strings.Fields(line)[0], "apps_canary_")+"="+strings.Fields(line)[1])
		}
	}
	s := strings.Join(out, " ")
	if i := strings.Index(s, "last_success"); i >= 0 {
		s = s[:i] + "ok"
	}
	return s
}

func TestAllWell(t *testing.T) {
	w := &world{}
	p, _ := setup(t, w)
	if m := metrics(p); m != "" {
		t.Fatalf("before the first round: %s", m)
	}
	for range 2 {
		if err := p.round(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if m := metrics(p); m != "token_leak=0 login_bypass=0 ok" {
		t.Fatal(m)
	}
	if w.logins != 1 {
		t.Fatalf("signed in %d times", w.logins)
	}
}

func TestFindings(t *testing.T) {
	for name, c := range map[string]struct {
		w       world
		metrics string
	}{
		"a renamed token cookie":    {world{leak: "NewName"}, "token_leak=1"},
		"the authorization header":  {world{authHeader: true}, "token_leak=1"},
		"open to everyone":          {world{open: "Sec-Fetch-Mode"}, "login_bypass=1"},
		"open, answering an error":  {world{open: "Sec-Fetch-Mode", openStatus: 500}, "login_bypass=1"},
		"open with a token":         {world{open: "Authorization"}, "login_bypass=1"},
		"open with an identity":     {world{open: "X-Apps-User-Id"}, "login_bypass=1"},
		"believes the visitor":      {world{trust: true}, "login_bypass=1"},
		"cookies don't get through": {world{eat: true}, ""},
		"the app is down":           {world{down: true}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := setup(t, &c.w)
			err := p.round(t.Context())
			if err == nil {
				t.Fatal("nothing noticed")
			}
			m := strings.ReplaceAll(strings.ReplaceAll(metrics(p), "token_leak=0", ""), "login_bypass=0", "")
			if strings.TrimSpace(m) != c.metrics {
				t.Fatalf("%q, %v", m, err)
			}
		})
	}
}

// A finding stays until a check has shown that it is over.
func TestFindingStaysWhileNothingIsKnown(t *testing.T) {
	w := &world{leak: "apps_at"}
	p, _ := setup(t, w)
	p.round(t.Context())
	w.leak, w.down = "", true
	p.round(t.Context())
	if m := metrics(p); !strings.Contains(m, "token_leak=1") {
		t.Fatal(m)
	}
	w.down = false
	if err := p.round(t.Context()); err != nil || metrics(p) != "token_leak=0 login_bypass=0 ok" {
		t.Fatal(metrics(p), err)
	}
}

func TestPasswordGoesOnlyToTheIssuer(t *testing.T) {
	w := &world{formTo: "https://login.example.com.evil.example.com/realms/apps/do"}
	p, _ := setup(t, w)
	if err := p.round(t.Context()); err == nil || w.posted != nil {
		t.Fatal(err, w.posted)
	}
}
