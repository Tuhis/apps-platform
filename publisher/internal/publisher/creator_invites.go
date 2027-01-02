package publisher

import (
	"context"
	"database/sql"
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

// Creators invite creators, for as many people as an operator allows:
// docs/19-creators-invites.md. Their links are those of creators.go, each for one
// person. users.invites is how many people somebody may still invite. It falls
// when someone has joined, so an open link only holds one of them.

const (
	mostInvites = 10
	invitesSet  = "invites.set" // the audit log's detail is "<user ID> <number>"
	invitesPage = "/invites"
)

// waitingLinks is a condition for the links l that hold an invite.
const waitingLinks = `l.by_invite AND l.ended IS NULL AND l.until > unixepoch()
	AND NOT EXISTS (SELECT 1 FROM creator_joins WHERE link = l.id AND state IN ('recorded', 'done', 'closed'))`

// invitesOf returns how many people someone may still invite, and how many of
// those have an open link. With a key, links of another one don't count: they let
// nobody in.
func invitesOf(ctx context.Context, q querier, user, key string) (left, open int, err error) {
	err = q.QueryRowContext(ctx, `SELECT invites, (SELECT count(*) FROM creator_links l WHERE maker = users.id AND $2 IN ('', l.key) AND `+waitingLinks+`)
		FROM users WHERE id = $1`, user, key).Scan(&left, &open)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return left, open, err
}

// useInvite is for a link that somebody has just joined through. It returns how
// many the maker has left, or errLink if they had none.
func useInvite(ctx context.Context, tx *sql.Tx, l *creatorLink) (left int, err error) {
	err = tx.QueryRowContext(ctx, `UPDATE users SET invites = invites - 1 WHERE id = $1 AND invites > 0 RETURNING invites`, l.maker.ID).Scan(&left)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errLink
	}
	return left, err
}

// setInvites says how many people a creator may still invite. If their open links
// hold more, all of those end.
func (p *Publisher) setInvites(ctx context.Context, by User, user, name string, n int) (before int, ended int64, err error) {
	if n < 0 || n > mostInvites {
		return 0, 0, refuse("a creator can have 0 to %d invites", mostInvites)
	}
	unlock, err := p.roleLock(ctx) // who loses the role loses the invites
	if err != nil {
		return 0, 0, err
	}
	defer unlock()
	if n > 0 {
		now, err := p.standing(ctx)
		if err != nil {
			return 0, 0, err
		} else if now.Roles[user] != access.Creator {
			return 0, 0, refuse("only a creator can have invites")
		}
	}
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		var open int
		if before, open, err = invitesOf(ctx, tx, user, ""); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, `UPDATE users SET invites = $1 WHERE id = $2`, n, user)
		if err != nil {
			return err
		} else if rows, _ := r.RowsAffected(); rows == 0 {
			return refuse("they haven't been here yet. They can get invites after their first visit")
		}
		also := ""
		if n < open {
			if r, err = tx.ExecContext(ctx, `UPDATE creator_links l SET ended = unixepoch() WHERE maker = $1 AND `+waitingLinks, user); err != nil {
				return err
			}
			ended, _ = r.RowsAffected()
			also = ". Their open links have ended"
		}
		return p.audit(ctx, tx, by, "", invitesSet, fmt.Sprintf("%s %d", user, n),
			news(by, "let %s invite %d more to be creators, was %d%s", called(name, user), n, before, also))
	})
	return before, ended, err
}

// invite makes a link for one person, if someone has an invite that no open link
// holds. The operator hears of it when somebody joins.
func (p *Publisher) invite(ctx context.Context, u User) error {
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return errNoLinks
	}
	return p.noted(ctx, u, "", inTx(ctx, p.db, func(tx *sql.Tx) error {
		if left, open, err := invitesOf(ctx, tx, u.ID, key.id()); err != nil {
			return err
		} else if open >= left {
			return refuse("you have no invite left for another link")
		}
		if err := maxCreatorLinks.allow(ctx, tx, u); err != nil {
			return err
		}
		id, err := addCreatorLink(ctx, tx, key, u, 1, true)
		if err != nil {
			return err
		}
		return p.audit(ctx, tx, u, "", creatorLinkMade, creatorLinkName(id)+" from an invite", "")
	}))
}

// endOwnLink gives an invite back. It also works while links are switched off.
func (p *Publisher) endOwnLink(ctx context.Context, u User, id int64) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE creator_links l SET ended = unixepoch() WHERE id = $1 AND maker = $2 AND `+waitingLinks, id, u.ID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return errNoSuchLink
		}
		return p.audit(ctx, tx, u, "", creatorLinkEnded, creatorLinkName(id), "")
	})
}

// ownLinks are someone's links that hold an invite, the newest first.
func (p *Publisher) ownLinks(ctx context.Context, u User) (all []creatorLink, err error) {
	links, err := getCreatorLinks(ctx, p.db, 0)
	for _, l := range links {
		if l.byInvite && l.maker.ID == u.ID && !l.joined {
			all = append([]creatorLink{l}, all...)
		}
	}
	return all, err
}

// invitee is someone who became a creator through a link.
type invitee struct {
	User
	at time.Time
}

// invitedBy are those whom someone brought, the newest first. If own is set, only
// with an invite and not as an operator.
func (p *Publisher) invitedBy(ctx context.Context, user string, own bool) (all []invitee, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT users.id, `+userName+`, at FROM creator_joins j JOIN creator_links l ON l.id = j.link JOIN users ON users.id = j.user_id
		WHERE maker = $1 AND (by_invite OR NOT $2) AND state IN ('recorded', 'done') ORDER BY at DESC, j.id DESC`, user, own)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i invitee
		var at int64
		if err := rows.Scan(&i.ID, &i.Name, &at); err != nil {
			return nil, err
		}
		i.at = time.Unix(at, 0)
		all = append(all, i)
	}
	return all, rows.Err()
}

// inviterOf is whose link made someone a creator, or nil.
func (p *Publisher) inviterOf(ctx context.Context, user string) (inviter *User, byInvite bool, err error) {
	inviter = &User{}
	err = p.db.QueryRowContext(ctx, `SELECT users.id, `+userName+`, by_invite FROM creator_joins j JOIN creator_links l ON l.id = j.link JOIN users ON users.id = maker
		WHERE user_id = $1 AND state IN ('recorded', 'done') ORDER BY j.id DESC LIMIT 1`, user).Scan(&inviter.ID, &inviter.Name, &byInvite)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return inviter, byInvite, err
}

// The creator's pages.

func (p *Publisher) creatorInvitePages(handle func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	handle("GET "+invitesPage, p.showInvites)
	handle("POST "+invitesPage, func(rw http.ResponseWriter, r *http.Request, u User) error {
		if err := p.invite(context.WithoutCancel(r.Context()), u); err != nil {
			return err
		}
		http.Redirect(rw, r, invitesPage, http.StatusSeeOther)
		return nil
	})
	handle("GET "+invitesPage+"/{link}/end", func(rw http.ResponseWriter, r *http.Request, u User) error {
		links, err := p.ownLinks(r.Context(), u)
		if err != nil {
			return err
		}
		id := creatorLinkID(r.PathValue("link"))
		for _, l := range links {
			if l.id != id {
				continue
			}
			f, err := p.frame(r.Context(), u, "End an invite link", "apps")
			if err != nil {
				return err
			}
			p.show(rw, http.StatusOK, &console.InviteEnd{Frame: f, ID: id})
			return nil
		}
		return errNoSuchLink
	})
	handle("POST "+invitesPage+"/{link}/end", func(rw http.ResponseWriter, r *http.Request, u User) error {
		if err := p.endOwnLink(context.WithoutCancel(r.Context()), u, creatorLinkID(r.PathValue("link"))); err != nil {
			return err
		}
		http.Redirect(rw, r, invitesPage, http.StatusSeeOther)
		return nil
	})
}

func (p *Publisher) showInvites(rw http.ResponseWriter, r *http.Request, u User) error {
	ctx := r.Context()
	key, err := p.inviteKey()
	of := ""
	if err != nil {
		p.logKey(err)
	} else {
		of = key.id()
	}
	left, open, err := invitesOf(ctx, p.db, u.ID, of)
	if err != nil {
		return err
	}
	page := &console.Invites{Off: key == nil, Free: max(left-open, 0)}
	if key != nil {
		links, err := p.ownLinks(ctx, u)
		if err != nil {
			return err
		}
		for _, l := range links {
			if l.key == of {
				page.Links = append(page.Links, console.InviteLink{ID: l.id, URL: p.cfg.PublicURL + joinPath + creatorPart + "/" + key.creatorSecret(&l), Until: l.until, Joining: !l.room()})
			}
		}
	}
	came, err := p.invitedBy(ctx, u.ID, true)
	if err != nil {
		return err
	}
	for _, i := range came {
		page.Joined = append(page.Joined, console.Invited{ID: i.ID, Name: i.Name, At: i.at})
	}
	if page.Frame, err = p.frame(ctx, u, "Your invites", "apps"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// invitesRow is the way to that page, for a creator who has invites or through
// whose invites somebody joined. nil for everyone else.
func (p *Publisher) invitesRow(ctx context.Context, u User) (*console.InvitesRow, error) {
	of := ""
	if key, err := p.inviteKey(); err == nil {
		of = key.id()
	}
	left, open, err := invitesOf(ctx, p.db, u.ID, of)
	if err != nil {
		return nil, err
	}
	if free := left - open; free > 0 {
		more := ""
		if open > 0 {
			more = " more"
		}
		return &console.InvitesRow{Title: "Invite a friend", Text: fmt.Sprintf("You can invite %d%s", free, more), Do: "Invite"}, nil
	}
	row := &console.InvitesRow{Title: "Your invites", Do: "See"}
	if left > 0 {
		row.Text = numbered(open, "link waits", "links wait") + " for a friend"
		return row, nil
	}
	came, err := p.invitedBy(ctx, u.ID, true)
	if err != nil || len(came) == 0 {
		return nil, err
	}
	row.Text = "None left. " + numbered(len(came), "friend", "friends") + " joined"
	return row, nil
}

func numbered(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// The operator's side.

func (p *Publisher) askInvites(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	page, err := p.asksAboutPerson(ctx, r)
	if err != nil {
		return nil, err
	}
	who := page.Who
	if who.Name == "" || who.Role != roleTexts[access.Creator] {
		return nil, refuse("only a creator who has been here can have invites")
	}
	left, open, err := invitesOf(ctx, p.db, who.ID, "")
	if err != nil {
		return nil, err
	}
	now := fmt.Sprintf("Now %d", left)
	if open > 0 {
		now += ", and " + numbered(open, "has", "have") + " an open link"
	}
	value := strconv.Itoa(left)
	if r.PostForm.Has("invites") {
		value = r.PostForm.Get("invites")
	}
	page.Heading = []console.Phrase{phrase("How many friends may"), {Name: who.Shown(), Text: " still invite?"}}
	page.Lines = [][]console.Phrase{{phrase("Each one can make an account and publish apps here.")}}
	page.Fields = []console.OperatorField{{Name: "invites", Label: fmt.Sprintf("Invites left, 0 to %d", mostInvites), Now: now, Value: value}}
	page.Button = []console.Phrase{phrase("Save")}
	page.Facts = append(page.Facts, fact(phrase("An invite is used up when someone joins, and not before.")))
	if open > 0 {
		page.Facts = append(page.Facts, mind(phrase(fmt.Sprintf("Below %d, all their open links end.", open))))
	}
	page.Facts = append(page.Facts, fact(phrase("They aren’t told, so tell them. They find it under Apps.")), notified)
	return page, nil
}

// saveInvites is the form of askInvites.
func (p *Publisher) saveInvites(ctx context.Context, r *http.Request, u User) (string, error) {
	id, name, err := p.operatorsPerson(ctx, r.PathValue("id"))
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("invites")))
	if err != nil || n < 0 || n > mostInvites {
		return "", retry(fmt.Sprintf("Enter a whole number from 0 to %d.", mostInvites))
	}
	_, _, err = p.setInvites(ctx, u, id, name, n)
	return operatorPerson(id), err
}

// invitesCard is for a person's page, or nil.
func (p *Publisher) invitesCard(ctx context.Context, who *console.OperatorWho) (*console.OperatorInvites, error) {
	left, open, err := invitesOf(ctx, p.db, who.ID, "")
	if err != nil {
		return nil, err
	}
	came, err := p.invitedBy(ctx, who.ID, false)
	creator := who.Role == roleTexts[access.Creator]
	if err != nil || !creator && len(came) == 0 {
		return nil, err
	}
	card := &console.OperatorInvites{Left: left, Change: creator}
	if open > 0 {
		card.Open = numbered(open, "link is", "links are") + " open"
	}
	for _, i := range came {
		card.Came = append(card.Came, console.Phrase{Name: i.Name, Link: operatorPerson(i.ID)})
	}
	return card, nil
}

// aboutInviter is for an operator who may take the role from someone. The inviter
// keeps their invites (docs/19, D7), so the operator should know of them.
func (p *Publisher) aboutInviter(ctx context.Context, user string) ([]console.Phrase, error) {
	inviter, byInvite, err := p.inviterOf(ctx, user)
	if err != nil || inviter == nil || !byInvite {
		return nil, err
	}
	left, _, err := invitesOf(ctx, p.db, inviter.ID, "")
	if err != nil {
		return nil, err
	}
	text := " invited them, and has no invites left."
	if left > 0 {
		text = fmt.Sprintf(" invited them, and can still invite %d. With another link, they could come back with a new account.", left)
	}
	return []console.Phrase{{Name: inviter.Name, Link: operatorPerson(inviter.ID), Text: text}}, nil
}

func (p *Publisher) adminCreatorInvites(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	rows, err := p.db.QueryContext(ctx, `SELECT id, name, invites, (SELECT count(*) FROM creator_links l WHERE maker = users.id AND `+waitingLinks+`),
			(SELECT count(*) FROM creator_joins j JOIN creator_links l ON l.id = j.link WHERE maker = users.id AND by_invite AND state IN ('recorded', 'done')) AS joined
		FROM users WHERE invites > 0 OR EXISTS (SELECT 1 FROM creator_links WHERE maker = users.id AND by_invite) ORDER BY name, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tID\tLEFT\tOPEN LINKS\tJOINED")
	for rows.Next() {
		var id, name string
		var left, open, joined int
		if err := rows.Scan(&id, &name, &left, &open, &joined); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\n", name, id, left, open, joined)
	}
	w.Flush()
	return rows.Err()
}

func (p *Publisher) adminSetInvites(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		return fmt.Errorf("say how many people they may still invite, from 0 to %d", mostInvites)
	}
	user, name, err := p.findPerson(ctx, r.PathValue("user"), nil)
	if err != nil {
		return err
	}
	before, ended, err := p.setInvites(ctx, operator, user, name, n)
	if err != nil {
		return err
	}
	fmt.Fprintf(rw, "%s may still invite %d, was %d\n", called(name, user), n, before)
	if ended > 0 {
		fmt.Fprintf(rw, "That is fewer than had an open link, so these have ended: %d\n", ended)
	}
	return nil
}
