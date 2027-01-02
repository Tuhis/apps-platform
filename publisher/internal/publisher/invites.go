package publisher

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// Links with which an app's author lets people in: docs/03-invite-links.md. How
// they join is in join.go. The database has only a number for each link. The link
// is computed from that, the app and a key in the settings, so neither the
// database nor a backup holds anything that lets someone in.

const (
	inviteMade  = "invite.made"
	inviteEnded = "invite.ended"
)

var maxInvites = atMost{50, 24 * time.Hour, inviteMade, "new invite links"}

// inviteKey is what links are computed with. Without one there are no links,
// nobody can join, and what is unfinished stays so.
type inviteKey []byte

const minInviteKey = 32 // characters

var errNoLinks = &userError{status: http.StatusServiceUnavailable, text: "invite links are switched off right now. Try again later, or ask the operator"}

// inviteKey reads the key each time, so that a new one needs no restart.
func (p *Publisher) inviteKey() (inviteKey, error) {
	if p.cfg.InviteKeyFile == "" {
		return nil, errNoLinks
	}
	b, err := os.ReadFile(p.cfg.InviteKeyFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNoLinks
	} else if err != nil {
		return nil, errors.Join(errNoLinks, err)
	}
	k := strings.TrimSpace(string(b))
	if k == "" {
		return nil, errNoLinks
	} else if len(k) < minInviteKey {
		return nil, errors.Join(errNoLinks, fmt.Errorf("the key for invite links has less than %d characters", minInviteKey))
	}
	return inviteKey(k), nil
}

// mac is for one purpose, so that what is computed for one is worth nothing for
// another.
func (k inviteKey) mac(purpose string, parts ...string) []byte {
	h := hmac.New(sha256.New, k)
	for _, s := range append([]string{purpose}, parts...) {
		fmt.Fprintf(h, "%d:%s", len(s), s)
	}
	return h.Sum(nil)
}

// id tells keys apart, and says nothing about them.
func (k inviteKey) id() string { return hex.EncodeToString(k.mac("key")[:8]) }

func (k inviteKey) secret(app, number string) string {
	return base64.RawURLEncoding.EncodeToString(k.mac("link", app, number))
}

// invite is an app's open link. There is one at most.
type invite struct {
	App, Owner string
	number     string // never used twice
	key        string // inviteKey.id
	made       time.Time
}

func getInvite(ctx context.Context, q querier, app string) (*invite, error) {
	i := &invite{App: app}
	var made int64
	err := q.QueryRowContext(ctx, `SELECT owner, number, key, made FROM invites JOIN apps ON apps.name = app WHERE app = $1 AND deleted IS NULL AND ended IS NULL`, app).
		Scan(&i.Owner, &i.number, &i.key, &made)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	i.made = time.Unix(made, 0)
	return i, err
}

// room is how many more people an app can take. Someone who is just joining has
// a place already.
func room(ctx context.Context, q querier, app string) (n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT $2 - (SELECT count(*) FROM guests WHERE app = $1)
		- (SELECT count(*) FROM joins WHERE app = $1 AND state = 'ordered' AND taken > $3)`,
		app, maxGuests, time.Now().Add(-holdPlace).Unix()).Scan(&n)
	return max(n, 0), err
}

// Invitation is an app's link as its author sees it.
type Invitation struct {
	URL  string // empty if there is none
	Room int    // also if there is none
	Off  bool   // links are switched off
	Why  string // the last one ended, if its author didn't do it
}

// Why a link ended without its author ending it. The first is also in the
// database's trigger, which ends it however a guest is removed.
var whyEnded = map[string]string{
	"removed": "because a guest was removed, who could have come back through it",
	"role":    "because the operator took the access of one of the guests away, who could have come back through it",
}

func (p *Publisher) Invitation(ctx context.Context, u User, app string) (*Invitation, error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return nil, err
	}
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return &Invitation{Off: true}, nil
	}
	i, err := getInvite(ctx, p.db, app)
	if err != nil {
		return nil, err
	}
	n, err := room(ctx, p.db, app)
	if err != nil {
		return nil, err
	}
	if i == nil || i.key != key.id() {
		var why string
		err := p.db.QueryRowContext(ctx, `SELECT why FROM invites WHERE app = $1 AND ended IS NOT NULL`, app).Scan(&why)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return &Invitation{Room: n, Why: whyEnded[why]}, err
	}
	return &Invitation{URL: p.inviteURL(key, i), Room: n}, nil
}

func (p *Publisher) logKey(err error) {
	if err != error(errNoLinks) {
		p.log.Error("the key for invite links", "err", err)
	}
}

func (p *Publisher) inviteURL(key inviteKey, i *invite) string {
	return p.cfg.PublicURL + joinPath + i.App + "/" + key.secret(i.App, i.number)
}

// Invite makes an app's link, or returns the one there is. With anew, that one
// ends and another is made.
func (p *Publisher) Invite(ctx context.Context, u User, app string, anew bool, by string) (*Invitation, error) {
	key, err := p.inviteKey()
	if err != nil {
		p.logKey(err)
		return nil, errNoLinks
	}
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := ownApp(ctx, tx, u, app); err != nil {
			return err
		}
		i, err := getInvite(ctx, tx, app)
		if err != nil {
			return err
		}
		if i != nil && i.key == key.id() && !anew {
			return nil
		}
		if err := maxInvites.allow(ctx, tx, u); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO invites (app, number, key, made) VALUES ($1, $2, $3, $4)
			ON CONFLICT (app) DO UPDATE SET number = excluded.number, key = excluded.key, made = excluded.made, ended = NULL, why = ''`,
			app, rand.Text(), key.id(), time.Now().Unix()); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, inviteMade, by, "")
	})
	if err != nil {
		return nil, p.noted(ctx, u, app, err)
	}
	return p.Invitation(ctx, u, app)
}

// EndInvite also works while links are switched off.
func (p *Publisher) EndInvite(ctx context.Context, u User, app, by string) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := ownApp(ctx, tx, u, app); err != nil {
			return err
		}
		return p.endInvite(ctx, tx, u, app, by, "")
	})
}

// endInvite also sends a message, or none if it is empty.
func (p *Publisher) endInvite(ctx context.Context, tx *sql.Tx, u User, app, by, message string) error {
	r, err := tx.ExecContext(ctx, `UPDATE invites SET ended = unixepoch() WHERE app = $1 AND ended IS NULL`, app)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return refuse("%s has no invite link", app)
	}
	return p.audit(ctx, tx, u, app, inviteEnded, by, message)
}

// endInvitesOf ends the links of all apps that someone is a guest of, when their
// role is taken away: they would come back through one, with a new account.
func (p *Publisher) endInvitesOf(ctx context.Context, tx *sql.Tx, by User, user string) (apps []string, err error) {
	rows, err := tx.QueryContext(ctx, `UPDATE invites SET ended = unixepoch(), why = 'role'
		WHERE ended IS NULL AND app IN (SELECT app FROM guests WHERE user_id = $1) RETURNING app`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, err
		}
		apps = append(apps, app)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, app := range apps {
		if err := p.audit(ctx, tx, by, app, inviteEnded, "with the role of its guest "+user, ""); err != nil {
			return nil, err
		}
	}
	return apps, nil
}

// linkLine says for list_apps whether there is a link, and never shows it.
func (p *Publisher) linkLine(ctx context.Context, u User, app string) string {
	i, err := p.Invitation(ctx, u, app)
	switch {
	case err != nil:
		p.log.Warn("saying whether an app has a link", "app", app, "err", err)
	case i.URL != "":
		return fmt.Sprintf("  has an open invite link: %d more people can join. invite_link returns or ends it\n", i.Room)
	case i.Why != "":
		return "  its invite link has ended, " + i.Why + "\n"
	}
	return ""
}

type inviteArgs struct {
	App string `json:"app"`
	End bool   `json:"end,omitempty" jsonschema:"end the app's link instead: it lets nobody in any more. Whoever joined stays"`
	New bool   `json:"new,omitempty" jsonschema:"end the app's link and make another one"`
}

func (p *Publisher) inviteTool(ctx context.Context, u User, in inviteArgs) (string, error) {
	if in.End && in.New {
		return "", refuse("give either end or new")
	}
	if in.End {
		if err := p.EndInvite(ctx, u, in.App, byAgent); err != nil {
			return "", err
		}
		return "The link of " + in.App + " has ended. Whoever joined through it can still open the app: remove them with restrict_app.", nil
	}
	i, err := p.Invite(ctx, u, in.App, in.New, byAgent)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\n\nWhoever has this link can join %s, also someone who has no account here yet. They can then also open every app that is open to everyone here. %d more people can join. It works until it is ended, so the person should send it only to those they mean. Removing a guest ends it too.", i.URL, in.App, i.Room), nil
}

func (p *Publisher) invitePages(handle func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	handle("POST /apps/{app}/invite", func(rw http.ResponseWriter, r *http.Request, u User) error {
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<10)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		app := r.PathValue("app")
		var made *Invitation
		var err error
		switch r.PostForm.Get("change") {
		case "make":
			made, err = p.Invite(r.Context(), u, app, false, byConsole)
		case "new":
			_, err = p.Invite(r.Context(), u, app, true, byConsole)
		case "end":
			err = p.EndInvite(r.Context(), u, app, byConsole)
		default:
			err = refuse("the form is wrong")
		}
		if err != nil {
			return err
		}
		if made != nil && r.PostForm.Get("as") == "text" { // for the script, which copies it
			rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
			rw.Header().Set("Cache-Control", "no-store")
			_, err := io.WriteString(rw, made.URL)
			return err
		}
		http.Redirect(rw, r, panelOf(r, app)+"#link", http.StatusSeeOther)
		return nil
	})
}

func (p *Publisher) inviteRoutes(handle func(pattern string, f func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error)) {
	handle("GET /invites", p.adminInvites)
	handle("GET /creator-links", p.adminCreatorLinks)
	handle("GET /creator-invites", p.adminCreatorInvites)
	handle("POST /creator-invites/{user}/{n}", p.adminSetInvites)
	handle("GET /computers", p.adminComputers)
	handle("POST /computers/{user}/{n}", p.adminSetComputers)
	handle("POST /computer-cut-off/{computer}", p.adminCutOff)
	handle("POST /creator-link-end/{link}", func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
		err := p.endCreatorLink(ctx, operator, r.PathValue("link"))
		if err == nil {
			fmt.Fprintln(rw, "done")
		}
		return err
	})
	handle("POST /invite-end/{app}", func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
		err := p.endInviteOf(ctx, operator, r.PathValue("app"))
		if err == nil {
			fmt.Fprintln(rw, "done")
		}
		return err
	})
}

// endInviteOf is for an operator.
func (p *Publisher) endInviteOf(ctx context.Context, by User, app string) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		return p.endInvite(ctx, tx, by, app, "by the operator", news(by, "ended the invite link of %s", app))
	})
}

// openLink is what an operator may know of a link: never the link itself.
type openLink struct {
	app, name, owner string
	made             time.Time
	joined           int
	other            bool // of another key, so it lets nobody in
}

// openLinks are those of one app, or of all if it is empty. key may be nil.
func (p *Publisher) openLinks(ctx context.Context, key inviteKey, app string) (all []openLink, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT app, users.name, owner, invites.key, made,
			(SELECT count(*) FROM joins WHERE joins.number = invites.number AND state IN ('recorded', 'done'))
		FROM invites JOIN apps ON apps.name = app JOIN users ON users.id = owner WHERE ended IS NULL AND ($1 = '' OR app = $1) ORDER BY app`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var l openLink
		var id string
		var made int64
		if err := rows.Scan(&l.app, &l.name, &l.owner, &id, &made, &l.joined); err != nil {
			return nil, err
		}
		l.made, l.other = time.Unix(made, 0), key != nil && id != key.id()
		all = append(all, l)
	}
	return all, rows.Err()
}

// adminInvites lists the open links, never the links themselves, and the joins
// that aren't finished.
func (p *Publisher) adminInvites(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	key, err := p.inviteKey()
	if err != nil {
		fmt.Fprintln(rw, "There is no key for links, so nobody can join:", strings.ReplaceAll(err.Error(), "\n", ": "))
	}
	links, err := p.openLinks(ctx, key, "")
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tAUTHOR\tID\tMADE\tJOINED")
	for _, l := range links {
		note := ""
		if l.other {
			note = " (of another key, so it lets nobody in)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d%s\n", l.app, l.name, l.owner, l.made.UTC().Format(time.DateOnly), l.joined, note)
	}
	w.Flush()
	return p.listOpenJoins(ctx, rw, guestJoins, key)
}

func (p *Publisher) listOpenJoins(ctx context.Context, rw io.Writer, k *joinKind, key inviteKey) error {
	open, err := p.openJoins(ctx, k)
	if err != nil || open == nil {
		return err
	}
	fmt.Fprintln(rw, "\nNot finished:")
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "FOR\tUSERNAME\tID\tSINCE\tSTATE")
	for _, j := range open {
		state := map[string]string{joinOrdered: "an account is being made", joinRecorded: "waits for the role"}[j.state]
		if key == nil || j.key != key.id() {
			state += ", and stays so: its link belongs to another key. Give the person a role, or none"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", j.where, j.name, j.user, time.Unix(j.taken, 0).UTC().Format(timeFormat), state)
	}
	return w.Flush()
}

// sameSecret takes the same time wherever they differ.
func sameSecret(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
