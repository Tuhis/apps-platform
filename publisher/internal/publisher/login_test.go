package publisher

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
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
	e.start()
	l, err := net.Listen("tcp", "127.0.0.1:8198")
	if err != nil {
		t.Fatal(err)
	}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: e.p.Handler()}}
	s.Start()
	t.Cleanup(s.Close)

	admin := kc.Admin(t)
	name, password := keycloaktest.Name(), "a-one-time-password-of-the-registrar"
	made := kc.Do(t, admin, "POST", "/users", keycloaktest.NewUser(name, password, keycloaktest.Group))
	if made.Status != 201 {
		t.Fatal(made)
	}
	e.role(as{id: made.ID(), name: name}, access.Creator)
	// As if one had signed in more than five minutes ago.
	const again = "/authentication/required-actions/UPDATE_PASSWORD/config"
	if a := kc.Do(t, admin, "PUT", again, map[string]any{"config": map[string]string{"max_auth_age": "0"}}); a.Status != 204 {
		t.Fatal(a)
	}
	t.Cleanup(func() { kc.Do(t, kc.Admin(t), "DELETE", again, nil) })

	c := exec.CommandContext(t.Context(), "npx", "playwright", "test", "--config", "login")
	c.Dir = "../../browser"
	c.Env = append(os.Environ(), "E2E_USER="+name, "E2E_PASSWORD="+password)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.logged.String(), "code=") {
		t.Error("the login's codes are in the log")
	}
}
