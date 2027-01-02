package publisher

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar/keycloaktest"
)

// The way from the console to the login and back, in a browser: ../../browser/login.
// It needs the proxy of ../../compose.test.yaml, which expects the publisher at 8198.
func TestTheLoginInABrowser(t *testing.T) {
	if os.Getenv("TEST_LOGIN_BROWSER") == "" {
		t.Skip("TEST_LOGIN_BROWSER isn't set: see README.md")
	}
	kc := keycloaktest.New(t)
	e, _ := setupRoles(t)
	e.cfg.PublicURL, e.cfg.Issuer = "http://localhost:8199", "http://localhost:8183/realms/"+keycloaktest.Realm
	e.cfg.KeysClient, e.cfg.RegistrarKeyFile = keycloaktest.KeysClient, filepath.Join(e.cfg.DataDir, "registrar-key")
	if err := os.WriteFile(e.cfg.RegistrarKeyFile, []byte(strings.Repeat("r", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	// Not kc.URL: this login takes a token only at the address that it was made for.
	r := httptest.NewServer(registrar.New(registrar.Config{URL: "http://localhost:8183", Realm: keycloaktest.Realm, KeyFile: e.cfg.RegistrarKeyFile,
		KeysClient: keycloaktest.KeysClient, KeysReturn: e.cfg.PublicURL + KeysReturn}, slog.New(slog.NewJSONHandler(e.logged, nil))).Handler())
	t.Cleanup(r.Close)
	e.cfg.RegistrarURL = r.URL
	e.start()
	e.behindProxy()

	admin := kc.Admin(t)
	name, password := keycloaktest.Name(), "a-one-time-password-of-the-registrar"
	made := kc.Do(t, admin, "POST", "/users", keycloaktest.NewUser(name, password, keycloaktest.Group))
	if made.Status != 201 {
		t.Fatal(made)
	}
	e.role(as{id: made.ID(), name: name}, access.Creator)
	other := keycloaktest.Name()
	if a := kc.Do(t, admin, "POST", "/users", map[string]any{"username": other, "enabled": true, "email": other + "@example.com", "firstName": "Kim", "lastName": "Example",
		"credentials": []any{map[string]any{"type": "password", "value": "several words of my own", "temporary": false}}}); a.Status != 201 {
		t.Fatal(a)
	}
	// As if one had signed in more than five minutes ago.
	const again = "/authentication/required-actions/UPDATE_PASSWORD/config"
	if a := kc.Do(t, admin, "PUT", again, map[string]any{"config": map[string]string{"max_auth_age": "0"}}); a.Status != 204 {
		t.Fatal(a)
	}
	t.Cleanup(func() { kc.Do(t, kc.Admin(t), "DELETE", again, nil) })

	e.inBrowser("account.js", "E2E_USER="+name, "E2E_PASSWORD="+password, "E2E_OTHER="+other)
}

// The proxy knows one address, so one test at a time has it.
var proxied sync.Mutex

// behindProxy serves the publisher where the proxy looks for it.
func (e *env) behindProxy() {
	e.t.Helper()
	proxied.Lock()
	e.t.Cleanup(proxied.Unlock)
	l, err := net.Listen("tcp", "127.0.0.1:8198")
	if err != nil {
		e.t.Fatal(err)
	}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: e.p.Handler()}}
	s.Start()
	e.t.Cleanup(s.Close)
}

// inBrowser runs one of the tests in ../../browser/login.
func (e *env) inBrowser(test string, env ...string) {
	e.t.Helper()
	c := exec.CommandContext(e.t.Context(), "npx", "playwright", "test", "--config", "login")
	c.Dir = "../../browser"
	c.Env = append(append(os.Environ(), "E2E_TEST="+test), env...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		e.t.Fatal(err)
	}
	if strings.Contains(e.logged.String(), "code=") {
		e.t.Error("the login's codes are in the log")
	}
}

// Somebody new, from a link to what it is for, with the real registrar and login.
func TestJoiningInABrowser(t *testing.T) {
	if os.Getenv("TEST_LOGIN_BROWSER") == "" {
		t.Skip("TEST_LOGIN_BROWSER isn't set: see README.md")
	}
	kc := keycloaktest.New(t)
	e, f := vouching(t)
	e.admin("POST", "/creator-invites/anna/1")
	_, text := e.browse(anna, "POST", invitesPage, url.Values{}, nil)
	invite := regexp.MustCompile(`https://console\.example\.com(/join/-/[^<]+)<`).FindStringSubmatch(text)
	if invite == nil {
		t.Fatal(text)
	}
	links := []string{"E2E_APP=" + e.link("todo"), "E2E_MANY=" + e.creatorLink(5), "E2E_ONE=" + invite[1]}

	e.cfg.PublicURL, e.cfg.Issuer = "http://localhost:8199", "http://localhost:8183/realms/"+keycloaktest.Realm
	cfg := f.cfg
	cfg.URL, cfg.Realm, cfg.PeopleClient, cfg.PeopleSecretFile, cfg.VouchIssuer = "http://localhost:8183", keycloaktest.Realm, keycloaktest.PeopleClient, kc.PeopleFile, keycloaktest.VouchIssuer
	if err := os.WriteFile(cfg.VouchSecretFile, []byte(keycloaktest.VouchSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	g := registrar.New(cfg, f.log)
	orders, login := httptest.NewServer(g.Handler()), httptest.NewServer(g.LoginHandler())
	t.Cleanup(orders.Close)
	t.Cleanup(login.Close)
	e.cfg.RegistrarURL, e.cfg.JoinClient = orders.URL, keycloaktest.JoinClient
	e.cfg.JoinProvider = kc.Provider(t, login.URL, e.cfg.PublicURL+vouchPath)
	e.start()
	e.behindProxy()

	other := keycloaktest.Name()
	if a := kc.Do(t, kc.Admin(t), "POST", "/users", map[string]any{"username": other, "enabled": true, "email": other + "@example.com", "firstName": "Kim", "lastName": "Example",
		"credentials": []any{map[string]any{"type": "password", "value": "several words of my own", "temporary": false}}}); a.Status != 201 {
		t.Fatal(a)
	}
	e.inBrowser("join.js", append(links, "E2E_OTHER="+other, "E2E_NAME="+keycloaktest.Name()[:20])...)
	if n := e.count(`SELECT count(*) FROM joins WHERE state = 'ordered'`); n != 0 {
		t.Error("places are still held:", e.states())
	}
	e.noTrace("@example.net")
}
