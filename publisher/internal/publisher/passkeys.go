package publisher

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// People are asked once whether they want a passkey: on a page of its own after
// joining, and if they were here before, in a row under Apps (docs/24, D8 and OD5).
// users.passkey_asked says that they needn't be asked any more.

const (
	firstPasskeyPath = "/joining/passkey"
	firstPasskey     = "first-passkey" // what one goes to the login for, as in accountActions
	noPasskeyPath    = "/account/passkey/not-now"
)

func (p *Publisher) asksForPasskeys() bool { return p.vouches() && p.cfg.AccountClient != "" }

// wantsAsking says whether someone wasn't asked yet.
func (p *Publisher) wantsAsking(ctx context.Context, u User) (ask bool, err error) {
	if !p.asksForPasskeys() {
		return false, nil
	}
	err = p.db.QueryRowContext(ctx, `SELECT passkey_asked IS NULL FROM users WHERE id = $1`, u.ID).Scan(&ask)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return ask, err
}

// asked notes that they needn't be asked any more.
func (p *Publisher) asked(ctx context.Context, u User) error {
	_, err := p.db.ExecContext(ctx, `UPDATE users SET passkey_asked = $1 WHERE id = $2 AND passkey_asked IS NULL`, time.Now().Unix(), u.ID)
	return err
}

// afterJoining is where one goes next: to the question, or to what one joined.
func (p *Publisher) afterJoining(ctx context.Context, u User, app string) (string, error) {
	ask, err := p.wantsAsking(ctx, u)
	if err != nil {
		return "", cantNow(err)
	}
	if ask {
		return firstPasskeyPath, nil
	}
	return p.joinLeads(app), nil
}

func joinedTitle(app string) string {
	if app == creatorPart {
		return "You can publish apps"
	}
	return "You can open " + app
}

// joined leads on. It isn't a redirect: browsers apply form-action to where a form
// leads in the end.
func (p *Publisher) joined(rw http.ResponseWriter, app, to string) {
	rw.Header().Set("Refresh", "0; url="+to)
	p.showJoin(rw, http.StatusOK, &console.Joined{Frame: joinFrame(joinedTitle(app)), App: joinApp(app), Open: to})
}

// joinedLink is whether a link's cookie names something to go on to.
func joinedLink(app string) bool { return app == creatorPart || appRE.MatchString(app) }

func (p *Publisher) firstPasskeyPage(rw http.ResponseWriter, r *http.Request, u User, app, _ string) error {
	if !joinedLink(app) {
		return errLink
	}
	ask, err := p.wantsAsking(r.Context(), u)
	if err != nil {
		return cantNow(err)
	}
	if !ask {
		http.Redirect(rw, r, p.joinLeads(app), http.StatusSeeOther)
		return nil
	}
	p.showJoin(rw, http.StatusOK, &console.FirstPasskey{Frame: joinFrame(joinedTitle(app)), App: joinApp(app), Open: p.joinLeads(app)})
	return nil
}

func (p *Publisher) noPasskey(rw http.ResponseWriter, r *http.Request, u User, app, _ string) error {
	if !joinedLink(app) {
		return errLink
	}
	if err := p.asked(r.Context(), u); err != nil {
		return cantNow(err)
	}
	p.joined(rw, app, p.joinLeads(app))
	return nil
}

func (p *Publisher) passkeyRow(needs func(q access.Question, pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	needs(access.OpenApps, "POST "+noPasskeyPath, func(rw http.ResponseWriter, r *http.Request, u User) error {
		if err := p.asked(r.Context(), u); err != nil {
			return err
		}
		http.Redirect(rw, r, "/", http.StatusSeeOther)
		return nil
	})
}
