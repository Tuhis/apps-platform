package publisher

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

// How people join through a link: docs/03-invite-links.md, "Joining". Someone
// new takes a place first, as making the account takes a while. For someone who
// has an account it is one transaction. Then they get the viewer role, if they
// had none, which the leader does if it fails here.
//
// The pages under joinPath work without a login, so they never look at who the
// headers say it is. The link is in their address and must get into no log.

const (
	joinPath    = "/join/"
	joiningPath = "/joining"    // for people who have an account: needs the login
	joinCookie  = "__Host-join" // a page of another host in the same domain can't set it

	joinOrdered  = "ordered"  // has a place, while the account is made
	joinRecorded = "recorded" // is a guest, and waits for the role
	joinDone     = "done"
	joinClosed   = "closed" // the operator changed the role first
	joinLost     = "lost"   // came to nothing, perhaps after the account was made

	inviteTried  = "invite.tried" // by someone new, under the author's ID
	inviteJoined = "invite.joined"
	inviteLost   = "invite.lost"

	holdPlace    = 10 * time.Minute
	showPassword = 10 * time.Minute
)

// joinKind is what a link lets people do: open an app, or be a creator
// (creators.go).
type joinKind struct {
	table      string
	app, where string // in SQL, from a row of it. where is for messages
	role       access.Role
}

var (
	guestJoins   = &joinKind{"joins", "app", "app", access.Viewer}
	creatorJoins = &joinKind{"creator_joins", "''", "'creator link ' || link", access.Creator}
	joinKinds    = []*joinKind{guestJoins, creatorJoins}
)

var maxJoined = atMost{40, 24 * time.Hour, inviteTried, "new accounts through invite links"}

// What someone is told who can't join.
var (
	errLink    = &userError{status: http.StatusNotFound, text: "this link doesn't work any more. Ask the person who sent it for a new one"}
	errAccount = &userError{status: http.StatusForbidden, text: "this account can't join. Ask the operator"}
	errAlmost  = &userError{status: http.StatusServiceUnavailable, text: "almost there. Try again in a moment"}
	errNoJoins = &userError{status: http.StatusServiceUnavailable, text: "joining isn't possible right now. Try again later"}
	errNewOnly = &userError{status: http.StatusServiceUnavailable, text: "no new accounts can be made right now. Try again later. If you have an account, you can still join with it"}
	errOver    = &userError{status: http.StatusGone, text: "this account is made, but its one-time password is shown for ten minutes only. If you have it, just open the app. If not, ask the operator for a new one"}
)

// cantNow says to try later, and keeps the reason for the log.
func cantNow(err error) error { return errors.Join(errNoJoins, err) }

// link is one that works.
type link struct {
	*invite
	From     string // its author's name
	lastRole int64  // the author's, when they were found to be a creator
}

// findLink returns errLink unless the link is open and its author may publish.
// Whether there is room is another question: a guest needs none.
func (p *Publisher) findLink(ctx context.Context, app, secret string) (inviteKey, *link, error) {
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return nil, nil, errNoJoins
	}
	if !appRE.MatchString(app) {
		return nil, nil, errLink
	}
	i, err := getInvite(ctx, p.db, app)
	if err != nil {
		return nil, nil, cantNow(err)
	}
	if i == nil || i.key != key.id() || !sameSecret(secret, key.secret(app, i.number)) {
		return nil, nil, errLink
	}
	l := &link{invite: i}
	if l.lastRole, _, err = lastRole(ctx, p.db, i.Owner); err != nil {
		return nil, nil, cantNow(err)
	}
	if ok, err := p.access.May(ctx, i.Owner, access.Publish); err != nil {
		return nil, nil, errNoJoins // the access package logs why
	} else if !ok {
		return nil, nil, errLink
	}
	if err := p.db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = $1`, i.Owner).Scan(&l.From); err != nil {
		return nil, nil, cantNow(err)
	}
	return key, l, nil
}

// still returns errLink if the link has ended since it was found, or its author
// has lost their role.
func (l *link) still(ctx context.Context, tx *sql.Tx) error {
	i, err := getInvite(ctx, tx, l.App)
	if err != nil {
		return err
	}
	if i == nil || i.number != l.number || i.Owner != l.Owner {
		return errLink
	}
	if id, role, err := lastRole(ctx, tx, l.Owner); err != nil {
		return err
	} else if id != l.lastRole && role != access.Creator {
		return errLink
	}
	return nil
}

func (p *Publisher) hasRoom(ctx context.Context, q querier, app string) error {
	if n, err := room(ctx, q, app); err != nil {
		return err
	} else if n == 0 {
		return errLink
	}
	return nil
}

// lastRole is someone's newest change of role in the audit log, 0 for none.
func lastRole(ctx context.Context, q querier, user string) (id int64, role access.Role, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, split_part(detail, ' ', 2) FROM audit
		WHERE event = $1 AND split_part(detail, ' ', 1) = $2 ORDER BY id DESC LIMIT 1`, roleChanged, user).Scan(&id, &role)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, role, err
}

// standing is what someone's role is before they join.
type standing struct {
	lastRole int64
	needs    bool // the viewer role
}

// mayJoin returns errAccount for someone whom the operator set to none, and also
// if the audit log and OpenFGA disagree: then only the operator knows (D6).
func (p *Publisher) mayJoin(ctx context.Context, user string) (*standing, error) {
	id, last, err := lastRole(ctx, p.db, user)
	if err != nil {
		return nil, cantNow(err)
	}
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return nil, cantNow(err)
	}
	if paused, err := pauseOf(ctx, p.db, user); err != nil {
		return nil, cantNow(err)
	} else if paused != nil { // also if they have no role to get back
		return nil, errAccount
	}
	// Last, so that a join which was recorded meanwhile isn't taken for a disagreement.
	var waits bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM joins WHERE user_id = $1 AND state = 'recorded')
		OR EXISTS (SELECT 1 FROM creator_joins WHERE user_id = $1 AND state = 'recorded')`, user).Scan(&waits); err != nil {
		return nil, cantNow(err)
	} else if waits {
		return nil, errAlmost
	}
	if roles[user] != last || last == access.None {
		return nil, errAccount
	}
	return &standing{lastRole: id, needs: last == ""}, nil
}

var errIsIn = errors.New("they are a guest already")

// join makes someone a guest, and a viewer if they need it. place is what they
// hold already, 0 for none.
func (p *Publisher) join(ctx context.Context, l *link, u User, s *standing, place int64) error {
	var id int64
	err := p.changeSharing(ctx, u, l.App, func(tx *sql.Tx, now *sharing, rev int64) (string, error) {
		if err := l.still(ctx, tx); err != nil {
			return "", err
		}
		if last, _, err := lastRole(ctx, tx, u.ID); err != nil {
			return "", err
		} else if last != s.lastRole {
			return "", errNoJoins
		}
		if place == 0 {
			var there bool
			for _, g := range now.Guests {
				there = there || g.ID == u.ID
			}
			if there && !s.needs {
				return "", errIsIn // twice at once
			}
			if !there {
				if err := p.hasRoom(ctx, tx, l.App); err != nil {
					return "", err
				}
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO joins (app, number, key, name, taken, state) VALUES ($1, $2, $3, $4, $5, 'ordered') RETURNING id`,
				l.App, l.number, l.key, u.Name, time.Now().Unix()).Scan(&id); err != nil {
				return "", err
			}
		} else if err := tx.QueryRowContext(ctx, `SELECT id FROM joins WHERE id = $1 AND state = 'ordered' AND taken > $2`,
			place, time.Now().Add(-holdPlace).Unix()).Scan(&id); errors.Is(err, sql.ErrNoRows) {
			return "", errNoJoins // it took too long
		} else if err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, name, first_seen) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET name = excluded.name, removed = NULL`,
			u.ID, u.Name, time.Now().Unix()); err != nil {
			return "", err
		}
		detail, err := addGuest(ctx, tx, now, u.ID, rev, true)
		if err != nil {
			return "", err
		}
		state, role := joinDone, int64(0)
		if s.needs {
			if err := p.audit(ctx, tx, u, "", roleChanged, u.ID+" "+string(access.Viewer)+" by the link of "+l.App, ""); err != nil {
				return "", err
			}
			state = joinRecorded
			if role, _, err = lastRole(ctx, tx, u.ID); err != nil {
				return "", err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE joins SET user_id = $1, at = $2, state = $3, role_set = $4 WHERE id = $5`,
			u.ID, time.Now().Unix(), state, role, id); err != nil {
			return "", err
		}
		how := "with the account they had"
		if place != 0 {
			how = "with a new account"
		}
		return detail + " by the link", p.audit(ctx, tx, u, l.App, inviteJoined, how,
			fmt.Sprintf("%s joined %s through %s's link, %s. ID %s", u.Name, l.App, l.From, how, u.ID))
	})
	if err == errIsIn {
		if err := p.inForce(ctx, l.App); err != nil {
			return errors.Join(errAlmost, err)
		}
		return nil
	}
	if err != nil && !errors.Is(err, errNotCopied) {
		if i, e := getInvite(ctx, p.db, l.App); e == nil && i == nil { // the app is gone
			return errLink
		}
		return joinError(err)
	}
	notCopied := err != nil
	if s.needs {
		if err := p.finish(ctx, guestJoins, id); err != nil {
			p.log.Warn("someone who joined waits for the role", "user", u.ID, "app", l.App, "err", err)
			return errAlmost
		}
		// The operator may have been faster.
		if ok, err := p.access.May(ctx, u.ID, access.OpenApps); err != nil {
			return errAlmost
		} else if !ok {
			return errAccount
		}
	}
	if notCopied {
		return errAlmost
	}
	return nil
}

// joinError leaves only what people who join may be told.
func joinError(err error) error {
	for _, e := range []*userError{errLink, errAccount, errAlmost, errNoJoins, errNewOnly} {
		if err == error(e) {
			return err
		}
	}
	return cantNow(err)
}

// finish gives the role to someone who joined, unless theirs was changed since.
// That is looked up under the lock that all changes of roles take, so neither a
// none nor a promotion is undone.
func (p *Publisher) finish(ctx context.Context, k *joinKind, id int64) error {
	key, err := p.inviteKey()
	if err != nil {
		return err // as after a restore
	}
	var unlock func()
	for end := time.Now().Add(p.accessWait); ; {
		if unlock, err = p.tryLock(ctx, "roles"); err == nil {
			break
		}
		if !errors.Is(err, errLocked) || time.Now().After(end) || !pause(ctx, 50*time.Millisecond) {
			return err
		}
	}
	defer unlock()
	var user, of string
	var set int64
	err = p.db.QueryRowContext(ctx, `SELECT user_id, key, role_set FROM `+k.table+` WHERE id = $1 AND state = 'recorded'`, id).Scan(&user, &of, &set)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the leader was faster
	} else if err != nil {
		return err
	}
	if of != key.id() {
		return errors.New("it belongs to another key")
	}
	last, _, err := lastRole(ctx, p.db, user)
	if err != nil {
		return err
	}
	state := joinClosed
	if last == set {
		give := p.access.AddViewer
		if k.role == access.Creator {
			give = func(ctx context.Context, user string) error { return p.access.SetRole(ctx, user, access.Creator) }
		}
		if paused, err := pauseOf(ctx, p.db, user); err != nil {
			return err
		} else if paused != nil { // since they joined
			give = func(ctx context.Context, user string) error {
				_, err := p.db.ExecContext(ctx, `UPDATE pauses SET role = $1 WHERE user_id = $2 AND role <> $3`, k.role, user, access.Creator)
				return err
			}
		}
		if err := give(ctx, user); err != nil {
			return err
		}
		state = joinDone
	}
	_, err = p.db.ExecContext(ctx, `UPDATE `+k.table+` SET state = $1 WHERE id = $2`, state, id)
	return err
}

// KeepJoins finishes what was left unfinished, until ctx ends.
func (p *Publisher) KeepJoins(ctx context.Context) {
	for {
		if err := p.keepJoins(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("finishing joins", "err", err)
		}
		if !pause(ctx, p.accessEvery) {
			return
		}
	}
}

type openJoin struct {
	kind                   *joinKind
	id                     int64
	app, where             string // app is empty for a link for creators
	key, user, name, state string
	taken                  int64
	form                   string // its hash
	vouched                bool
}

func (p *Publisher) openJoins(ctx context.Context, k *joinKind) (all []openJoin, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, `+k.app+`, `+k.where+`, key, user_id, name, state, taken, form, vouched FROM `+k.table+` WHERE state IN ('ordered', 'recorded') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		j := openJoin{kind: k}
		if err := rows.Scan(&j.id, &j.app, &j.where, &j.key, &j.user, &j.name, &j.state, &j.taken, &j.form, &j.vouched); err != nil {
			return nil, err
		}
		all = append(all, j)
	}
	return all, rows.Err()
}

func (p *Publisher) keepJoins(ctx context.Context) error {
	key, err := p.inviteKey()
	if err == error(errNoLinks) {
		return nil
	} else if err != nil {
		return err
	}
	var all []openJoin
	var failed error
	for _, k := range joinKinds {
		some, err := p.openJoins(ctx, k)
		all, failed = append(all, some...), errors.Join(failed, err)
	}
	for _, j := range all {
		switch {
		case j.state == joinRecorded && j.key == key.id():
			failed = errors.Join(failed, p.finish(ctx, j.kind, j.id))
		case j.state == joinRecorded:
			// From before a restored backup. Whether the operator has taken the
			// role away since isn't known here.
			failed = errors.Join(failed, p.lose(ctx, j, fmt.Sprintf("%s joined %s, but the key for links was replaced before they got a role. Give them one, or none: /publisher admin role %s %s", j.name, j.where, j.user, j.kind.role)))
		case time.Now().Add(-holdPlace).Unix() < j.taken:
		case j.vouched:
			failed = errors.Join(failed, p.loseVouched(ctx, key, j))
		default:
			failed = errors.Join(failed, p.lose(ctx, j, fmt.Sprintf("Making the account %s for %s didn't end well. Look in the login whether it is there. It has no role", j.name, j.where)))
		}
	}
	return failed
}

// lose gives a join up, and tells the operator once.
func (p *Publisher) lose(ctx context.Context, j openJoin, message string) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE `+j.kind.table+` SET state = 'lost' WHERE id = $1 AND state = $2`, j.id, j.state)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil
		}
		return p.audit(ctx, tx, operator, j.app, inviteLost, strings.TrimSpace(j.name+" "+j.user), message)
	})
}

// madeByLink says whether an account is one that the registrar made. If its answer
// was lost, only the name is known.
func (p *Publisher) madeByLink(ctx context.Context, user string) (made bool, err error) {
	err = p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM joins WHERE form <> '' AND NOT vouched AND
			(user_id = $1 OR user_id = '' AND name = (SELECT name FROM users WHERE id = $1)))
		OR EXISTS (SELECT 1 FROM creator_joins WHERE form <> '' AND NOT vouched AND
			(user_id = $1 OR user_id = '' AND name = (SELECT name FROM users WHERE id = $1)))`, user).Scan(&made)
	return made, err
}

// joinedAt are an app's guests who came through a link.
func (p *Publisher) joinedAt(ctx context.Context, app string) (map[string]time.Time, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT guests.user_id, max(at) FROM guests JOIN joins ON joins.app = guests.app AND joins.user_id = guests.user_id
		WHERE guests.app = $1 AND at >= added GROUP BY guests.user_id`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]time.Time{}
	for rows.Next() {
		var user string
		var at int64
		if err := rows.Scan(&user, &at); err != nil {
			return nil, err
		}
		all[user] = time.Unix(at, 0)
	}
	return all, rows.Err()
}

// JoinAs lets someone in who has an account. Repeating it does no harm.
func (p *Publisher) JoinAs(ctx context.Context, u User, app, secret string) error {
	return p.joinIn(ctx, u, app, secret, 0)
}

// joinIn lets someone in who is signed in. place is what they hold, 0 for none.
func (p *Publisher) joinIn(ctx context.Context, u User, app, secret string, place int64) error {
	if app == creatorPart {
		return p.creatorAs(ctx, u, secret, place)
	}
	_, l, err := p.findLink(ctx, app, secret)
	if err != nil {
		return err
	}
	in, err := p.isIn(ctx, u, l)
	if err != nil {
		return err
	}
	if in {
		if place != 0 {
			p.giveBack(ctx, guestJoins, place)
		}
		if err := p.inForce(ctx, app); err != nil {
			return errors.Join(errAlmost, err)
		}
		return nil
	}
	s, err := p.mayJoin(ctx, u.ID)
	if err != nil {
		return err
	}
	return p.join(ctx, l, u, s, place)
}

// isIn says whether the app is theirs, or they are a guest with a role.
func (p *Publisher) isIn(ctx context.Context, u User, l *link) (bool, error) {
	if u.ID == l.Owner {
		return true, nil
	}
	var guest bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guests WHERE app = $1 AND user_id = $2)`, l.App, u.ID).Scan(&guest); err != nil || !guest {
		if err != nil {
			err = cantNow(err)
		}
		return false, err
	}
	ok, err := p.access.May(ctx, u.ID, access.OpenApps)
	if err != nil {
		return false, errNoJoins
	}
	return ok, nil
}

// formRE is what rand.Text gives.
var formRE = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// badName is a name that can't be had. The person chooses another.
type badName struct{ text string }

func (e *badName) Error() string { return e.text }

var errInUse = &badName{"this username is in use. Choose another"}

// oneTime is a password that only the key and this form give. It is never stored.
func (k inviteKey) oneTime(app, form, name string) string {
	return base64.RawURLEncoding.EncodeToString(k.mac("password", app, form, name))[:24]
}

// JoinNew makes an account for someone and lets them in. The same form again
// gives the same password, for a while. soon says that the app doesn't open yet.
func (p *Publisher) JoinNew(ctx context.Context, app, secret, form, name string) (password string, soon bool, err error) {
	if !formRE.MatchString(form) {
		return "", false, &userError{text: "the form is wrong. Open the link again"}
	}
	if err := registrar.CheckName(name); err != nil {
		return "", false, &badName{err.Error()}
	}
	if app == creatorPart {
		return p.creatorNew(ctx, secret, form, name)
	}
	sum := sha256.Sum256([]byte(form))
	hash := hex.EncodeToString(sum[:])
	if password, soon, found, err := p.again(ctx, guestJoins, app, hash, form, name); found || err != nil {
		return password, soon, err
	}
	key, l, err := p.findLink(ctx, app, secret)
	if err != nil {
		return "", false, err
	}
	if p.registrar == nil {
		return "", false, errNewOnly
	}
	ctx = context.WithoutCancel(ctx) // a place is taken, and an account made
	place, err := p.holdGuest(ctx, l, name, hash, false)
	if err != nil {
		return "", false, err
	}
	password = key.oneTime(app, form, name)
	id, err := p.makeAccount(ctx, guestJoins, place, name, password)
	if err != nil {
		return "", false, err
	}
	err = p.join(ctx, l, User{id, name}, &standing{needs: true}, place)
	if err != nil && err != error(errAlmost) {
		p.unused(ctx, openJoin{kind: guestJoins, id: place, app: app, where: app, user: id, name: name, state: joinOrdered}, err)
		return "", false, err
	}
	return password, err != nil, nil
}

// holdGuest takes a place for someone new, while they get an account.
func (p *Publisher) holdGuest(ctx context.Context, l *link, name, hash string, vouched bool) (place int64, err error) {
	author := User{ID: l.Owner, Name: l.From}
	err = p.notHeld(ctx, author, l.App, inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := l.still(ctx, tx); err != nil {
			return err
		}
		if err := p.hasRoom(ctx, tx, l.App); err != nil {
			return err
		}
		if err := maxJoined.allow(ctx, tx, author); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO joins (app, number, key, name, form, taken, state, vouched) VALUES ($1, $2, $3, $4, $5, $6, 'ordered', $7)
			ON CONFLICT DO NOTHING RETURNING id`, l.App, l.number, l.key, name, hash, time.Now().Unix(), vouched).Scan(&place)
		if errors.Is(err, sql.ErrNoRows) {
			return errAlmost // the same form, at the same time
		} else if err != nil {
			return err
		}
		return p.audit(ctx, tx, author, l.App, inviteTried, name, "")
	}))
	return place, err
}

// notHeld is what someone new is told who got no place.
func (p *Publisher) notHeld(ctx context.Context, author User, app string, err error) error {
	var told *userError
	if errors.As(err, &told) && told.limit != "" {
		p.noted(ctx, author, app, err)
		return errNewOnly
	} else if err != nil {
		return joinError(err)
	}
	return nil
}

// makeAccount has the registrar make one for who holds a place. If none was made,
// it gives the place back.
func (p *Publisher) makeAccount(ctx context.Context, k *joinKind, place int64, name, password string) (id string, err error) {
	id, err = p.registrar.Create(ctx, name, password)
	if errors.Is(err, registrar.ErrInUse) || errors.Is(err, registrar.ErrNotMade) {
		p.giveBack(ctx, k, place)
		if errors.Is(err, registrar.ErrInUse) {
			return "", errInUse
		}
		return "", errors.Join(errNewOnly, err)
	} else if err != nil {
		return "", errors.Join(errNewOnly, err) // the leader reports it
	}
	// Whatever comes of it, this account is in the registrar's reach: madeByLink.
	if _, err := p.db.ExecContext(ctx, `UPDATE `+k.table+` SET user_id = $1 WHERE id = $2`, id, place); err != nil {
		p.log.Error("the ID of a new account isn't recorded", "user", id, "name", name, "err", err)
	}
	return id, nil
}

// giveBack frees a place for which no account was made.
func (p *Publisher) giveBack(ctx context.Context, k *joinKind, place int64) {
	if _, err := p.db.ExecContext(ctx, `DELETE FROM `+k.table+` WHERE id = $1 AND state = 'ordered'`, place); err != nil {
		p.log.Error("a place wasn't given back, and runs out", "place", place, "of", k.table, "err", err)
	}
}

// unused gives a join up whose account was made.
func (p *Publisher) unused(ctx context.Context, j openJoin, err error) {
	p.log.Error("an account was made, but its owner didn't join", "user", j.user, "name", j.name, "where", j.where, "err", err)
	if e := p.lose(ctx, j, fmt.Sprintf("The account %s was made for %s, but the link ended meanwhile or something failed. It has no role. ID %s", j.name, j.where, j.user)); e != nil {
		p.log.Error("giving up a join", "err", e)
	}
}

// again is for a form that was sent before. where is as in the kind's table.
func (p *Publisher) again(ctx context.Context, k *joinKind, where, hash, form, name string) (password string, soon, found bool, err error) {
	var id, taken int64
	var in, as, state, of string
	err = p.db.QueryRowContext(ctx, `SELECT id, `+k.where+`, name, state, key, taken FROM `+k.table+` WHERE form = $1 AND NOT vouched`, hash).Scan(&id, &in, &as, &state, &of, &taken)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	} else if err != nil {
		return "", false, false, cantNow(err)
	}
	key, err := p.inviteKey()
	switch {
	case err != nil:
		p.logKey(err)
		return "", false, true, errNoJoins
	case in != where || as != name:
		return "", false, true, &userError{text: "this form was used already. Open the link again"}
	case state == joinOrdered && time.Now().Add(-holdPlace).Unix() < taken:
		return "", false, true, errAlmost
	case state == joinOrdered || state == joinLost:
		return "", false, true, &userError{text: "that didn't work. Open the link again, and choose another username"}
	case of != key.id() || time.Now().Add(-showPassword).Unix() >= taken:
		return "", false, true, errOver
	}
	if state == joinRecorded {
		if err := p.finish(ctx, k, id); err != nil {
			p.log.Warn("someone who joined waits for the role", "where", where, "err", err)
			soon = true
		}
	}
	return key.oneTime(where, form, name), soon, true, nil
}

// joinFrame has no name but the page's own.
func joinFrame(title string) console.Frame { return console.Frame{Title: title} }

// joinRoutes are the pages that work without a login.
func (p *Publisher) joinRoutes(mux *http.ServeMux) {
	handle := func(pattern string, f func(rw http.ResponseWriter, r *http.Request, app, secret string) error) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			if err := f(rw, r, r.PathValue("app"), r.PathValue("secret")); err != nil {
				p.failJoin(rw, pattern, err)
			}
		})
	}
	// Whatever the method, so that no request with a link gets to the console.
	mux.HandleFunc(joinPath, func(rw http.ResponseWriter, r *http.Request) { p.failJoin(rw, joinPath, errLink) })
	handle("GET /join/{app}/{secret}", func(rw http.ResponseWriter, r *http.Request, app, secret string) error {
		begun, err := p.begun(r, app, secret)
		if err != nil {
			return err
		}
		from, err := p.inviter(r.Context(), app, secret, begun == nil)
		if err != nil {
			return err
		}
		// So that the link isn't in the address that goes through the login, and
		// from there into its log. Whoever sends this cookie has the link.
		setLink(rw, app, secret)
		page := &console.Join{Frame: joinFrame(invitesTo(from, app)), App: joinApp(app), From: from}
		if p.registrar != nil {
			page.New = r.URL.Path + "/new"
		}
		if begun != nil {
			page.GoOn, page.Name = goOnPath, begun.name
		}
		p.showJoin(rw, http.StatusOK, page)
		return nil
	})
	if p.vouches() {
		p.newRoutes(mux, handle)
		return
	}
	handle("GET /join/{app}/{secret}/new", func(rw http.ResponseWriter, r *http.Request, app, secret string) error {
		if _, err := p.inviter(r.Context(), app, secret, true); err != nil {
			return err
		}
		if p.registrar == nil {
			return errNewOnly
		}
		p.showJoin(rw, http.StatusOK, &console.JoinNew{Frame: joinFrame("Choose a username"), App: joinApp(app), To: r.URL.Path, Form: rand.Text()})
		return nil
	})
	handle("POST /join/{app}/{secret}/new", func(rw http.ResponseWriter, r *http.Request, app, secret string) error {
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<10)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		form, name := r.PostForm.Get("form"), strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
		password, soon, err := p.JoinNew(r.Context(), app, secret, form, name)
		var bad *badName
		if errors.As(err, &bad) {
			// Also for a name that is wrong, the link has to work: see findLink.
			if _, err := p.inviter(r.Context(), app, secret, false); err != nil {
				return err
			}
			p.showJoin(rw, http.StatusBadRequest, &console.JoinNew{Frame: joinFrame("Choose a username"), App: joinApp(app), To: r.URL.Path, Form: rand.Text(),
				Name: clean(cut(name, 30)), Wrong: capital(bad.text) + "."})
			return nil
		} else if err != nil {
			return err
		}
		p.showJoin(rw, http.StatusOK, &console.JoinedNew{Frame: joinFrame("Your account"), App: joinApp(app), Open: p.joinLeads(app), Name: name, Password: password, Soon: soon})
		return nil
	})
}

func cut(s string, n int) string { return s[:min(len(s), n)] }

// joiningRoutes are for people who have an account, whatever their role is.
func (p *Publisher) joiningRoutes(mux *http.ServeMux) {
	handle := func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User, app, secret string) error) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			u, ok := userFrom(r.Header)
			if !ok {
				http.Error(rw, "sign in first", http.StatusUnauthorized)
				return
			}
			err := error(&userError{text: "open the link again"})
			if c, e := r.Cookie(joinCookie); e == nil {
				if app, secret, ok := strings.Cut(c.Value, "/"); ok {
					err = f(rw, r, u, app, secret)
				}
			}
			if err != nil {
				p.failJoin(rw, pattern, err)
			}
		})
	}
	handle("GET "+joiningPath, func(rw http.ResponseWriter, r *http.Request, u User, app, secret string) error {
		own, err := p.ownPlace(r, u, app, secret)
		if err != nil {
			return err
		}
		from, err := p.invited(r.Context(), u, app, secret, own == 0)
		if err != nil {
			return err
		}
		f := joinFrame(invitesTo(from, app))
		f.User = u.Name
		p.showJoin(rw, http.StatusOK, &console.Joining{Frame: f, App: joinApp(app), For: app, From: from})
		return nil
	})
	handle("POST "+joiningPath, func(rw http.ResponseWriter, r *http.Request, u User, app, secret string) error {
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<10)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		if r.PostForm.Get("app") != app { // another link was opened since
			return refuse("open the link again")
		}
		place, err := p.ownPlace(r, u, app, secret)
		if err != nil {
			return err
		}
		if err := p.joinIn(context.WithoutCancel(r.Context()), u, app, secret, place); err != nil {
			return err
		}
		// They may never open the console. Without it they are only shown by username.
		if err := p.Called(r.Context(), u, fullNameFrom(r.Header)); err != nil {
			p.log.Error("a name wasn't noted", "user", u.ID, "err", err)
		}
		to, err := p.afterJoining(r.Context(), u, app)
		if err != nil {
			return err
		}
		p.joined(rw, app, to)
		return nil
	})
	if p.vouches() {
		mux.HandleFunc("GET "+newPath, func(rw http.ResponseWriter, r *http.Request) {
			u, ok := userFrom(r.Header)
			if !ok {
				http.Error(rw, "sign in first", http.StatusUnauthorized)
				return
			}
			if err := p.backFromLogin(rw, r, u); err != nil {
				p.failJoin(rw, "GET "+newPath, err)
			}
		})
	}
	if p.asksForPasskeys() {
		handle("GET "+firstPasskeyPath, p.firstPasskeyPage)
		handle("POST "+firstPasskeyPath, p.noPasskey)
		handle("GET "+firstPasskeyPath+"/add", func(rw http.ResponseWriter, r *http.Request, u User, app, _ string) error {
			p.leaveFor(rw, r, u, firstPasskey, accountActions["passkey"])
			return nil
		})
	}
}

// failJoin logs the pattern and never the address, which has the link.
func (p *Publisher) failJoin(rw http.ResponseWriter, pattern string, err error) {
	var told *userError
	if !errors.As(err, &told) {
		told = errNoJoins
	}
	if err != error(told) {
		p.log.Error("joining failed", "page", pattern, "err", err)
	}
	title := "That didn’t work"
	if told == errAlmost {
		title = "Almost there"
	}
	p.showJoin(rw, cmp.Or(told.status, http.StatusBadRequest), &console.JoinFailed{Frame: joinFrame(title), Reason: capital(told.text) + "."})
}

// showJoin keeps the link out of the Referer. It isn't no-referrer, with which
// browsers wouldn't say either which origin a form comes from.
func (p *Publisher) showJoin(rw http.ResponseWriter, status int, page console.Page) {
	p.showAs(rw, status, page, "strict-origin")
}
