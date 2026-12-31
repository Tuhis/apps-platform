package publisher

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// leave starts a trip to the login, and returns its address and the cookie.
func (e *env) leave(who as, what string) (*url.URL, *http.Cookie) {
	e.t.Helper()
	resp, text := e.open(who, "GET", "/account/"+what, nil)
	to, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode != 303 || len(resp.Cookies()) != 1 {
		e.t.Fatal(resp.StatusCode, resp.Header, err, text)
	}
	return to, resp.Cookies()[0]
}

func (e *env) comeBack(who as, query, cookie string) (*http.Response, string) {
	e.t.Helper()
	return e.open(who, "GET", "/account/done?"+query, map[string]string{"Cookie": accountCookie + "=" + cookie})
}

func TestTheWayToTheLogin(t *testing.T) {
	e := setup(t)
	seen := map[string]bool{}
	for what, action := range map[string]string{"passkey": "webauthn-register-passwordless", "password": "UPDATE_PASSWORD"} {
		to, c := e.leave(anna, what)
		if got := to.Scheme + "://" + to.Host + to.Path; got != e.cfg.Issuer+"/protocol/openid-connect/auth" {
			t.Error(got)
		}
		q := to.Query()
		for name, want := range map[string]string{"client_id": "account-actions", "response_type": "code", "scope": "openid", "redirect_uri": "https://console.example.com/account/done",
			"kc_action": action, "login_hint": "anna", "code_challenge_method": "S256"} {
			if q.Get(name) != want || len(q[name]) != 1 {
				t.Errorf("%s: %s is %q", what, name, q[name])
			}
		}
		// What browsers ask of the prefix, without which an app could set it. It
		// has to come along from the login, so it can't be Strict.
		if !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || c.Path != "/" || c.Domain != "" || !c.HttpOnly || c.MaxAge != 3600 || c.SameSite != http.SameSiteLaxMode {
			t.Error(c)
		}
		if len(q.Get("state")) < 26 || len(q.Get("code_challenge")) != 43 || !strings.Contains(c.Value, q.Get("state")) || strings.Contains(c.Value, q.Get("code_challenge")) {
			t.Error(q, c)
		}
		for range 2 {
			again, _ := e.leave(anna, what)
			for _, name := range []string{"state", "code_challenge"} {
				if v := again.Query().Get(name); seen[v] || v == q.Get(name) {
					t.Errorf("%s is used twice: %s", name, v)
				} else {
					seen[v] = true
				}
			}
		}
	}
}

func TestWhatOneComesBackTo(t *testing.T) {
	e := setup(t)
	for _, c := range []struct{ what, answer, want string }{
		{"passkey", "kc_action_status=success", "Your passkey is ready."},
		{"password", "kc_action_status=success", "Your password is changed."},
		{"passkey", "kc_action_status=cancelled", "Nothing was changed."},
		{"password", "kc_action_status=cancelled", "Nothing was changed."},
		{"passkey", "kc_action_status=error", "That didn’t work."},
		{"password", "", "That didn’t work."},
		{"password", "error=temporarily_unavailable&kc_action_status=success", "That didn’t work."},
	} {
		to, cookie := e.leave(anna, c.what)
		query := "code=the-code-123&" + c.answer + "&state=" + to.Query().Get("state")
		resp, text := e.comeBack(anna, query, cookie.Value)
		if resp.StatusCode != 200 || !strings.Contains(text, c.want) || strings.Contains(text, "the-code-123") {
			t.Errorf("%s, %s: %d %s", c.what, c.answer, resp.StatusCode, text)
		}
		if again := `href="/account/` + c.what + `"`; strings.Contains(text, again) == strings.Contains(text, "tick") {
			t.Errorf("%s, %s: trying again is offered if and only if it didn't work: %s", c.what, c.answer, text)
		}
		if left := resp.Cookies(); len(left) != 1 || left[0].Name != accountCookie || left[0].MaxAge >= 0 {
			t.Error("the cookie stays:", left)
		}
	}
	if strings.Contains(e.logged.String(), "the-code-123") {
		t.Error("the code is in the log")
	}
}

// Nobody can make a link that says that something was done.
func TestAnAnswerThatNobodyAskedFor(t *testing.T) {
	e := setup(t)
	to, cookie := e.leave(anna, "password")
	other, _ := e.leave(anna, "password")
	right := to.Query().Get("state")
	for name, c := range map[string][2]string{
		"no cookie":        {right, ""},
		"no state":         {"", cookie.Value},
		"neither":          {"", ""},
		"only the kind":    {"", ".password"},
		"another state":    {other.Query().Get("state"), cookie.Value},
		"an unknown thing": {right, right + ".email"},
		"no thing":         {right, right},
	} {
		resp, text := e.comeBack(anna, "kc_action_status=success&state="+c[0], c[1])
		if resp.StatusCode != 303 || resp.Header.Get("Location") != "/account" || strings.Contains(text, "changed") {
			t.Errorf("%s: %d %v %s", name, resp.StatusCode, resp.Header, text)
		}
	}
	if resp, text := e.comeBack(anna, "kc_action_status=success&state="+right, cookie.Value); resp.StatusCode != 200 || !strings.Contains(text, "is changed") {
		t.Fatal(resp.StatusCode, text)
	}
}

func TestWhoHasAnAccountPage(t *testing.T) {
	e, _ := setupRoles(t)
	e.role(anna, access.Creator)
	e.role(bob, access.Viewer)
	const agents, menu = "signs out your agents", `href="/account"`
	for who, creator := range map[as]bool{anna: true, bob: false} {
		resp, text := e.open(who, "GET", "/account", nil)
		if resp.StatusCode != 200 || !strings.Contains(text, who.name) || strings.Contains(text, agents) != creator ||
			!strings.Contains(text, `href="`+e.cfg.Issuer+`/account/account-security/signing-in"`) {
			t.Errorf("%s: %d %s", who.name, resp.StatusCode, text)
		}
		if _, text := e.open(who, "GET", "/", nil); !strings.Contains(text, menu) {
			t.Errorf("%s has no way to it: %s", who.name, text)
		}
	}
	if resp, text := e.open(as{id: "id-stranger", name: "stranger"}, "GET", "/account", nil); resp.StatusCode != 403 || strings.Contains(text, menu) {
		t.Error(resp.StatusCode, text)
	}
}

func TestWithoutTheLoginsClient(t *testing.T) {
	e := setup(t)
	e.cfg.AccountClient = ""
	e.start()
	for _, path := range []string{"/account", "/account/passkey", "/account/password", "/account/done"} {
		if resp, _ := e.open(anna, "GET", path, nil); resp.StatusCode != 404 {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	if _, text := e.open(anna, "GET", "/", nil); strings.Contains(text, "/account") {
		t.Error(text)
	}
}
