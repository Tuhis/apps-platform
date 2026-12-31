package publisher

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// keysRegistrar answers one code with this. The registrar's own tests have a real
// login, and so has TestTheLoginInABrowser.
type keysRegistrar struct {
	sync.Mutex
	answer string
	orders []struct{ Code, Verifier string }
}

func (f *keysRegistrar) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	var o struct{ Code, Verifier string }
	json.NewDecoder(r.Body).Decode(&o)
	f.orders = append(f.orders, o)
	if r.URL.Path != "/keys" || f.answer == "" {
		rw.WriteHeader(502)
		return
	}
	io.WriteString(rw, f.answer)
}

func (f *keysRegistrar) says(answer string) {
	f.Lock()
	defer f.Unlock()
	f.answer = answer
}

func (e *env) lists() *keysRegistrar {
	e.t.Helper()
	f := &keysRegistrar{}
	s := httptest.NewServer(f)
	e.t.Cleanup(s.Close)
	e.cfg.KeysClient, e.cfg.RegistrarURL, e.cfg.RegistrarKeyFile = "account-keys", s.URL, filepath.Join(e.cfg.DataDir, "registrar-key")
	if err := os.WriteFile(e.cfg.RegistrarKeyFile, []byte(strings.Repeat("r", 40)), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.start()
	return f
}

func (e *env) list(who as, query, cookie string) (*http.Response, string) {
	e.t.Helper()
	return e.open(who, "GET", KeysReturn+"?"+query, map[string]string{"Cookie": keysCookie + "=" + cookie})
}

const (
	oneKey  = `{"id":"k-1","name":"My phone","made":"2026-12-31T14:20:00Z"}`
	another = `{"id":"k-2","name":"","made":"2026-11-30T14:20:00Z"}`
)

func keysOf(who as, password string, keys ...string) string {
	return `{"id":"` + who.id + `","password":` + password + `,"passkeys":[` + strings.Join(keys, ",") + `]}`
}

func TestTheListOfPasskeys(t *testing.T) {
	e := setup(t)
	f := e.lists()
	if _, text := e.open(anna, "GET", "/account", nil); !strings.Contains(text, `href="/account/passkeys"`) || strings.Contains(text, "account-security") {
		t.Error(text)
	}
	remove := func(id string) string { return `href="/account/passkeys/remove?id=` + id + `"` }
	for name, c := range map[string]struct {
		answer    string
		has, hasn []string
	}{
		"two, no password": {keysOf(anna, "false", oneKey, another), []string{"My phone", "31 Dec 2026", remove("k-1"), remove("k-2"), "no password"}, []string{"only way"}},
		"one, a password":  {keysOf(anna, "true", oneKey), []string{remove("k-1"), "with your password"}, []string{"only way"}},
		// Nobody is led to lock themselves out.
		"one, no password": {keysOf(anna, "false", oneKey), []string{"My phone", "only way", `href="/account/password"`}, []string{"passkeys/remove"}},
		"none":             {keysOf(anna, "true"), []string{"none yet"}, []string{"passkeys/remove"}},
		"somebody else's":  {keysOf(bob, "true", oneKey), []string{"another account"}, []string{"My phone", "passkeys/remove"}},
		"no list":          {"", []string{"isn’t there", "account-security/signing-in"}, []string{"none yet"}},
	} {
		f.says(c.answer)
		to, cookie := e.leave(anna, "passkeys")
		resp, text := e.list(anna, "code=the-code-123&state="+to.Query().Get("state"), cookie.Value)
		if resp.StatusCode != 200 || strings.Contains(text, "the-code-123") {
			t.Errorf("%s: %d %s", name, resp.StatusCode, text)
		}
		for _, s := range c.has {
			if !strings.Contains(text, s) {
				t.Errorf("%s: no %q in %s", name, s, text)
			}
		}
		for _, s := range c.hasn {
			if strings.Contains(text, s) {
				t.Errorf("%s: %q in %s", name, s, text)
			}
		}
		if left := resp.Cookies(); len(left) != 1 || left[0].Name != keysCookie || left[0].MaxAge >= 0 {
			t.Error("the cookie stays:", left)
		}
		// The registrar got what answers the challenge.
		sum := sha256.Sum256([]byte(f.orders[len(f.orders)-1].Verifier))
		if got := f.orders[len(f.orders)-1]; got.Code != "the-code-123" || base64.RawURLEncoding.EncodeToString(sum[:]) != to.Query().Get("code_challenge") {
			t.Error(name, got)
		}
		if strings.Contains(e.logged.String(), "the-code-123") || strings.Contains(e.logged.String(), f.orders[len(f.orders)-1].Verifier) {
			t.Error("the code or its answer is in the log")
		}
	}
	// The login's refusal asks nobody, and doesn't go in circles.
	n := len(f.orders)
	to, cookie := e.leave(anna, "passkeys")
	if resp, text := e.list(anna, "error=access_denied&state="+to.Query().Get("state"), cookie.Value); resp.StatusCode != 200 || !strings.Contains(text, "isn’t there") || len(f.orders) != n {
		t.Error(resp.StatusCode, text)
	}
}

func TestTheWayToTheList(t *testing.T) {
	e := setup(t)
	f := e.lists()
	f.says(keysOf(anna, "true", oneKey))
	to, c := e.leave(anna, "passkeys")
	q := to.Query()
	for name, want := range map[string]string{"client_id": "account-keys", "scope": "openid", "redirect_uri": "https://console.example.com" + KeysReturn, "kc_action": "", "code_challenge_method": "S256", "login_hint": "anna"} {
		if q.Get(name) != want {
			t.Errorf("%s is %q", name, q[name])
		}
	}
	if c.Name != keysCookie || !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || strings.Contains(to.String(), strings.Split(c.Value, ".")[1]) {
		t.Error(c, to)
	}
	// A code that somebody else put into a link is never redeemed.
	for name, v := range map[string][2]string{"no cookie": {q.Get("state"), ""}, "no state": {"", c.Value}, "neither": {"", ""}, "only the answer": {"", ".x"}, "another": {"x", c.Value}} {
		if resp, _ := e.list(anna, "code=x&state="+v[0], v[1]); resp.StatusCode != 303 || resp.Header.Get("Location") != "/account/passkeys" || len(f.orders) != 0 {
			t.Errorf("%s: %d %v", name, resp.StatusCode, resp.Header)
		}
	}
	if resp, _ := e.list(anna, "code=x&state="+q.Get("state"), c.Value); resp.StatusCode != 200 || len(f.orders) != 1 {
		t.Error(resp.StatusCode)
	}
}

func TestRemovingAPasskey(t *testing.T) {
	e := setup(t)
	e.lists()
	to, c := e.leave(anna, "passkeys/remove?id=k-1")
	if q := to.Query(); q.Get("kc_action") != "delete_credential:k-1" || q.Get("client_id") != "account-actions" || q.Get("redirect_uri") != "https://console.example.com/account/done" {
		t.Error(q)
	}
	for answer, want := range map[string]string{"success": "Your passkey is removed.", "cancelled": "Nothing was changed.", "error": "That didn’t work."} {
		resp, text := e.comeBack(anna, "kc_action_status="+answer+"&state="+to.Query().Get("state"), c.Value)
		if resp.StatusCode != 200 || !strings.Contains(text, want) || !strings.Contains(text, `href="/account/passkeys"`) {
			t.Errorf("%s: %d %s", answer, resp.StatusCode, text)
		}
	}
	for _, id := range []string{"", "a b", "k-1:x", "k&kc_action=UPDATE_PASSWORD", strings.Repeat("a", 65)} {
		if resp, _ := e.open(anna, "GET", "/account/passkeys/remove?id="+url.QueryEscape(id), nil); resp.StatusCode != 303 || resp.Header.Get("Location") != "/account/passkeys" {
			t.Errorf("%q: %d %v", id, resp.StatusCode, resp.Header)
		}
	}
}

func TestWhoHasTheList(t *testing.T) {
	e, _ := setupRoles(t)
	f := e.lists()
	f.says(keysOf(bob, "true", oneKey))
	e.role(bob, access.Viewer)
	to, c := e.leave(bob, "passkeys")
	if resp, text := e.list(bob, "code=x&state="+to.Query().Get("state"), c.Value); resp.StatusCode != 200 || !strings.Contains(text, "My phone") {
		t.Error(resp.StatusCode, text)
	}
	paths := []string{"/account/passkeys", KeysReturn, "/account/passkeys/remove?id=k-1"}
	for _, path := range paths {
		if resp, _ := e.open(as{id: "id-stranger", name: "stranger"}, "GET", path, nil); resp.StatusCode != 403 {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	// Without the setting, or the registrar, the page leads to the login's list.
	for _, off := range []func(){func() { e.cfg.KeysClient = "" }, func() { e.cfg.KeysClient, e.cfg.RegistrarURL = "account-keys", "" }} {
		off()
		e.start()
		for _, path := range paths {
			if resp, _ := e.open(bob, "GET", path, nil); resp.StatusCode != 404 {
				t.Errorf("%s: %d", path, resp.StatusCode)
			}
		}
		if _, text := e.open(bob, "GET", "/account", nil); !strings.Contains(text, "account-security/signing-in") {
			t.Error(text)
		}
	}
}
