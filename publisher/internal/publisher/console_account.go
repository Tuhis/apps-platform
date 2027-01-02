package publisher

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// How one signs in (docs/18-your-account.md). The login changes passkeys and
// passwords on its own pages. This sends people there and says how it went.

const accountCookie = "__Host-account"

// accountActions are what the login calls the things that one can do there.
var accountActions = map[string]string{"passkey": "webauthn-register-passwordless", "password": "UPDATE_PASSWORD"}

// removal is the third: it needs a passkey's ID.
const removal = "removal"

func (p *Publisher) accountPages(needs func(q access.Question, pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	needs(access.OpenApps, "GET /account", func(rw http.ResponseWriter, r *http.Request, u User) error {
		f, err := p.frame(r.Context(), u, "Your account", "")
		if err != nil {
			return err
		}
		keys := p.loginsList()
		if p.listsKeys() {
			keys = "/account/passkeys"
		}
		p.show(rw, http.StatusOK, &console.Account{Frame: f, Keys: keys})
		return nil
	})
	for what, action := range accountActions {
		needs(access.OpenApps, "GET /account/"+what, func(rw http.ResponseWriter, r *http.Request, u User) error {
			p.leaveFor(rw, r, u, what, action)
			return nil
		})
	}
	needs(access.OpenApps, "GET /account/done", p.accountDone)
	if p.listsKeys() {
		p.keysPages(needs)
	}
	if p.asksForPasskeys() {
		p.passkeyRow(needs)
	}
}

func (p *Publisher) leaveFor(rw http.ResponseWriter, r *http.Request, u User, what, action string) {
	state := rand.Text()
	setAccount(rw, accountCookie, state+"."+what, 3600)
	http.Redirect(rw, r, p.accountAt(u, action, state), http.StatusSeeOther)
}

// setAccount sets a cookie that has to come along when the login sends the
// browser back, so it is Lax.
func setAccount(rw http.ResponseWriter, name, value string, seconds int) {
	http.SetCookie(rw, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: seconds, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// accountAt is the login's address for one action. The login gives a code with
// its answer, which is of no use here. Nobody can redeem it, as what the
// challenge is made from is forgotten at once.
func (p *Publisher) accountAt(u User, action, state string) string {
	q := p.loginAt(u, p.cfg.AccountClient, "/account/done", state, rand.Text()+rand.Text())
	q.Set("kc_action", action)
	return p.cfg.Issuer + "/protocol/openid-connect/auth?" + q.Encode()
}

func (p *Publisher) loginAt(u User, client, back, state, verifier string) url.Values {
	challenge := sha256.Sum256([]byte(verifier))
	return url.Values{
		"client_id": {client}, "response_type": {"code"}, "scope": {"openid"},
		"redirect_uri": {p.cfg.PublicURL + back}, "state": {state}, "login_hint": {u.Name},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
	}
}

// accountDone is where the login sends people back to. Only an answer to what
// this browser asked for is shown: else a link could say that a password was
// changed.
func (p *Publisher) accountDone(rw http.ResponseWriter, r *http.Request, u User) error {
	q := r.URL.Query()
	state, what := "", ""
	if c, err := r.Cookie(accountCookie); err == nil {
		state, what, _ = strings.Cut(c.Value, ".")
	}
	if state == "" || q.Get("state") != state || accountActions[what] == "" && what != removal && what != firstPasskey {
		http.Redirect(rw, r, "/account", http.StatusSeeOther)
		return nil
	}
	page := &console.AccountDone{What: what, Lists: p.listsKeys()}
	if what == firstPasskey {
		page.What = "passkey"
		// From our own cookie, so it is what they joined.
		if c, err := r.Cookie(joinCookie); err == nil {
			if app, _, ok := strings.Cut(c.Value, "/"); ok && joinedLink(app) {
				page.App, page.Next, page.Again = joinApp(app), p.joinLeads(app), firstPasskeyPath+"/add"
			}
		}
	}
	title := "That didn’t work"
	switch status := q.Get("kc_action_status"); {
	case q.Has("error"):
		p.log.Warn("the login failed at an account", "user", u.ID, "what", what, "error", clean(cut(q.Get("error"), 100)))
	case status == "success":
		page.Done, title = true, "Done"
	case status == "cancelled":
		page.Cancelled, title = true, "Nothing was changed"
	default:
		p.log.Warn("the login failed at an account", "user", u.ID, "what", what, "status", clean(cut(status, 100)))
	}
	if what == firstPasskey || page.Done && page.What == "passkey" {
		if err := p.asked(r.Context(), u); err != nil {
			return err
		}
	}
	var err error
	if page.Frame, err = p.frame(r.Context(), u, title, ""); err != nil {
		return err
	}
	setAccount(rw, accountCookie, "", -1)
	p.show(rw, http.StatusOK, page)
	return nil
}
