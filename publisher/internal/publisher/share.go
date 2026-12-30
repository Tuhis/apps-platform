package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// How authors choose who can open their apps: in the console, or through their
// agent. The record and its copy are in sharing.go.

// Closing an app and removing a guest are never refused for it, but count.
var maxShared = atMost{200, 24 * time.Hour, accessChanged, "changes of who can open apps"}

// Where a change came from, for the audit log.
const (
	byConsole = "in the console"
	byAgent   = "by an agent"
)

// Share lets everyone with a role in, or adds the person with this ID. Not in
// force means that the change is saved, and copied later.
func (p *Publisher) Share(ctx context.Context, u User, app string, everyone bool, who, by string) (inForce bool, err error) {
	if !everyone {
		if _, err := ownApp(ctx, p.db, u, app); err != nil { // before anything about others
			return false, err
		}
		can, err := p.canBeAdded(ctx)
		if err != nil {
			return false, err
		}
		if !slices.ContainsFunc(can, func(c person) bool { return c.id == who }) {
			return false, refuse("this person can't be added. They need access here, and have to open the console once")
		}
	}
	return p.changeOwn(ctx, u, app, by, func(tx *sql.Tx, s *sharing, rev int64) (string, error) {
		if err := maxShared.allow(ctx, tx, u); err != nil {
			return "", err
		}
		if everyone {
			return setEveryone(ctx, tx, app, true, rev)
		}
		return addGuest(ctx, tx, s, who, rev)
	})
}

// Restrict makes an app invite-only, or removes a guest.
func (p *Publisher) Restrict(ctx context.Context, u User, app string, inviteOnly bool, who, by string) (inForce bool, err error) {
	return p.changeOwn(ctx, u, app, by, func(tx *sql.Tx, s *sharing, rev int64) (string, error) {
		if inviteOnly {
			return setEveryone(ctx, tx, app, false, rev)
		}
		return removeGuest(ctx, tx, s, who)
	})
}

// changeOwn also works for an app that the operator has stopped, or that is
// being deployed.
func (p *Publisher) changeOwn(ctx context.Context, u User, app, by string, do func(tx *sql.Tx, s *sharing, rev int64) (string, error)) (inForce bool, err error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return false, err
	}
	err = p.changeSharing(context.WithoutCancel(ctx), u, app, func(tx *sql.Tx, s *sharing, rev int64) (string, error) {
		if s.Owner != u.ID {
			return "", refuse("you have no app called %q", app)
		}
		detail, err := do(tx, s, rev)
		return detail + " " + by, err
	})
	if errors.Is(err, errNotCopied) {
		return false, nil
	}
	return err == nil, p.noted(ctx, u, app, err)
}

// canBeAdded is everyone who has a role and has been here (D7, D14).
func (p *Publisher) canBeAdded(ctx context.Context) ([]person, error) {
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return nil, errors.Join(errCantAsk, err)
	}
	all, err := p.people(ctx)
	return slices.DeleteFunc(all, func(u person) bool { return roles[u.id] == "" }), err
}

// Shared is what an app's author sees of who can open it.
type Shared struct {
	sharing
	InForce bool
	Unknown bool     // whether it is in force can't be told now
	Left    []string // guests who don't get in until the operator has looked: see difference
}

func (p *Publisher) Shared(ctx context.Context, u User, app string) (*Shared, error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return nil, err
	}
	all, err := getSharing(ctx, p.db, app)
	if err != nil {
		return nil, err
	}
	if all[app] == nil {
		return nil, refuse("you have no app called %q", app)
	}
	s := &Shared{sharing: *all[app]}
	have, err := p.access.App(ctx, app)
	if err != nil {
		s.Unknown = true
		return s, nil
	}
	d := compareAccess(app, &s.sharing, have)
	s.InForce = d.same()
	for _, l := range d.left {
		name := kindOf(l.grant)
		for _, g := range s.Guests {
			if g.ID == l.grant.User() {
				name = g.Called()
			}
		}
		s.Left = append(s.Left, strings.TrimSpace(name))
	}
	return s, nil
}

// Called is a name to show. Two people can have the same one, until one of them
// comes back with a new one.
func (g guest) Called() string {
	if g.Name == "" {
		return g.ID
	}
	return g.Name
}

func (s *sharing) names() []string {
	var all []string
	for _, g := range s.Guests {
		all = append(all, g.Called())
	}
	return all
}

// String is for agents, who pass it on.
func (s *sharing) String() string {
	switch {
	case s.Everyone && len(s.Guests) > 0:
		return "everyone who has access to this platform. If it is closed again, still these guests: " + strings.Join(s.names(), ", ")
	case s.Everyone:
		return "everyone who has access to this platform"
	case len(s.Guests) > 0:
		return "the person, and these guests: " + strings.Join(s.names(), ", ")
	}
	return "only the person themself"
}

// describe says it with whether it is in force, after a change.
func (s *Shared) describe() string {
	text := "Who can open " + s.App + " now: " + s.String() + "."
	switch {
	case s.Unknown:
		text += " Whether that is in force already can't be told right now. list_apps says it later."
	case !s.InForce:
		text += " THE LAST CHANGE IS SAVED, BUT NOT IN FORCE YET: whoever was removed may still get in, and whoever was added may not. That is tried again every few seconds. list_apps says when it is done. Tell the person."
	}
	if s.Left != nil {
		text += " These don't get in until the operator has looked at it: " + strings.Join(s.Left, ", ") + "."
	}
	return text
}

// openTo is for the answer to a deployment. It must not fail that.
func (p *Publisher) openTo(ctx context.Context, u User, app string) string {
	s, err := p.Shared(ctx, u, app)
	if err != nil {
		p.log.Warn("saying who can open an app", "app", app, "err", err)
		return ""
	}
	text := "\n" + s.describe()
	if !s.Everyone && s.Guests == nil {
		text += " Tell them so, and how to change it: they can ask you to share it, or do it at " + p.sharePage(app)
	}
	return text
}

func (p *Publisher) sharePage(app string) string {
	return p.cfg.PublicURL + "/apps/" + url.PathEscape(app) + "/sharing"
}

type (
	shareArgs struct {
		App      string `json:"app"`
		Everyone bool   `json:"everyone,omitempty" jsonschema:"let in everyone who has access to this platform, now or later"`
		Person   string `json:"person,omitempty" jsonschema:"or add one person, by their exact username"`
	}
	restrictArgs struct {
		App        string `json:"app"`
		InviteOnly bool   `json:"invite_only,omitempty" jsonschema:"let in only the author and the app's guests"`
		Person     string `json:"person,omitempty" jsonschema:"or remove one guest, by their username as list_apps shows it"`
	}
)

func (p *Publisher) shareByName(ctx context.Context, u User, in shareArgs) (string, error) {
	if in.Everyone == (in.Person != "") {
		return "", refuse("give either everyone or a person")
	}
	id := ""
	if !in.Everyone {
		if _, err := ownApp(ctx, p.db, u, in.App); err != nil {
			return "", err
		}
		can, err := p.canBeAdded(ctx)
		if err != nil {
			return "", err
		}
		can = slices.DeleteFunc(can, func(c person) bool { return c.name != strings.TrimSpace(in.Person) })
		if len(can) != 1 {
			// The same for a name that nobody has, for someone without a role
			// and for one that two people have.
			return "", refuse("nobody with this username can be added. Your person can choose from a list in the console: %s", p.sharePage(in.App))
		}
		id = can[0].id
	}
	if _, err := p.Share(ctx, u, in.App, in.Everyone, id, byAgent); err != nil {
		return "", err
	}
	return p.nowShared(ctx, u, in.App)
}

func (p *Publisher) restrictByName(ctx context.Context, u User, in restrictArgs) (string, error) {
	if in.InviteOnly == (in.Person != "") {
		return "", refuse("give either invite_only or a person")
	}
	id := ""
	if !in.InviteOnly {
		s, err := p.Shared(ctx, u, in.App)
		if err != nil {
			return "", err
		}
		who := slices.DeleteFunc(slices.Clone(s.Guests), func(g guest) bool { return g.Called() != strings.TrimSpace(in.Person) })
		switch len(who) {
		case 0:
			return "", refuse("%s has no guest with this username", in.App)
		case 1:
			id = who[0].ID
		default:
			return "", refuse("%s has more than one guest with this username. Your person can tell them apart in the console: %s", in.App, p.sharePage(in.App))
		}
	}
	if _, err := p.Restrict(ctx, u, in.App, in.InviteOnly, id, byAgent); err != nil {
		return "", err
	}
	return p.nowShared(ctx, u, in.App)
}

func (p *Publisher) nowShared(ctx context.Context, u User, app string) (string, error) {
	s, err := p.Shared(ctx, u, app)
	if err != nil {
		return "", err
	}
	return s.describe(), nil
}

// The console's page.

type sharingPage struct {
	*Shared
	CanAdd []addable
	Max    int // guests
}

type addable struct{ ID, Name string }

const sharingChanged = "Who can open it is changed."

func (p *Publisher) sharingPages(handle func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	handle("GET /apps/{app}/sharing", func(rw http.ResponseWriter, r *http.Request, u User) error {
		app := r.PathValue("app")
		s, err := p.Shared(r.Context(), u, app)
		if err != nil {
			return err
		}
		pg := sharingPage{Shared: s, Max: maxGuests}
		can, err := p.canBeAdded(r.Context())
		if err != nil {
			return err
		}
		names := map[string]int{}
		for _, c := range can {
			names[c.name]++
		}
		for _, c := range can {
			if c.id == u.ID || slices.ContainsFunc(s.Guests, func(g guest) bool { return g.ID == c.id }) {
				continue
			}
			name := c.name
			if names[name] > 1 {
				name = fmt.Sprintf("%s, here since %s", name, c.firstSeen.Format(timeFormat))
			}
			pg.CanAdd = append(pg.CanAdd, addable{c.id, name})
		}
		p.render(rw, http.StatusOK, "sharing", page{User: u, Title: "Who can open " + app, Notice: notice(r), Data: pg})
		return nil
	})
	handle("GET /apps/{app}/sharing/everyone", func(rw http.ResponseWriter, r *http.Request, u User) error {
		s, err := p.Shared(r.Context(), u, r.PathValue("app"))
		if err != nil {
			return err
		}
		p.render(rw, http.StatusOK, "everyone", page{User: u, Title: "Open " + s.App + " to everyone here?", Data: s})
		return nil
	})
	handle("POST /apps/{app}/sharing", func(rw http.ResponseWriter, r *http.Request, u User) error {
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<10)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		app, who := r.PathValue("app"), r.PostForm.Get("who")
		var err error
		switch r.PostForm.Get("change") {
		case "everyone":
			_, err = p.Share(r.Context(), u, app, true, "", byConsole)
		case "add":
			_, err = p.Share(r.Context(), u, app, false, who, byConsole)
		case "invited":
			_, err = p.Restrict(r.Context(), u, app, true, "", byConsole)
		case "remove":
			_, err = p.Restrict(r.Context(), u, app, false, who, byConsole)
		default:
			err = refuse("the form is wrong")
		}
		if err != nil {
			return err
		}
		// The page says whether it is in force.
		http.Redirect(rw, r, "/apps/"+url.PathEscape(app)+"/sharing?done="+url.QueryEscape(sharingChanged), http.StatusSeeOther)
		return nil
	})
}

// adminCloseAll makes every app invite-only that nobody has set, once authors can
// share them (D13). It can be repeated.
func (p *Publisher) adminCloseAll(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return err
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	rows, err := p.db.QueryContext(ctx, `SELECT name, owner FROM apps WHERE deleted IS NULL AND everyone AND NOT access_set ORDER BY name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type app struct{ name, owner string }
	var all []app
	for rows.Next() {
		var a app
		if err := rows.Scan(&a.name, &a.owner); err != nil {
			return err
		}
		all = append(all, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failed error
	for _, a := range all {
		who := called(names, a.owner)
		if roles[a.owner] != access.Creator {
			fmt.Fprintf(rw, "%s: SKIPPED, as its author %s can't publish any more. Settle it with `admin access %s everyone` or `invited`\n", a.name, who, a.name)
			continue
		}
		errSet := errors.New("somebody has set it meanwhile")
		err := p.changeSharing(ctx, operator, a.name, func(tx *sql.Tx, s *sharing, rev int64) (string, error) {
			// Not setEveryone, as nobody chose this for the app.
			r, err := tx.ExecContext(ctx, `UPDATE apps SET everyone = false WHERE name = $1 AND everyone AND NOT access_set`, a.name)
			if err != nil {
				return "", err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return "", errSet
			}
			return "invited with all", nil
		})
		switch {
		case errors.Is(err, errSet):
			fmt.Fprintf(rw, "%s: left as it is, as %v\n", a.name, err)
		case errors.Is(err, errNotCopied):
			fmt.Fprintf(rw, "%s: closed, but %v (%s)\n", a.name, err, who)
		case err != nil:
			failed = errors.Join(failed, fmt.Errorf("%s: %w", a.name, err))
		default:
			fmt.Fprintf(rw, "%s: closed (%s)\n", a.name, who)
		}
	}
	if len(all) == 0 {
		fmt.Fprintln(rw, "nothing to close")
	}
	if failed != nil {
		return fmt.Errorf("run it again: %w", failed)
	}
	return nil
}
