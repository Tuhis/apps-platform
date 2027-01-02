package publisher

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// Links with which an operator lets people become creators, for so many of them:
// docs/16-creator-links.md. They work like an app's link (invites.go, join.go),
// and use its key and its pages. Where those have an app's name, these have
// creatorPart, which no app can be called.

const (
	creatorPart = "-"

	creatorLinkMade  = "creatorlink.made"
	creatorLinkEnded = "creatorlink.ended"
	creatorJoined    = "creatorlink.joined"

	maxPlaces       = 10
	creatorLinkDays = 7
)

var maxCreatorLinks = atMost{20, 24 * time.Hour, creatorLinkMade, "new links for creators"}

// creatorLink is one that is open. It may have no place left.
type creatorLink struct {
	id           int64
	number, key  string
	maker        User // the operator
	places, used int
	byInvite     bool // of a creator, for one person: creator_invites.go
	joined       bool // by someone, and not only held for them
	made, until  time.Time
}

// getCreatorLinks are the open ones, or the one with this ID. A place that is
// held for an account in the making counts as used, but not for longer than that
// may take.
func getCreatorLinks(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, id int64) (all []creatorLink, err error) {
	now := time.Now()
	rows, err := q.QueryContext(ctx, `SELECT l.id, l.number, l.key, maker, users.name, places, made, until, by_invite,
			EXISTS (SELECT 1 FROM creator_joins WHERE link = l.id AND state IN ('recorded', 'done', 'closed')),
			(SELECT count(*) FROM creator_joins WHERE link = l.id AND (state IN ('recorded', 'done', 'closed') OR state = 'ordered' AND taken > $3))
		FROM creator_links l JOIN users ON users.id = maker WHERE ended IS NULL AND until > $1 AND $2::bigint IN (0, l.id) ORDER BY l.id`,
		now.Unix(), id, now.Add(-holdPlace).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var l creatorLink
		var made, until int64
		if err := rows.Scan(&l.id, &l.number, &l.key, &l.maker.ID, &l.maker.Name, &l.places, &made, &until, &l.byInvite, &l.joined, &l.used); err != nil {
			return nil, err
		}
		l.made, l.until = time.Unix(made, 0), time.Unix(until, 0)
		all = append(all, l)
	}
	return all, rows.Err()
}

func (k inviteKey) creatorSecret(l *creatorLink) string {
	id := strconv.FormatInt(l.id, 10)
	return id + "." + base64.RawURLEncoding.EncodeToString(k.mac("creator link", id, l.number))
}

// creatorLinkID is what a link says that it is. That proves nothing yet.
func creatorLinkID(secret string) int64 {
	s, _, _ := strings.Cut(secret, ".")
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

// findCreatorLink returns errLink unless the link is open and whoever made it is
// still an operator, or a creator if it is from an invite. It may have no place left.
func (p *Publisher) findCreatorLink(ctx context.Context, secret string) (inviteKey, *creatorLink, error) {
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return nil, nil, errNoJoins
	}
	id := creatorLinkID(secret)
	if id == 0 {
		return nil, nil, errLink
	}
	all, err := getCreatorLinks(ctx, p.db, id)
	if err != nil {
		return nil, nil, cantNow(err)
	}
	if len(all) == 0 || all[0].key != key.id() || !sameSecret(secret, key.creatorSecret(&all[0])) {
		return nil, nil, errLink
	}
	needs := access.Operate
	if all[0].byInvite {
		needs = access.Publish
	}
	if ok, err := p.access.May(ctx, all[0].maker.ID, needs); err != nil {
		return nil, nil, errNoJoins // the access package logs why
	} else if !ok {
		return nil, nil, errLink
	}
	return key, &all[0], nil
}

// still returns errLink if the link has ended since it was found, which it also
// has if its maker isn't what they were any more: see the trigger creator_links_end.
func (l *creatorLink) still(ctx context.Context, tx *sql.Tx, needsPlace bool) error {
	all, err := getCreatorLinks(ctx, tx, l.id)
	if err != nil {
		return err
	}
	if len(all) == 0 || needsPlace && !all[0].room() {
		return errLink
	}
	if l.byInvite { // or an account would be made for nothing
		if left, _, err := invitesOf(ctx, tx, l.maker.ID, ""); err != nil {
			return err
		} else if left == 0 {
			return errLink
		}
	}
	return nil
}

func (l *creatorLink) room() bool { return l.used < l.places }

// name is for the audit log and the operator.
func (l *creatorLink) name() string { return creatorLinkName(l.id) }

func creatorLinkName(id int64) string { return fmt.Sprintf("creator link %d", id) }

// mayBecomeCreator is mayJoin, and refuses also who was a creator once. It
// returns nil for someone who is one.
func (p *Publisher) mayBecomeCreator(ctx context.Context, user string) (*standing, error) {
	is := func() (bool, error) {
		ok, err := p.access.May(ctx, user, access.Publish)
		if err != nil {
			err = errNoJoins // the access package logs why
		}
		return ok, err
	}
	if ok, err := is(); err != nil || ok {
		return nil, err
	}
	s, err := p.mayJoin(ctx, user)
	if err == nil {
		// Up to what s saw: the same form may just now have made them one.
		var was bool
		if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM audit WHERE event = $1 AND split_part(detail, ' ', 1) = $2 AND split_part(detail, ' ', 2) = 'creator' AND id <= $3)`,
			roleChanged, user, s.lastRole).Scan(&was); err != nil {
			return nil, cantNow(err)
		}
		if was {
			s, err = nil, errAccount
		}
	}
	if err == error(errAccount) {
		// They may have become one just now, by the same form.
		if ok, err := is(); err != nil || ok {
			return nil, err
		}
	}
	return s, err
}

// becomeCreator records that someone has joined, and gives them the role. place is
// what they hold already, 0 for none.
func (p *Publisher) becomeCreator(ctx context.Context, l *creatorLink, u User, s *standing, place int64) error {
	byRegistrar, err := p.madeByLink(ctx, u.ID)
	if err != nil {
		return cantNow(err)
	}
	how := "with the account they had"
	if place != 0 {
		how = "with a new account"
		// Recording that may have failed: makeAccount.
		var vouched bool
		if err := p.db.QueryRowContext(ctx, `SELECT coalesce((SELECT vouched FROM creator_joins WHERE id = $1), false)`, place).Scan(&vouched); err != nil {
			return cantNow(err)
		}
		byRegistrar = byRegistrar || !vouched
	}
	message := fmt.Sprintf("%s became a creator through %s's link, %s. ID %s", u.Name, l.maker.Name, how, u.ID)
	group := ""
	if byRegistrar {
		group = ". Take the account out of the group for such accounts in the login's administration: until then, the registrar's credential can take it over"
	}
	id := place
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		// First, as the other one may have taken the last place.
		if last, _, err := lastRole(ctx, tx, u.ID); err != nil {
			return err
		} else if last != s.lastRole && place == 0 {
			return errAlmost // most likely by the same form, sent twice at once
		} else if last != s.lastRole {
			return errNoJoins
		}
		if err := l.still(ctx, tx, place == 0); err != nil {
			return err
		}
		if l.byInvite {
			left, err := useInvite(ctx, tx, l)
			if err != nil {
				return err
			}
			message = fmt.Sprintf("%s became a creator through an invite of %s, who can invite %d more, %s. ID %s", u.Name, l.maker.Name, left, how, u.ID)
		}
		now := time.Now()
		if place == 0 {
			if err := tx.QueryRowContext(ctx, `INSERT INTO creator_joins (link, key, name, taken, state) VALUES ($1, $2, $3, $4, 'ordered') RETURNING id`,
				l.id, l.key, u.Name, now.Unix()).Scan(&id); err != nil {
				return err
			}
		} else if err := tx.QueryRowContext(ctx, `SELECT id FROM creator_joins WHERE id = $1 AND state = 'ordered' AND taken > $2`,
			place, now.Add(-holdPlace).Unix()).Scan(&id); errors.Is(err, sql.ErrNoRows) {
			return errNoJoins // it took too long
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, name, first_seen) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET name = excluded.name, removed = NULL`,
			u.ID, u.Name, now.Unix()); err != nil {
			return err
		}
		if err := p.audit(ctx, tx, u, "", roleChanged, u.ID+" "+string(access.Creator)+" by "+l.name(), ""); err != nil {
			return err
		}
		role, _, err := lastRole(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE creator_joins SET user_id = $1, at = $2, state = 'recorded', role_set = $3 WHERE id = $4`,
			u.ID, now.Unix(), role, id); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, "", creatorJoined, l.name()+", "+how, message+group)
	}); err != nil {
		return joinError(err)
	}
	if err := p.finish(ctx, creatorJoins, id); err != nil {
		p.log.Warn("someone who joined waits for the role", "user", u.ID, "link", l.id, "err", err)
		return errAlmost
	}
	// The operator may have been faster.
	if ok, err := p.access.May(ctx, u.ID, access.Publish); err != nil {
		return errAlmost
	} else if !ok {
		return errAccount
	}
	return nil
}

// creatorAs lets someone become a creator who has an account. Repeating it does
// no harm.
func (p *Publisher) creatorAs(ctx context.Context, u User, secret string, place int64) error {
	_, l, err := p.findCreatorLink(ctx, secret)
	if err != nil {
		return err
	}
	s, err := p.mayBecomeCreator(ctx, u.ID)
	if err != nil {
		return err
	} else if s == nil {
		if place != 0 {
			p.giveBack(ctx, creatorJoins, place)
		}
		return nil
	}
	return p.becomeCreator(ctx, l, u, s, place)
}

// creatorNew makes an account for someone and makes them a creator. JoinNew has
// checked the form and the name.
func (p *Publisher) creatorNew(ctx context.Context, secret, form, name string) (password string, soon bool, err error) {
	where := creatorLinkName(creatorLinkID(secret))
	sum := sha256.Sum256([]byte(form))
	hash := hex.EncodeToString(sum[:])
	if password, soon, found, err := p.again(ctx, creatorJoins, where, hash, form, name); found || err != nil {
		return password, soon, err
	}
	key, l, err := p.findCreatorLink(ctx, secret)
	if err != nil {
		return "", false, err
	}
	if p.registrar == nil {
		return "", false, errNewOnly
	}
	ctx = context.WithoutCancel(ctx) // a place is taken, and an account made
	place, err := p.holdCreator(ctx, l, name, hash, false)
	if err != nil {
		return "", false, err
	}
	password = key.oneTime(where, form, name)
	id, err := p.makeAccount(ctx, creatorJoins, place, name, password)
	if err != nil {
		return "", false, err
	}
	// Whoever has this ID was no creator before, but the operator may have been fast.
	err = p.becomeCreator(ctx, l, User{id, name}, &standing{}, place)
	if err != nil && err != error(errAlmost) {
		p.unused(ctx, openJoin{kind: creatorJoins, id: place, where: where, user: id, name: name, state: joinOrdered}, err)
		return "", false, err
	}
	return password, err != nil, nil
}

// holdCreator is holdGuest for a link for creators.
func (p *Publisher) holdCreator(ctx context.Context, l *creatorLink, name, hash string, vouched bool) (place int64, err error) {
	err = p.notHeld(ctx, l.maker, "", inTx(ctx, p.db, func(tx *sql.Tx) error {
		var sent bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM creator_joins WHERE form = $1)`, hash).Scan(&sent); err != nil {
			return err
		} else if sent {
			return errAlmost // the same form, at the same time. It may have taken the last place
		}
		if err := l.still(ctx, tx, true); err != nil {
			return err
		}
		if err := maxJoined.allow(ctx, tx, l.maker); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO creator_joins (link, key, name, form, taken, state, vouched) VALUES ($1, $2, $3, $4, $5, 'ordered', $6)
			RETURNING id`, l.id, l.key, name, hash, time.Now().Unix(), vouched).Scan(&place); err != nil {
			return err
		}
		return p.audit(ctx, tx, l.maker, "", inviteTried, name, "")
	}))
	return place, err
}

// makeCreatorLink makes one for so many accounts.
func (p *Publisher) makeCreatorLink(ctx context.Context, u User, places int) error {
	if places < 1 || places > maxPlaces {
		return refuse("a link is for 1 to %d accounts", maxPlaces)
	}
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return errNoLinks
	}
	return p.noted(ctx, u, "", inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := maxCreatorLinks.allow(ctx, tx, u); err != nil {
			return err
		}
		id, err := addCreatorLink(ctx, tx, key, u, places, false)
		if err != nil {
			return err
		}
		return p.audit(ctx, tx, u, "", creatorLinkMade, fmt.Sprintf("%s for %d", creatorLinkName(id), places),
			news(u, "made a link for %s. It is creator link %d", counted(places, "creator", "creators"), id))
	}))
}

func addCreatorLink(ctx context.Context, tx *sql.Tx, key inviteKey, maker User, places int, byInvite bool) (id int64, err error) {
	now := time.Now()
	err = tx.QueryRowContext(ctx, `INSERT INTO creator_links (number, key, maker, places, made, until, by_invite) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		rand.Text(), key.id(), maker.ID, places, now.Unix(), now.AddDate(0, 0, creatorLinkDays).Unix(), byInvite).Scan(&id)
	return id, err
}

// endCreatorLink is for every operator, whoever made the link. It also works while
// links are switched off.
func (p *Publisher) endCreatorLink(ctx context.Context, by User, link string) error {
	id := creatorLinkID(link)
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE creator_links SET ended = $1 WHERE id = $2 AND ended IS NULL AND until > $1`, time.Now().Unix(), id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return errNoSuchLink
		}
		return p.audit(ctx, tx, by, "", creatorLinkEnded, creatorLinkName(id), news(by, "ended creator link %d", id))
	})
}

var errNoSuchLink = refuse("there is no such link, or it has ended already")

// joinedByOpenLink says whether someone became a creator through an operator's link
// that is still open. It ends with their role.
func (p *Publisher) joinedByOpenLink(ctx context.Context, user string) (open bool, err error) {
	err = p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM creator_joins JOIN creator_links l ON l.id = link
		WHERE user_id = $1 AND NOT by_invite AND ended IS NULL AND until > $2)`, user, time.Now().Unix()).Scan(&open)
	return open, err
}

// adminCreatorLinks never shows a link itself.
func (p *Publisher) adminCreatorLinks(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	key, err := p.inviteKey()
	if err != nil {
		fmt.Fprintln(rw, "There is no key for links, so nobody can join:", strings.ReplaceAll(err.Error(), "\n", ": "))
	}
	links, err := getCreatorLinks(ctx, p.db, 0)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "LINK\tMADE BY\tID\tMADE\tUNTIL\tUSED")
	for _, l := range links {
		note := ""
		if l.byInvite {
			note = " (from an invite)"
		}
		if key != nil && l.key != key.id() {
			note += " (of another key, so it lets nobody in)"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d of %d%s\n", l.id, l.maker.Name, l.maker.ID, l.made.UTC().Format(time.DateOnly), l.until.UTC().Format(timeFormat), l.used, l.places, note)
	}
	w.Flush()
	return p.listOpenJoins(ctx, rw, creatorJoins, key)
}

// The operator's pages.

const creatorLinksPage = "/operator/creator-links"

func (p *Publisher) operatorCreatorLinks(rw http.ResponseWriter, r *http.Request, u User) error {
	key, err := p.inviteKey()
	off := err != nil
	if off {
		p.logKey(err)
	}
	links, err := getCreatorLinks(r.Context(), p.db, 0)
	if err != nil {
		return err
	}
	page := &console.OperatorCreatorLinks{Max: maxPlaces, Off: off}
	page.Say.Text = []console.Phrase{phrase("Invite creators.")}
	page.Say.Help = []string{"Whoever has a link can make an account with it and publish apps, until its places are used up or 7 days are over."}
	if off {
		page.Say = console.Say{Level: "warn", Text: []console.Phrase{phrase("Invite links are switched off.")}, Help: []string{"There is no key for them that works, so nobody can join, and links that were open let nobody in."}}
	}
	var out int
	if err := p.db.QueryRowContext(r.Context(), `SELECT coalesce(sum(invites), 0) FROM users`).Scan(&out); err != nil {
		return err
	} else if out > 0 {
		page.Say.Help = append(page.Say.Help, "Creators can invite "+counted(out, "more person", "more people")+" by themselves. You set how many on each one’s page.")
	}
	for _, l := range links {
		one := console.OperatorCreatorLink{ID: l.id, By: console.OperatorWho{ID: l.maker.ID, Name: l.maker.Name}, Until: l.until,
			Used: fmt.Sprintf("%d of %d used", l.used, l.places)}
		if l.byInvite {
			one.Used += ", from a creator’s invite"
		}
		switch {
		case off:
		case l.key != key.id():
			one.Used += ". It is of another key, so it lets nobody in"
		case l.maker.ID == u.ID && l.room():
			one.URL = p.cfg.PublicURL + joinPath + creatorPart + "/" + key.creatorSecret(&l)
		}
		page.Links = append(page.Links, one)
	}
	if page.Joins, err = p.joinsPage(r.Context(), creatorJoins, key); err != nil {
		return err
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: invite creators", "people"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

func (p *Publisher) askEndCreatorLink(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	id := creatorLinkID(r.PathValue("link"))
	links, err := getCreatorLinks(ctx, p.db, id)
	if err != nil {
		return nil, err
	} else if id == 0 || len(links) == 0 {
		return nil, errNoSuchLink
	}
	page := &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "people"}, Back: creatorLinksPage}
	page.Heading = []console.Phrase{phrase("End this link for creators?")}
	page.Lines = [][]console.Phrase{{{Name: links[0].maker.Name, Text: fmt.Sprintf(" made it for %s, and %d of %d used.", counted(links[0].places, "account", "accounts"), links[0].used, links[0].places)}}}
	page.Button = []console.Phrase{phrase("End the link")}
	page.Facts = []console.OperatorFact{fact(phrase("Whoever joined through it stays a creator.")), notified}
	return page, nil
}

// What the pages of a link need, whichever kind it is. app is creatorPart for one
// for creators.

// inviter is who made the link, if it works, and also has a place left if room is
// set.
func (p *Publisher) inviter(ctx context.Context, app, secret string, room bool) (from string, err error) {
	if app == creatorPart {
		_, l, err := p.findCreatorLink(ctx, secret)
		if err != nil {
			return "", err
		} else if room && !l.room() {
			return "", errLink
		}
		return l.maker.Name, nil
	}
	_, l, err := p.findLink(ctx, app, secret)
	if err != nil {
		return "", err
	}
	if room {
		if err := p.hasRoom(ctx, p.db, app); err != nil {
			return "", joinError(err)
		}
	}
	return l.From, nil
}

// invited is inviter for someone who has an account, and refuses them if they
// can't join. room says that they need a place.
func (p *Publisher) invited(ctx context.Context, u User, app, secret string, room bool) (from string, err error) {
	var in bool
	if app == creatorPart {
		if from, err = p.inviter(ctx, app, secret, false); err != nil {
			return "", err
		}
		s, err := p.mayBecomeCreator(ctx, u.ID)
		if err != nil {
			return "", err
		}
		in = s == nil
	} else {
		_, l, err := p.findLink(ctx, app, secret)
		if err != nil {
			return "", err
		}
		if in, err = p.isIn(ctx, u, l); err != nil {
			return "", err
		} else if !in {
			if _, err := p.mayJoin(ctx, u.ID); err != nil {
				return "", err
			}
		}
		from = l.From
	}
	if !in {
		return p.inviter(ctx, app, secret, room)
	}
	return from, nil
}

// joinApp is the app's name for a page, or empty if the link is for creators.
func joinApp(app string) string {
	if app == creatorPart {
		return ""
	}
	return app
}

func invitesTo(from, app string) string {
	if app == creatorPart {
		return from + " invites you to make apps here"
	}
	return from + " invites you to " + app
}

// joinLeads is where one goes after joining.
func (p *Publisher) joinLeads(app string) string {
	if app == creatorPart {
		return p.cfg.PublicURL + "/"
	}
	return p.appURL(app)
}
