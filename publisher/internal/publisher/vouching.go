package publisher

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

// How someone new joins without a one-time password
// (docs/24-joining-without-a-one-time-password.md). They fill in one page, the
// registrar vouches for them, and the login makes the account and lets them choose
// a password. They come back signed in, and join in the place that was held for
// them, with the checks that hold for everybody (join.go).
//
// A random value stands for one try, as for a one-time password: form. Only the
// page and a cookie have it. The database has its hash, and the registrar knows the
// try by a ticket that is computed from that and the key for links.

const (
	newCookie = "__Host-new"
	goOnPath  = "/join/on"
	vouchPath = "/join/vouch"  // where the login sends the browser for a code
	newPath   = "/joining/new" // and where to in the end: needs the login
)

var (
	errBegun   = refuse("that took too long. Open the link again, and begin anew")
	errFailed  = refuse("the login couldn't make your account. Open the link again, and choose another username or email address")
	errHasDone = refuse("you have joined with this already. Open the link again, and choose “I have an account”")
)

func (p *Publisher) vouches() bool { return p.cfg.JoinClient != "" && p.registrar != nil }

func (k inviteKey) ticket(where, hash string) string {
	return base64.RawURLEncoding.EncodeToString(k.mac("ticket", where, hash))
}

// joinKindOf says which kind a link is, and what its joins call it.
func joinKindOf(app, secret string) (k *joinKind, where string) {
	if app == creatorPart {
		return creatorJoins, creatorLinkName(creatorLinkID(secret))
	}
	return guestJoins, app
}

// try is what a browser that began to join keeps.
type try struct{ form, state, app, secret string }

// tryOf is the browser's, or nil.
func tryOf(r *http.Request) *try {
	c, err := r.Cookie(newCookie)
	if err != nil {
		return nil
	}
	form, rest, _ := strings.Cut(c.Value, ".")
	state, link, _ := strings.Cut(rest, ".")
	app, secret, _ := strings.Cut(link, "/")
	if !formRE.MatchString(form) || state == "" || secret == "" {
		return nil
	}
	return &try{form, state, app, secret}
}

func setLink(rw http.ResponseWriter, app, secret string) {
	http.SetCookie(rw, &http.Cookie{Name: joinCookie, Value: app + "/" + secret, Path: "/", MaxAge: 3600, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// tried finds the join that a form began, whatever became of it, or nil.
func (p *Publisher) tried(ctx context.Context, app, secret, form string) (*openJoin, error) {
	k, where := joinKindOf(app, secret)
	j := openJoin{kind: k, form: hashed(form)}
	err := p.db.QueryRowContext(ctx, `SELECT id, `+k.app+`, `+k.where+`, key, user_id, name, state, taken FROM `+k.table+` WHERE form = $1 AND vouched`, j.form).
		Scan(&j.id, &j.app, &j.where, &j.key, &j.user, &j.name, &j.state, &j.taken)
	if errors.Is(err, sql.ErrNoRows) || err == nil && j.where != where {
		return nil, nil
	} else if err != nil {
		return nil, cantNow(err)
	}
	return &j, nil
}

func (j *openJoin) held() bool {
	return j != nil && j.state == joinOrdered && time.Now().Add(-holdPlace).Unix() < j.taken
}

// begun is what this browser began with this link, and can go on with, or nil.
func (p *Publisher) begun(r *http.Request, app, secret string) (*openJoin, error) {
	t := tryOf(r)
	if t == nil || !p.vouches() || t.app != app || !sameSecret(t.secret, secret) {
		return nil, nil
	}
	j, err := p.tried(r.Context(), app, secret, t.form)
	if err != nil || !j.held() {
		return nil, err
	}
	return j, nil
}

// ownPlace is what this browser holds for the person who is signed in, or 0. If
// that is somebody else, it gives the place up: a link may have only that one.
func (p *Publisher) ownPlace(r *http.Request, u User, app, secret string) (int64, error) {
	j, err := p.begun(r, app, secret)
	if err != nil || j == nil {
		return 0, err
	}
	if j.name == u.Name {
		return j.id, nil
	}
	key, err := p.inviteKey()
	if err == nil {
		err = p.loseVouched(context.WithoutCancel(r.Context()), key, *j)
	}
	if err != nil {
		p.log.Warn("a place is held for nobody, and runs out", "where", j.where, "err", err)
	}
	return 0, nil
}

// loseVouched gives up a join whose owner didn't come back. If the login was told of
// them, it may have made the account.
func (p *Publisher) loseVouched(ctx context.Context, key inviteKey, j openJoin) error {
	maybe := true
	if p.registrar != nil && j.key == key.id() {
		redeemed, err := p.registrar.Redeemed(ctx, key.ticket(j.where, j.form))
		if err != nil && !errors.Is(err, registrar.ErrGone) {
			return err
		}
		maybe = redeemed || err != nil
	}
	message := ""
	if maybe {
		// Somebody who is here may have the name: then the login refused it to this one,
		// or they came back. Nobody must delete them because of this.
		// Who was here before this began is gone from the login, which had the name free.
		var here bool
		if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE name = $1 AND removed IS NULL AND first_seen >= $2)`, j.name, j.taken).Scan(&here); err != nil {
			return err
		}
		maybe = !here
	}
	if maybe {
		message = fmt.Sprintf("%s began to join %s, and didn't finish. Look in the login whether the account is there. Only if it has no password and no role here, delete it, or nobody can have that name", j.name, j.where)
	}
	return p.lose(ctx, j, message)
}

// badPerson is what can't be had of what someone said. They try again.
type badPerson struct {
	first, last, email, username string // why
	name                         string // a username that would do, or what they typed
	goOn                         bool   // they began with this username
}

func (e *badPerson) Error() string {
	return cmp.Or(e.username, e.email, e.first, e.last)
}

// checkPerson looks at everything, so that nobody mends one field after another.
func checkPerson(n registrar.NewPerson) error {
	bad := &badPerson{name: n.Username}
	why := func(n registrar.NewPerson) string {
		if err := n.Check(); err != nil {
			return capital(err.Error()) + "."
		}
		return ""
	}
	const fine = "x"
	bad.email = why(registrar.NewPerson{Email: n.Email, First: fine, Last: fine})
	bad.first = why(registrar.NewPerson{Email: "x@example.com", First: n.First, Last: fine})
	bad.last = why(registrar.NewPerson{Email: "x@example.com", First: fine, Last: n.Last})
	if err := registrar.CheckName(n.Username); err != nil {
		bad.username = capital(err.Error()) + "."
		if good := nameLike(n.Username); good != "" {
			bad.name = good
			bad.username = "A username has only a-z, 0-9, - and _, and starts with a letter. This one would do."
		}
	}
	if bad.Error() == "" {
		return nil
	}
	return bad
}

var (
	notInName = regexp.MustCompile(`[^a-z0-9_-]+`)
	// What doesn't come apart into a letter and its accent.
	plainer = strings.NewReplacer("ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "đ", "d", "ð", "d", "ł", "l", "þ", "th", "ı", "i")
)

// nameLike is a username like what someone typed, or empty if there is none.
func nameLike(typed string) string {
	typed, _, _ = strings.Cut(typed, "@")
	s := notInName.ReplaceAllString(plainer.Replace(strings.Join(console.NameWords(typed), "-")), "")
	s = strings.TrimLeft(s, "0123456789-_")
	s = strings.TrimRight(cut(s, 30), "-_")
	if registrar.CheckName(s) != nil {
		return ""
	}
	return s
}

// vouchFor holds a place for someone new and has the registrar vouch for them. It
// returns the form to go on with: that of the browser's earlier try, if it was the
// same person. Any other earlier try is given up, as a link may have only one place.
func (p *Publisher) vouchFor(ctx context.Context, app, secret, form, earlier string, n registrar.NewPerson) (string, error) {
	if !formRE.MatchString(form) {
		return "", refuse("the form is wrong. Open the link again")
	}
	if err := checkPerson(n); err != nil {
		return "", err
	}
	k, where := joinKindOf(app, secret)
	ctx = context.WithoutCancel(ctx)
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return "", errNoJoins
	}
	again := false // they may have made this account a moment ago
	for i, f := range []string{form, earlier} {
		if f == "" || i == 1 && f == form {
			continue
		}
		j, err := p.tried(ctx, app, secret, f)
		if err != nil {
			return "", err
		} else if j == nil {
			continue
		}
		if f == form {
			form = rand.Text() // it is used up, unless it is for the same once more
			if j.state == joinRecorded || j.state == joinDone {
				return "", errHasDone
			}
		}
		if !j.held() || j.key != key.id() {
			continue
		}
		if j.name == n.Username {
			switch err := p.registrar.Vouch(ctx, key.ticket(where, j.form), n); {
			case err == nil:
				return f, nil
			case errors.Is(err, registrar.ErrDiffers):
				if redeemed, err := p.registrar.Redeemed(ctx, key.ticket(where, j.form)); err != nil {
					return "", errors.Join(errNewOnly, err)
				} else if redeemed {
					return "", &badPerson{name: n.Username, goOn: true, username: "You have begun with this username. Go on with it, or choose another."}
				}
			case !errors.Is(err, registrar.ErrGone):
				return "", notVouched(err, n.Username, true)
			}
			again = true
		}
		if err := p.loseVouched(ctx, key, *j); err != nil {
			return "", errors.Join(errNewOnly, err)
		}
	}

	var place int64
	if k == creatorJoins {
		_, l, e := p.findCreatorLink(ctx, secret)
		if e != nil {
			return "", e
		}
		place, err = p.holdCreator(ctx, l, n.Username, hashed(form), true)
	} else {
		_, l, e := p.findLink(ctx, app, secret)
		if e != nil {
			return "", e
		}
		place, err = p.holdGuest(ctx, l, n.Username, hashed(form), true)
	}
	if err == error(errAlmost) { // the same form at the same time, which has the place
		if j, e := p.tried(ctx, app, secret, form); e != nil || j == nil || j.name != n.Username {
			return "", err
		}
		place = 0
	} else if err != nil {
		return "", err
	}
	if err = p.registrar.Vouch(ctx, key.ticket(where, hashed(form)), n); err == nil {
		return form, nil
	}
	if place != 0 {
		p.giveBack(ctx, k, place)
	}
	return "", notVouched(err, n.Username, again)
}

// notVouched is what someone hears of an error of the registrar's. again is whether
// they may have made that account themselves, a moment ago.
func notVouched(err error, name string, again bool) error {
	switch {
	case errors.Is(err, registrar.ErrInUse) && again:
		return &badPerson{name: name, username: "This username is in use. If you have just made that account yourself, ask the operator for a password. Or choose another username."}
	case errors.Is(err, registrar.ErrInUse):
		return &badPerson{name: name, username: "This username is in use. Choose another."}
	case errors.Is(err, registrar.ErrAddressInUse):
		return &badPerson{name: name, email: "There is an account with this email address. If it is yours, open the link again and choose “I have an account”."}
	}
	return errors.Join(errNewOnly, err)
}

// toLogin begins a trip to the login, which comes back to newPath. Nothing of it is
// kept but the state: the code at its end opens nothing, as in accountAt.
func (p *Publisher) toLogin(rw http.ResponseWriter, app, secret, form string) string {
	state := rand.Text()
	setAccount(rw, newCookie, form+"."+state+"."+app+"/"+secret, 3600)
	q := p.loginAt(User{}, p.cfg.JoinClient, newPath, state, rand.Text()+rand.Text())
	q.Del("login_hint")
	q.Set("kc_idp_hint", p.cfg.JoinProvider)
	return p.cfg.Issuer + "/protocol/openid-connect/auth?" + q.Encode()
}

// newRoutes are the pages for someone new, without a login. handle is joinRoutes'.
func (p *Publisher) newRoutes(mux *http.ServeMux, handle func(pattern string, f func(rw http.ResponseWriter, r *http.Request, app, secret string) error)) {
	show := func(rw http.ResponseWriter, r *http.Request, status int, app string, page *console.JoinPerson) {
		page.Frame, page.App, page.To, page.Form = joinFrame("Make your account"), joinApp(app), r.URL.Path, rand.Text()
		p.showJoin(rw, status, page)
	}
	handle("GET /join/{app}/{secret}/new", func(rw http.ResponseWriter, r *http.Request, app, secret string) error {
		begun, err := p.begun(r, app, secret)
		if err != nil {
			return err
		}
		if _, err := p.inviter(r.Context(), app, secret, begun == nil); err != nil {
			return err
		}
		show(rw, r, http.StatusOK, app, &console.JoinPerson{})
		return nil
	})
	handle("POST /join/{app}/{secret}/new", func(rw http.ResponseWriter, r *http.Request, app, secret string) error {
		r.Body = http.MaxBytesReader(rw, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		// The link first, so that without one that works nothing is told.
		if _, err := p.inviter(r.Context(), app, secret, false); err != nil {
			return err
		}
		said := func(name string) string { return strings.Join(strings.Fields(r.PostForm.Get(name)), " ") }
		n := registrar.NewPerson{Username: strings.ToLower(said("username")), Email: strings.ToLower(said("email")), First: said("first"), Last: said("last")}
		earlier := ""
		if t := tryOf(r); t != nil && t.app == app && sameSecret(t.secret, secret) {
			earlier = t.form
		}
		form, err := p.vouchFor(r.Context(), app, secret, r.PostForm.Get("form"), earlier, n)
		var bad *badPerson
		if errors.As(err, &bad) {
			field := func(value, wrong string) console.JoinField {
				return console.JoinField{Value: clean(strings.ToValidUTF8(cut(value, 300), "")), Wrong: wrong}
			}
			page := &console.JoinPerson{First: field(n.First, bad.first), Last: field(n.Last, bad.last), Email: field(n.Email, bad.email), Username: field(cut(bad.name, 30), bad.username)}
			if bad.goOn {
				page.GoOn = goOnPath
			}
			show(rw, r, http.StatusBadRequest, app, page)
			return nil
		} else if err != nil {
			return err
		}
		// Not a redirect, as in joined.
		to := p.toLogin(rw, app, secret, form)
		rw.Header().Set("Refresh", "0; url="+to)
		p.showJoin(rw, http.StatusOK, &console.JoinOn{Frame: joinFrame("Choose a password"), To: to})
		return nil
	})
	without := func(pattern string, f func(rw http.ResponseWriter, r *http.Request, t *try, j *openJoin) error) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			t := tryOf(r)
			err := error(refuse("open the link again, in the browser that you began with"))
			if t != nil {
				var j *openJoin
				if j, err = p.begun(r, t.app, t.secret); err == nil && j == nil {
					err = errBegun
				} else if err == nil {
					err = f(rw, r, t, j)
				}
			}
			if err != nil {
				p.failJoin(rw, pattern, err)
			}
		})
	}
	without("GET "+goOnPath, func(rw http.ResponseWriter, r *http.Request, t *try, _ *openJoin) error {
		rw.Header().Set("Cache-Control", "no-store")
		http.Redirect(rw, r, p.toLogin(rw, t.app, t.secret, t.form), http.StatusSeeOther)
		return nil
	})
	without("GET "+vouchPath, func(rw http.ResponseWriter, r *http.Request, _ *try, j *openJoin) error {
		q := r.URL.Query()
		if q.Get("client_id") != registrar.LoginID || q.Get("state") == "" {
			return refuse("open the link again")
		}
		key, err := p.inviteKey()
		if err != nil {
			p.logKey(err)
			return errNoJoins
		}
		code, err := p.registrar.VouchCode(r.Context(), key.ticket(j.where, j.form), q.Get("nonce"))
		if errors.Is(err, registrar.ErrGone) {
			return errBegun
		} else if err != nil {
			return errors.Join(errNewOnly, err)
		}
		// Only ever to the login, whatever address the request names.
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(rw, r, p.cfg.Issuer+"/broker/"+url.PathEscape(p.cfg.JoinProvider)+"/endpoint?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusSeeOther)
		return nil
	})
}

// backFromLogin is for someone who has an account now. It joins them without asking
// again, as they asked with the form: the cookie is from there.
func (p *Publisher) backFromLogin(rw http.ResponseWriter, r *http.Request, u User) error {
	ctx, q := context.WithoutCancel(r.Context()), r.URL.Query()
	ask := func() error { // as someone who had an account
		rw.Header().Set("Cache-Control", "no-store")
		http.Redirect(rw, r, joiningPath, http.StatusSeeOther)
		return nil
	}
	t := tryOf(r)
	if t == nil || !sameSecret(t.state, q.Get("state")) {
		return ask()
	}
	setLink(rw, t.app, t.secret)
	if q.Has("error") {
		p.log.Warn("the login made no account", "error", clean(cut(q.Get("error"), 100)))
		return errFailed
	}
	j, err := p.tried(ctx, t.app, t.secret, t.form)
	if err != nil {
		return err
	} else if j == nil {
		return ask()
	}
	if j.name != u.Name {
		from, err := p.invited(ctx, u, t.app, t.secret, !j.held())
		if err != nil {
			return err
		}
		f := joinFrame("You are signed in as " + u.Name)
		f.User = u.Name
		p.showJoin(rw, http.StatusOK, &console.JoinOther{Frame: f, App: joinApp(t.app), For: t.app, From: from, Name: j.name})
		return nil
	}
	switch {
	case j.user == u.ID && j.state == joinDone: // loaded again
	case j.user == u.ID && j.state == joinRecorded:
		if err := p.finish(ctx, j.kind, j.id); err != nil {
			return errors.Join(errAlmost, err)
		}
	default:
		key, err := p.inviteKey()
		if err != nil {
			p.logKey(err)
			return errNoJoins
		}
		if redeemed, err := p.registrar.Redeemed(ctx, key.ticket(j.where, j.form)); err != nil || !redeemed {
			if err != nil {
				p.log.Warn("whether an account is new isn't known", "user", u.ID, "err", err)
			}
			return ask()
		}
		place := int64(0)
		if j.held() {
			place = j.id
		}
		if err := p.joinIn(ctx, u, t.app, t.secret, place); err != nil {
			if (err == error(errLink) || err == error(errAccount)) && place != 0 {
				j.user = u.ID
				p.unused(ctx, *j, err)
			}
			return err
		}
	}
	if err := p.Called(ctx, u, fullNameFrom(r.Header)); err != nil {
		p.log.Error("a name wasn't noted", "user", u.ID, "err", err)
	}
	to, err := p.afterJoining(ctx, u, t.app)
	if err != nil {
		return err
	}
	setAccount(rw, newCookie, "", -1)
	p.joined(rw, t.app, to)
	return nil
}
