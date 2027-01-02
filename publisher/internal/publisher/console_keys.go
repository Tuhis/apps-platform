package publisher

import (
	"crypto/rand"
	"net/http"
	"strings"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

// The list of one's passkeys (docs/18-your-account.md, D10 to D12). The login
// gives the browser a code, and only the registrar can reach the login to turn it
// into the list. No token gets here.

const (
	keysCookie = "__Host-passkeys"
	// KeysReturn is where the login sends people back to with that code.
	KeysReturn = "/account/passkeys/list"
)

func (p *Publisher) listsKeys() bool { return p.cfg.KeysClient != "" && p.registrar != nil }

// loginsList is the login's own page for the same.
func (p *Publisher) loginsList() string { return p.cfg.Issuer + "/account/account-security/signing-in" }

func (p *Publisher) keysPages(needs func(q access.Question, pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	needs(access.OpenApps, "GET /account/passkeys", func(rw http.ResponseWriter, r *http.Request, u User) error {
		// Who has this browser's cookie could ask the login for a list themselves.
		state, verifier := rand.Text(), rand.Text()+rand.Text()
		setAccount(rw, keysCookie, state+"."+verifier, 3600)
		http.Redirect(rw, r, p.cfg.Issuer+"/protocol/openid-connect/auth?"+p.loginAt(u, p.cfg.KeysClient, KeysReturn, state, verifier).Encode(), http.StatusSeeOther)
		return nil
	})
	needs(access.OpenApps, "GET "+KeysReturn, p.keysList)
	needs(access.OpenApps, "GET /account/passkeys/remove", func(rw http.ResponseWriter, r *http.Request, u User) error {
		id := r.URL.Query().Get("id")
		if !registrar.KeyID.MatchString(id) {
			http.Redirect(rw, r, "/account/passkeys", http.StatusSeeOther)
			return nil
		}
		// The login shows which one it is and asks first. It knows only one's own.
		p.leaveFor(rw, r, u, removal, "delete_credential:"+id)
		return nil
	})
}

func (p *Publisher) keysList(rw http.ResponseWriter, r *http.Request, u User) error {
	q := r.URL.Query()
	state, verifier := "", ""
	if c, err := r.Cookie(keysCookie); err == nil {
		state, verifier, _ = strings.Cut(c.Value, ".")
	}
	if state == "" || q.Get("state") != state {
		// Also when the page is loaded again, which then gets a new list.
		http.Redirect(rw, r, "/account/passkeys", http.StatusSeeOther)
		return nil
	}
	setAccount(rw, keysCookie, "", -1)
	f, err := p.frame(r.Context(), u, "Your passkeys", "")
	if err != nil {
		return err
	}
	page := &console.Passkeys{Frame: f, Login: p.loginsList()}
	var k *registrar.Keys
	if q.Has("error") {
		p.log.Warn("the login gave no code for the list of passkeys", "user", u.ID, "error", clean(cut(q.Get("error"), 100)))
	} else if k, err = p.registrar.Keys(r.Context(), q.Get("code"), verifier); err != nil {
		p.log.Warn("no list of passkeys", "user", u.ID, "err", err)
	}
	switch {
	case k == nil:
		page.Failed = true
	case k.ID != u.ID: // one can switch to another account at the login
		page.Other = true
	default:
		page.Password = k.Password
		for _, key := range k.Passkeys {
			page.Keys = append(page.Keys, console.Passkey{ID: key.ID, Name: key.Name, Made: key.Made})
		}
		if len(k.Passkeys) > 0 {
			if err := p.asked(r.Context(), u); err != nil {
				return err
			}
		}
	}
	p.show(rw, http.StatusOK, page)
	return nil
}
