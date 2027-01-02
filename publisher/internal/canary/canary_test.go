package canary

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/check"
)

// world stands in for the gateway, the login server and the canary app. Each
// field breaks one thing.
type world struct {
	open       string // let requests with this header through without a login
	openStatus int
	leak       string // a cookie that reaches the app
	authHeader bool
	trustName  bool
	trust      bool // the visitor's own identity headers
	eat        bool // cookies don't reach the app at all
	formTo     string
	down       bool         // the app
	roles      string       // "" refuses "nobody"; "open" doesn't; "other" refuses with another page
	guests     string       // the same for "outsider", who has a role
	stuck      bool         // the login page comes back after nobody's login
	refuse     http.Handler // the real access check, for those two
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
	if w.trustName {
		rep.LastName = r.Header.Get("X-Apps-Last-Name")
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
		user := r.PostForm.Get("username")
		if user+"-secret" != r.PostForm.Get("password") {
			fmt.Fprint(rw, "wrong password")
			return
		}
		w.logins++
		http.Redirect(rw, r, "https://auth.apps.example.com/oauth2/callback?code="+user, http.StatusFound)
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
		http.SetCookie(rw, &http.Cookie{Name: "session", Value: r.FormValue("code"), Domain: "apps.example.com", Path: "/", Secure: true})
		http.Redirect(rw, r, "https://canary.apps.example.com/", http.StatusFound)
	case "canary.apps.example.com":
		c, err := r.Cookie("session")
		switch {
		case err == nil && c.Value == "canary":
			w.app(rw, r, "canary")
		case err == nil && c.Value == "nobody" && !w.stuck:
			switch w.roles {
			case "open":
				w.app(rw, r, "nobody")
			case "other":
				http.Error(rw, "Access can't be checked right now.", http.StatusForbidden)
			default:
				r.Header.Set("X-Apps-User-Id", "nobody")
				w.refuse.ServeHTTP(rw, r)
			}
		case err == nil && c.Value == "outsider":
			switch w.guests {
			case "open":
				w.app(rw, r, "outsider")
			case "other": // as if they had no role
				r.Header.Set("X-Apps-User-Id", "nobody")
				w.refuse.ServeHTTP(rw, r)
			default:
				r.Header.Set("X-Apps-User-Id", "outsider")
				w.refuse.ServeHTTP(rw, r)
			}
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

type noGuests struct{}

func (noGuests) MayOpen(_ context.Context, user, _ string) (apps, this bool, err error) {
	return user == "outsider", false, nil
}

func setup(t *testing.T, w *world) (*Probe, *bytes.Buffer) {
	w.refuse = check.Handler(noGuests{}, nil, "apps.example.com", "https://console.example.com", slog.New(slog.DiscardHandler))
	s := httptest.NewTLSServer(w)
	t.Cleanup(s.Close)
	dir := t.TempDir()
	for _, user := range []string{"canary", "nobody", "outsider"} {
		if err := os.WriteFile(dir+"/"+user, []byte(user+"-secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	p := New(Config{URL: "https://canary.apps.example.com", Issuer: "https://login.example.com/realms/apps", User: "canary", PasswordFile: dir + "/canary", NoRoleUser: "nobody", NoRolePasswordFile: dir + "/nobody",
		UninvitedUser: "outsider", UninvitedPasswordFile: dir + "/outsider", Gateway: s.Listener.Addr().String()}, slog.New(slog.NewTextHandler(&log, nil)))
	p.viewer.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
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
	if w.logins != 3 { // one for each user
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
		"believes their name":       {world{trustName: true}, "login_bypass=1"},
		"open without a role":       {world{roles: "open"}, "login_bypass=1"},
		"open to the uninvited":     {world{guests: "open"}, "login_bypass=1"},
		"the wrong page for them":   {world{guests: "other"}, ""},
		"roles can't be checked":    {world{roles: "other"}, ""},
		"nobody can't sign in":      {world{stuck: true}, ""},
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

// Without the settings for the other users, only the first is asked as.
func TestWithoutOtherUsers(t *testing.T) {
	w := &world{roles: "open", guests: "open"}
	p, _ := setup(t, w)
	if p.cfg.NoRoleUser, p.cfg.UninvitedUser = "", ""; New(p.cfg, p.log).refused != nil {
		t.Fatal("asks as someone without a name")
	}
	p.refused = nil
	if err := p.round(t.Context()); err != nil || w.logins != 1 {
		t.Fatal(err, w.logins)
	}
}

func TestPasswordGoesOnlyToTheIssuer(t *testing.T) {
	w := &world{formTo: "https://login.example.com.evil.example.com/realms/apps/do"}
	p, _ := setup(t, w)
	if err := p.round(t.Context()); err == nil || w.posted != nil {
		t.Fatal(err, w.posted)
	}
}
