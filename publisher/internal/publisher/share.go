package publisher

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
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
			if p.cfg.PeopleFromLogin {
				return false, refuse("this person can't be added. They need access here")
			}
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
		return addGuest(ctx, tx, s, who, rev, false)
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

// canBeAdded is everyone who has a role, and has been here or is known from the
// login (D7, D14).
func (p *Publisher) canBeAdded(ctx context.Context) ([]person, error) {
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return nil, errors.Join(errCantAsk, err)
	}
	all, err := p.known(ctx)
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
	return p.sharedNow(ctx, app)
}

// sharedNow doesn't ask whose app it is.
func (p *Publisher) sharedNow(ctx context.Context, app string) (*Shared, error) {
	record, have, haveErr, err := p.readBoth(ctx, app)
	if err != nil {
		return nil, err
	}
	s := &Shared{sharing: *record}
	if haveErr != nil {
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

// String is for agents, who pass it on.
func (s *sharing) String() string {
	var names []string
	for _, g := range s.Guests {
		names = append(names, g.Called())
	}
	// It doesn't say who of them has no role now: that is the operator's to tell.
	guests := strings.Join(names, ", ") + ", as long as they have access here"
	switch {
	case s.Everyone && len(s.Guests) > 0:
		return "everyone who has access to this platform. If it is closed again, still these guests: " + guests
	case s.Everyone:
		return "everyone who has access to this platform"
	case len(s.Guests) > 0:
		return "the person, and these guests: " + guests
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

const whoIsntKnown = "Who can open it isn't known right now. list_apps says it later."

// openTo is for the answer to a deployment. It must not fail that.
func (p *Publisher) openTo(ctx context.Context, u User, app string) string {
	s, err := p.Shared(ctx, u, app)
	if err != nil {
		p.log.Warn("saying who can open an app", "app", app, "err", err)
		return "\n" + whoIsntKnown
	}
	text := "\n" + s.describe()
	if !s.Everyone && s.Guests == nil {
		text += " Tell them so, and how to change it: they can ask you to share it, or do it at " + p.sharePage(app)
	}
	return text
}

func (p *Publisher) sharePage(app string) string {
	return p.cfg.PublicURL + sharingPath(app)
}

type (
	shareArgs struct {
		App      string `json:"app"`
		Everyone bool   `json:"everyone,omitempty" jsonschema:"let in everyone who has access to this platform, now or later"`
		Person   string `json:"person,omitempty" jsonschema:"or add one person, by their username, name or email address, as your person gave it"`
	}
	restrictArgs struct {
		App        string `json:"app"`
		InviteOnly bool   `json:"invite_only,omitempty" jsonschema:"let in only the author and the app's guests"`
		Person     string `json:"person,omitempty" jsonschema:"or remove one guest, by their username, as list_apps shows it, or their name"`
	}
)

func (p *Publisher) shareByName(ctx context.Context, u User, in shareArgs) (string, error) {
	if in.Everyone == (in.Person != "") {
		return "", refuse("give either everyone or a person")
	}
	id, found, name := "", "", strings.TrimSpace(in.Person)
	if !in.Everyone {
		if _, err := ownApp(ctx, p.db, u, in.App); err != nil {
			return "", err
		}
		who, err := p.toAdd(ctx, u, in.App, name)
		if err != nil {
			return "", err
		}
		id, found = who.id, foundAs(name, "added", who)
	}
	inForce, err := p.Share(ctx, u, in.App, in.Everyone, id, byAgent)
	if err != nil {
		return "", err
	}
	text, err := p.nowShared(ctx, u, in.App, inForce)
	return text + found, err
}

func (p *Publisher) restrictByName(ctx context.Context, u User, in restrictArgs) (string, error) {
	if in.InviteOnly == (in.Person != "") {
		return "", refuse("give either invite_only or a person")
	}
	id, found, name := "", "", strings.TrimSpace(in.Person)
	if !in.InviteOnly {
		s, err := p.Shared(ctx, u, in.App)
		if err != nil {
			return "", err
		}
		who := slices.DeleteFunc(slices.Clone(s.Guests), func(g guest) bool { return g.Called() != name })
		if len(who) == 0 {
			fits, err := p.guestsNamed(ctx, s, name)
			if err == nil && len(fits) == 0 && p.lookAgain(ctx) {
				fits, err = p.guestsNamed(ctx, s, name)
			}
			if err != nil {
				return "", err
			}
			if len(fits) > 1 {
				return "", p.several(in.App, "removed", fits)
			}
			if len(fits) == 1 {
				who = []guest{{ID: fits[0].id}}
				found = foundAs(name, "removed", fits[0])
			}
		}
		switch len(who) {
		case 0:
			if s.Everyone {
				return "", refuse("%s has no guest with this name. It is open to everyone who has access here, so they can open it like everyone else. Only invite_only changes that", in.App)
			}
			return "", refuse("%s has no guest with this name", in.App)
		case 1:
			id = who[0].ID
		default:
			return "", refuse("%s has more than one guest with this username. Your person can tell them apart in the console: %s", in.App, p.sharePage(in.App))
		}
	}
	before, err := p.Invitation(ctx, u, in.App)
	if err != nil {
		return "", err
	}
	inForce, err := p.Restrict(ctx, u, in.App, in.InviteOnly, id, byAgent)
	if err != nil {
		return "", err
	}
	text, err := p.nowShared(ctx, u, in.App, inForce)
	if i, e := p.Invitation(ctx, u, in.App); before.URL != "" && err == nil && e == nil && i.Why != "" {
		text += " Its invite link has ended, " + i.Why + "."
	}
	return text + found, err
}

// guestsNamed is whom of an app's guests a name or an email address fits.
func (p *Publisher) guestsNamed(ctx context.Context, s *Shared, name string) ([]person, error) {
	all, err := p.known(ctx)
	if err != nil {
		return nil, err
	}
	isGuest := func(c person) bool {
		return slices.ContainsFunc(s.Guests, func(g guest) bool { return g.ID == c.id })
	}
	fits := named(name, slices.DeleteFunc(slices.Clone(all), func(c person) bool { return !isGuest(c) }))
	// Someone's username isn't taken for a guest's first name.
	has := func(c person) bool { return c.name == name }
	if !strings.Contains(name, "@") && slices.ContainsFunc(all, has) && !slices.ContainsFunc(fits, has) {
		return nil, nil
	}
	return fits, nil
}

// nowShared answers a change, with whether that was in force at once.
func (p *Publisher) nowShared(ctx context.Context, u User, app string, inForce bool) (string, error) {
	s, err := p.Shared(ctx, u, app)
	if err != nil {
		return "", err
	}
	s.Unknown = s.Unknown && inForce // or it is known that it wasn't
	return s.describe(), nil
}

// The console's pages.

const sharingChanged = "Who can open it is changed."

const untilLooked, untilDecided = "the operator has looked at it", "you decide on Repairs who is right"

// notInForce says so on a page, or is empty.
func (s *Shared) notInForce(until string) string {
	var all []string
	switch {
	case s.Unknown:
		all = append(all, "Whether the last change is in force can’t be told right now.")
	case !s.InForce:
		all = append(all, "The last change is saved, but not in force yet. Someone you removed may still get in, and someone you added may not. This is tried again every few seconds.")
	}
	if s.Left != nil {
		all = append(all, "Not let in until "+until+": "+strings.Join(s.Left, ", ")+".")
	}
	return strings.Join(all, " ")
}

// sharingForms are what the author and an operator choose from.
func (p *Publisher) sharingForms(ctx context.Context, s *Shared, to string) (console.SharingForms, error) {
	f := console.SharingForms{App: s.App, Visited: !p.cfg.PeopleFromLogin, To: to, Everyone: s.Everyone, Most: len(s.Guests) >= maxGuests, NotYet: s.notInForce(untilLooked)}
	can, err := p.canBeAdded(ctx)
	if err != nil {
		return f, err
	}
	names := map[string]int{}
	for _, c := range can {
		names[c.name]++
	}
	for _, g := range s.Guests {
		if g.Name != "" && !slices.ContainsFunc(can, func(c person) bool { return c.id == g.ID }) {
			names[g.Name]++
		}
	}
	apart := func(name string, firstSeen time.Time) string {
		if names[name] > 1 && firstSeen.Unix() <= 0 {
			return name + ", not here yet"
		} else if names[name] > 1 {
			return fmt.Sprintf("%s, here since %s", name, firstSeen.UTC().Format(timeFormat))
		}
		return name
	}
	joined, err := p.joinedAt(ctx, s.App)
	if err != nil {
		return f, err
	}
	for _, g := range s.Guests {
		one := console.Guest{ID: g.ID, Full: g.full, Name: apart(g.Called(), time.Unix(g.seen, 0))}
		if at, ok := joined[g.ID]; ok {
			one.Notes = []string{console.JoinedAt(at)}
		}
		f.Guests = append(f.Guests, one)
	}
	for _, c := range can {
		if c.id != s.Owner && !slices.ContainsFunc(s.Guests, func(g guest) bool { return g.ID == c.id }) {
			f.CanAdd = append(f.CanAdd, console.Guest{ID: c.id, Full: c.full, Name: apart(c.name, c.firstSeen)})
		}
	}
	// As they are shown.
	inOrder := func(a, b console.Guest) int {
		return cmp.Or(cmp.Compare(strings.ToLower(cmp.Or(a.Full, a.Name)), strings.ToLower(cmp.Or(b.Full, b.Name))), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	}
	slices.SortFunc(f.Guests, inOrder)
	slices.SortFunc(f.CanAdd, inOrder)
	return f, nil
}

// lookedFor is what one typed to find someone, where no script does it.
func lookedFor(r *http.Request) string {
	find := clean(r.URL.Query().Get("find"))
	if len(find) > maxLookedFor {
		return ""
	}
	return find
}

const maxLookedFor = 400 // the field takes 100 letters

func (p *Publisher) sharingPages(handle func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	handle("GET /apps/{app}/sharing", p.appPage) // with the panel open
	handle("GET /apps/{app}/sharing/everyone", func(rw http.ResponseWriter, r *http.Request, u User) error {
		app := r.PathValue("app")
		if _, err := ownApp(r.Context(), p.db, u, app); err != nil {
			return err
		}
		f, err := p.frame(r.Context(), u, "Open "+app+" to everyone here?", "apps")
		if err != nil {
			return err
		}
		p.show(rw, http.StatusOK, &console.SharingEveryone{Frame: f, App: app, OnList: r.URL.Query().Get("from") == fromApps})
		return nil
	})
	handle("POST /apps/{app}/sharing", func(rw http.ResponseWriter, r *http.Request, u User) error {
		r.Body = http.MaxBytesReader(rw, r.Body, maxActionForm)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		app, who := r.PathValue("app"), r.PostForm.Get("who")
		var inForce bool
		var err error
		switch r.PostForm.Get("change") {
		case "everyone":
			inForce, err = p.Share(r.Context(), u, app, true, "", byConsole)
		case "add":
			inForce, err = p.Share(r.Context(), u, app, false, who, byConsole)
		case "invited":
			inForce, err = p.Restrict(r.Context(), u, app, true, "", byConsole)
		case "remove":
			inForce, err = p.Restrict(r.Context(), u, app, false, who, byConsole)
		default:
			err = refuse("the form is wrong")
		}
		if err != nil {
			return err
		}
		// The page says whether it is in force now, if it can tell.
		text := sharingChanged
		if !inForce {
			text += " That wasn't in force at once."
		}
		setDone(rw, url.QueryEscape(app+" "+text), 60)
		http.Redirect(rw, r, panelOf(r, app), http.StatusSeeOther)
		return nil
	})
}

const fromApps = "apps" // what a form says that is on the panel on Apps

// panelOf is the address of the panel that a form came from.
func panelOf(r *http.Request, app string) string {
	if r.PostForm.Get("from") == fromApps {
		return "/?share=" + url.QueryEscape(app)
	}
	return sharingPath(app)
}

// sharePanel is where an author chooses who can open an app. It refuses who isn't
// the author. s may be nil, and is what Shared returns.
func (p *Publisher) sharePanel(rw http.ResponseWriter, r *http.Request, u User, app string, s *Shared, onList bool) (*console.SharePanel, error) {
	var err error
	if s == nil {
		if s, err = p.Shared(r.Context(), u, app); err != nil {
			return nil, err
		}
	}
	link, err := p.Invitation(r.Context(), u, app)
	if err != nil {
		return nil, err
	}
	pl, err := p.placeOf(r.Context(), app)
	if err != nil {
		return nil, err
	}
	panel := &console.SharePanel{}
	if pl.home != nil { // not asked: what it said last is less than a minute old, or it is away
		panel.Opens = pl.home.opens(app, "It")
	}
	if !link.Off {
		panel.Link = &console.SharingLink{App: app, OnList: onList, URL: link.URL, Room: link.Room, Why: link.Why}
	}
	if panel.SharingForms, err = p.sharingForms(r.Context(), s, sharingPath(app)); err != nil {
		return nil, err
	}
	panel.OnList, panel.Find = onList, lookedFor(r)
	if !panel.Most {
		if panel.Suggested, err = p.suggested(r.Context(), u, panel.CanAdd); err != nil {
			return nil, err
		}
	}
	panel.Notice = notice(rw, r, app) // last, as the next page no longer has it
	return panel, nil
}

const maxSuggested = 3

// suggested are those of can who are guests of the author's other apps, the most
// frequent first.
func (p *Publisher) suggested(ctx context.Context, u User, can []console.Guest) (all []console.Guest, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT user_id FROM guests JOIN apps ON apps.name = app
		WHERE owner = $1 AND deleted IS NULL GROUP BY user_id ORDER BY count(*) DESC, user_id`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(can, func(g console.Guest) bool { return g.ID == id }); i >= 0 && len(all) < maxSuggested {
			all = append(all, can[i])
		}
	}
	return all, rows.Err()
}

// sharers are who can open an app, for the button that opens the panel.
func (s *sharing) sharers() *console.Sharers {
	all := &console.Sharers{Everyone: s.Everyone}
	for _, g := range s.Guests {
		all.Guests = append(all.Guests, console.Guest{ID: g.ID, Full: g.full, Name: g.Called()})
	}
	return all
}

func sharingPath(app string) string { return "/apps/" + url.PathEscape(app) + "/sharing" }

// closedWithAll is what the audit log says about an app that adminCloseAll closed.
const closedWithAll = "invited with all"

// adminCloseAll makes every app invite-only that nobody has set, once authors can
// share them (D13). It can be repeated, and lists what it closed before.
func (p *Publisher) adminCloseAll(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	// Not as it comes: the status has to say whether something failed.
	var b strings.Builder
	if err := p.closeAll(ctx, operator, &b); err != nil {
		return fmt.Errorf("%s%w", b.String(), err)
	}
	_, err := io.WriteString(rw, b.String())
	return err
}

// unset is an app from before authors could choose.
type unset struct {
	name, owner string
	former      bool // its author can't publish any more, so an operator has to choose
	gone, set   bool // since it was closed
}

func (p *Publisher) unsetApps(ctx context.Context, query string, args ...any) (all []unset, err error) {
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a unset
		if err := rows.Scan(&a.name, &a.owner, &a.gone, &a.set); err != nil {
			return nil, err
		}
		all = append(all, a)
	}
	return all, rows.Err()
}

// toClose are the apps that are open and that nobody has set.
func (p *Publisher) toClose(ctx context.Context) ([]unset, error) {
	now, err := p.standing(ctx)
	if err != nil {
		return nil, err
	}
	all, err := p.unsetApps(ctx, `SELECT name, owner, false, false FROM apps WHERE deleted IS NULL AND everyone AND NOT access_set ORDER BY name`)
	for i := range all {
		all[i].former = now.Roles[all[i].owner] != access.Creator
	}
	return all, err
}

// closedEarlier are the apps that closeAll closed, also if its answer was lost.
func (p *Publisher) closedEarlier(ctx context.Context) ([]unset, error) {
	return p.unsetApps(ctx, `SELECT name, owner, deleted IS NOT NULL OR created > at, access_set
		FROM apps JOIN (SELECT app, max(time) AS at FROM audit WHERE event = $1 AND detail = $2 GROUP BY app) ON app = name ORDER BY name`, accessChanged, closedWithAll)
}

const closingAll = "access.closing"

func (p *Publisher) closeAll(ctx context.Context, by User, w io.Writer) error {
	open, err := p.toClose(ctx)
	if err != nil {
		return err
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	if open == nil {
		fmt.Fprintln(w, "nothing to close")
	}
	if !slices.ContainsFunc(open, func(a unset) bool { return !a.former }) {
		// It only lists them.
	} else if err := inTx(ctx, p.db, func(tx *sql.Tx) error { // first, as it can fail in the middle
		return p.audit(ctx, tx, by, "", closingAll, "", news(by, "is making every app invite-only that nobody has set"))
	}); err != nil {
		return err
	}
	const waits = ", but that isn't in force yet. It is tried again every few seconds"
	errLeft := errors.New("it isn't as it was")
	closed, failed := map[string]bool{}, false
	for _, a := range open {
		who := called(names[a.owner], a.owner)
		if a.former {
			fmt.Fprintf(w, "%s: SKIPPED, as its author %s can't publish any more. Settle it with `admin access %s everyone` or `invited`\n", a.name, who, a.name)
			continue
		}
		err := p.changeSharing(ctx, by, a.name, func(tx *sql.Tx, s *sharing, rev int64) (string, error) {
			// Not setEveryone, as nobody chose this for the app.
			r, err := tx.ExecContext(ctx, `UPDATE apps SET everyone = false WHERE name = $1 AND deleted IS NULL AND everyone AND NOT access_set`, a.name)
			if err != nil {
				return "", err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return "", errLeft
			}
			return closedWithAll, nil
		})
		if err == nil || errors.Is(err, errNotCopied) {
			closed[a.name] = true
			text := ""
			if err != nil {
				text = waits
			}
			fmt.Fprintf(w, "%s: closed (%s)%s\n", a.name, who, text)
			continue
		}
		var gone, set bool
		why := p.db.QueryRowContext(ctx, `SELECT deleted IS NOT NULL, access_set FROM apps WHERE name = $1`, a.name).Scan(&gone, &set)
		switch {
		case gone:
			fmt.Fprintf(w, "%s: deleted meanwhile\n", a.name)
		case why != nil || !errors.Is(err, errLeft):
			failed = true
			fmt.Fprintf(w, "%s: NOT CLOSED: %v\n", a.name, errors.Join(err, why))
		case set:
			fmt.Fprintf(w, "%s: left as it is, as somebody has set it meanwhile\n", a.name)
		} // or another run has closed it, and it is on the next list
	}

	before, err := p.closedEarlier(ctx) // for undoing it
	if err != nil {
		return fmt.Errorf("what was closed earlier isn't known: %w", err)
	}
	for _, a := range before {
		if closed[a.name] {
			continue
		}
		text := ""
		if a.gone {
			text = ", and deleted since"
		} else if a.set {
			text = ", and set by somebody since"
		} else if s, have, haveErr, err := p.readBoth(ctx, a.name); err != nil || haveErr != nil {
			text = fmt.Sprintf(", but whether that is in force isn't known: %v", errors.Join(err, haveErr))
		} else if d := compareAccess(a.name, s, have); !d.same() {
			text = waits
		}
		fmt.Fprintf(w, "%s: closed earlier (%s)%s\n", a.name, called(names[a.owner], a.owner), text)
	}
	if failed {
		return errors.New("not all of it worked. Run it again")
	}
	return nil
}
