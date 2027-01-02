package publisher

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Roles are kept in OpenFGA (docs/01-roles.md), and so is who is an operator
// (docs/04-new-console.md, D17).

const (
	roleChanged     = "role.changed"     // the audit log's detail is "<user ID> <role>"
	operatorChanged = "operator.changed" // and here "<user ID> on" or off. It is no role
)

// WatchAccess looks for OpenFGA until ctx ends.
func (p *Publisher) WatchAccess(ctx context.Context) { p.access.Run(ctx) }

func (p *Publisher) roleRoutes(mux *http.ServeMux) {
	handle := func(pattern string, f func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			if err := f(context.WithoutCancel(r.Context()), rw, r); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
			}
		})
	}
	handle("GET /users", p.adminUsers)
	handle("POST /role/{user}/{role}", p.adminRole)
	handle("POST /resume/{user}", p.adminResume)
	for _, what := range []string{holdGone, unholdGone, deleteGone, confirmGone} {
		handle("POST /"+what+"/{user}", p.adminGone(what))
	}
	p.sharingRoutes(handle)
	handle("POST /operator/{user}/{on}", p.adminOperator)
	p.inviteRoutes(handle)
	handle("POST /access-init", func(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
		unlock, err := p.roleLock(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		done, err := p.access.Init(ctx)
		if err == nil {
			fmt.Fprintln(rw, done)
		}
		return err
	})
}

// roleLock keeps the order of changes the same in the audit log and in OpenFGA.
func (p *Publisher) roleLock(ctx context.Context) (unlock func(), err error) {
	unlock, err = p.tryLock(ctx, "roles")
	if errors.Is(err, errLocked) {
		return nil, refuse("another change of roles is under way. Try again")
	}
	return unlock, err
}

// setRole returns the role from before and the apps whose links it ended, also
// with an error. The audit log comes first: an attempt too many in it does no
// harm. name is for the notification. Of someone who is paused it changes what
// they get back.
func (p *Publisher) setRole(ctx context.Context, by User, user, name string, role access.Role) (before access.Role, ended []string, err error) {
	if !slices.Contains([]access.Role{access.None, access.Viewer, access.Creator}, role) {
		return "", nil, refuse("the role must be viewer, creator or none")
	}
	if !access.UserID.MatchString(user) {
		return "", nil, refuse("%.70q isn't an ID of the login", user)
	}
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	now, err := p.standing(ctx)
	if err != nil {
		return "", nil, err
	}
	paused, err := pauseOf(ctx, p.db, user)
	if err != nil {
		return "", nil, err
	}
	before = cmp.Or(now.Roles[user], access.None)
	message := news(by, "made %s a %s, was %s", called(name, user), role, before)
	if role == access.None {
		message = news(by, "took the role from %s, was %s", called(name, user), before)
	}
	if paused != nil && message != "" {
		message += ". They are paused, so it counts after that"
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if role == access.None {
			if ended, err = p.endInvitesOf(ctx, tx, by, user); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pauses SET role = $1 WHERE user_id = $2`, role, user); err != nil {
			return err
		}
		return p.audit(ctx, tx, by, "", roleChanged, user+" "+string(role), message)
	}); err != nil {
		return before, nil, err
	}
	if paused != nil {
		return before, ended, nil
	}
	if err := p.access.SetRole(ctx, user, role); err != nil {
		return before, ended, &halfDone{fmt.Sprintf("%s may not have become %s", user, role), ". Run the command again", err}
	}
	return before, ended, nil
}

// setOperator makes someone an operator, or no longer one. The operator's phone
// hears of it in any case, also if it was the command. It is recorded before it
// is written, as a role is.
func (p *Publisher) setOperator(ctx context.Context, by User, user, name string, on bool) error {
	if !access.UserID.MatchString(user) {
		return refuse("%.70q isn't an ID of the login", user)
	}
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	actor := by.Name
	if by != operator {
		actor = called(by.Name, by.ID)
	}
	detail, message := user+" on", fmt.Sprintf("%s made %s an operator", actor, called(name, user))
	if !on {
		detail, message = user+" off", fmt.Sprintf("%s took the operator's rights from %s", actor, called(name, user))
	}
	paused, err := pauseOf(ctx, p.db, user)
	if err != nil {
		return err
	}
	if paused != nil {
		message += ". They are paused, so it counts after that"
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE pauses SET operator = $1 WHERE user_id = $2`, on, user); err != nil {
			return err
		}
		return p.audit(ctx, tx, by, "", operatorChanged, detail, message)
	}); err != nil {
		return err
	}
	if paused != nil { // it is what they get back
		return nil
	}
	if err := p.access.SetOperator(ctx, user, on); err != nil {
		return &halfDone{"whether " + user + " is an operator may not have changed", ". Try again", err}
	}
	return nil
}

func (p *Publisher) adminOperator(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	on := r.PathValue("on") == "on"
	if !on && r.PathValue("on") != "off" {
		return errors.New("say on or off")
	}
	now, err := p.standing(ctx)
	if err != nil {
		return err
	}
	user, name, err := p.findPerson(ctx, r.PathValue("user"), now)
	if err != nil {
		return err
	}
	if err := p.setOperator(ctx, operator, user, name, on); err != nil {
		return err
	}
	say := map[bool]string{true: "an operator", false: "not an operator"}
	fmt.Fprintf(rw, "%s: %s, was %s\n", called(name, user), say[on], say[now.Operators[user]])
	if name == "" {
		fmt.Fprintln(rw, neverVisited)
	}
	if on {
		return p.warnMadeByLink(ctx, rw, user)
	}
	return nil
}

// warnMadeByLink is for whoever gets more rights than a viewer has.
func (p *Publisher) warnMadeByLink(ctx context.Context, w io.Writer, user string) error {
	made, err := p.madeByLink(ctx, user)
	if err != nil {
		return fmt.Errorf("it is changed, but whether the account came from an invite link isn't known: %w", err)
	}
	if made {
		fmt.Fprintln(w, "This account was made through an invite link. TAKE IT OUT OF THE GROUP for such accounts in the login's administration: until then, the registrar's credential can take it over.")
	}
	return nil
}

const neverVisited = "This ID has never visited the console or connected an agent. If you didn't expect that, check that it is right."

// The login's IDs look like this. Whoever chose such a username would otherwise
// get the role of the person with that ID.
var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// findPerson takes an ID or a username. A username only counts if exactly one
// person has it, of those who visited and those whom the login told of. name is
// empty for anyone else.
func (p *Publisher) findPerson(ctx context.Context, who string, now *access.Standing) (id, name string, err error) {
	people, err := p.known(ctx)
	if err != nil {
		return "", "", err
	}
	var named []person
	for _, u := range people {
		if u.id == who {
			return u.id, u.name, nil
		}
		if u.name == who {
			named = append(named, u)
		}
	}
	if now != nil && now.Knows(who) || uuidRE.MatchString(who) {
		return who, "", nil
	}
	switch len(named) {
	case 0:
		return "", "", errors.New("nobody with that name has visited the console or connected an agent. Check it with `admin users`, or give the ID from the login's administration")
	case 1:
		return named[0].id, who, nil
	}
	var ids []string
	for _, u := range named {
		ids = append(ids, u.id)
	}
	return "", "", fmt.Errorf("more than one person has that name. Give the ID: %s", strings.Join(ids, " or "))
}

func (p *Publisher) adminRole(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	role := access.Role(r.PathValue("role"))
	if !slices.Contains([]access.Role{access.None, access.Viewer, access.Creator}, role) {
		return errors.New("the role must be viewer, creator or none")
	}
	now, err := p.standing(ctx)
	if err != nil {
		return err
	}
	user, name, err := p.findPerson(ctx, r.PathValue("user"), now)
	if err != nil {
		return err
	}
	linked, err := p.joinedByOpenLink(ctx, user)
	if err != nil {
		return err
	}
	before, ended, err := p.setRole(ctx, operator, user, name, role)
	// The links end when the change is recorded, also if OpenFGA didn't get it then.
	var half *halfDone
	var said string
	if linked && role != access.Creator && (err == nil || errors.As(err, &half)) {
		said = "The link through which they became a creator has ended too.\n"
	}
	if len(ended) > 0 {
		said += fmt.Sprintf("The invite links of these apps have ended, as they are a guest there: %s\n", strings.Join(ended, " "))
	}
	if err != nil {
		if said != "" { // in the error, as writing it first would make this a success
			err = fmt.Errorf("%w\n%s", err, said)
		}
		return err
	}
	fmt.Fprint(rw, said)
	fmt.Fprintf(rw, "%s: %s, was %s\n", called(name, user), role, before)
	if role == access.Creator {
		if err := p.warnMadeByLink(ctx, rw, user); err != nil {
			return err
		}
	}
	if name == "" {
		fmt.Fprintln(rw, neverVisited)
	}
	if role == access.None {
		if apps, err := p.guestOf(ctx, user); err != nil {
			return fmt.Errorf("the role is changed, but which apps they are a guest of isn't known: %w", err)
		} else if len(apps) > 0 {
			fmt.Fprintf(rw, "They are still a guest of: %s\nThey can't open them now, but could again with a role. To remove them: /publisher admin access <app> remove %s\n", strings.Join(apps, " "), user)
		}
	}
	if before != access.Creator || role == access.Creator {
		return nil
	}
	if role == access.None {
		fmt.Fprintln(rw, "They can't download their apps' data and source any more either. As a viewer they could.")
	}
	apps, err := p.runningApps(ctx, user)
	if err != nil {
		return fmt.Errorf("the role is changed, but which of their apps run isn't known: %w", err)
	}
	if len(apps) > 0 {
		fmt.Fprintf(rw, "Their apps still run: %s\nTo stop one: /publisher admin stop <app>\n", strings.Join(apps, " "))
	}
	return nil
}

func (p *Publisher) runningApps(ctx context.Context, user string) ([]string, error) {
	there, err := p.worker.apps(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := p.db.QueryContext(ctx, `SELECT name, computer IS NOT NULL AND live > 0 AND NOT `+isStopped+` FROM apps WHERE owner = $1 AND deleted IS NULL ORDER BY name`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var apps []string
	for rows.Next() {
		var app string
		var atHome bool // where nobody is asked: it may be away
		if err := rows.Scan(&app, &atHome); err != nil {
			return nil, err
		}
		if atHome || there[app].State == "running" {
			apps = append(apps, app)
		}
	}
	return apps, rows.Err()
}

type person struct {
	id, name  string
	full      string    // first and last name, if we know it
	email     string    // as the login has it, to find them by. It isn't shown to anyone
	firstSeen time.Time // zero if only the login told of them
	apps      int
	invites   int    // how many people they may still invite
	noAgent   bool   // none of theirs has ever got in
	invitedBy string // whose link made them a creator, or nobody's
}

func (p *Publisher) people(ctx context.Context) ([]person, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, users.name, full_name, first_seen, count(apps.name) FILTER (WHERE deleted IS NULL), invites, agent_since IS NULL,
			coalesce((SELECT m.name FROM creator_joins j JOIN creator_links l ON l.id = j.link JOIN users m ON m.id = maker
				WHERE user_id = users.id AND state IN ('recorded', 'done') ORDER BY j.id DESC LIMIT 1), '')
		FROM users LEFT JOIN apps ON owner = id WHERE users.removed IS NULL GROUP BY id ORDER BY users.name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []person
	for rows.Next() {
		var u person
		var seen int64
		if err := rows.Scan(&u.id, &u.name, &u.full, &seen, &u.apps, &u.invites, &u.noAgent, &u.invitedBy); err != nil {
			return nil, err
		}
		u.firstSeen = time.Unix(seen, 0).UTC()
		all = append(all, u)
	}
	return all, rows.Err()
}

func (p *Publisher) adminUsers(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	people, err := p.people(ctx)
	if err != nil {
		return err
	}
	now, askErr := p.standing(ctx)
	if askErr != nil {
		now = &access.Standing{}
	}
	paused, err := pauses(ctx, p.db)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tID\tROLE\tFIRST VISIT\tAPPS\tOPERATOR")
	line := func(name, id, visit string, apps int) {
		role, operates := now.Roles[id], "no"
		if role == "" {
			role = access.None
		}
		if now.Operators[id] {
			operates = "yes"
		}
		if askErr != nil {
			role, operates = "unknown", "unknown"
		}
		if paused[id] != nil {
			role += access.Role(" (paused, " + paused[id].why + ")")
		}
		fmt.Fprintf(w, "%s\t%.70s\t%s\t%s\t%d\t%s\n", name, id, role, visit, apps, operates)
	}
	for _, u := range people {
		line(u.name, u.id, u.firstSeen.Format(time.DateOnly), u.apps)
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	for _, id := range neverHere(people, now) {
		line(cmp.Or(names[id], "-"), id, "never", 0)
	}
	w.Flush()
	if askErr != nil {
		fmt.Fprintln(rw, "error:", askErr)
	}
	return nil
}

// neverHere lists the IDs that have a role, or are an operator's, without a visit.
func neverHere(people []person, now *access.Standing) (ids []string) {
	for id := range now.Roles {
		ids = append(ids, id)
	}
	for id := range now.Operators {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return slices.DeleteFunc(slices.Compact(ids), func(id string) bool {
		return slices.ContainsFunc(people, func(u person) bool { return u.id == id })
	})
}

// firstVisit is what the operator is told about someone new, with what they need
// to give them a role.
func (p *Publisher) firstVisit(ctx context.Context, u User) string {
	text := u.Name + " signed in for the first time"
	roles, err := p.access.Roles(ctx)
	switch {
	case err != nil:
		p.log.Warn("looking up a role", "user", u.ID, "err", err)
		return fmt.Sprintf("%s. ID %s, role unknown", text, u.ID)
	case roles[u.ID] == "":
		return fmt.Sprintf("%s. No role yet: /publisher admin role %s viewer", text, u.ID)
	}
	return fmt.Sprintf("%s, as a %s. ID %s", text, roles[u.ID], u.ID)
}
