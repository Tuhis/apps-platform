package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Roles are kept in OpenFGA (docs/01-roles.md). Only the operator's commands
// here change them, and those can't be reached from outside the pod.

var errNoOpenFGA = errors.New("OpenFGA isn't configured: OPENFGA_URL and OPENFGA_KEY_FILE")

const roleChanged = "role.changed" // the audit log's detail is "<user ID> <role>"

// WatchAccess looks for OpenFGA until ctx ends, if there is one.
func (p *Publisher) WatchAccess(ctx context.Context) {
	if p.access != nil {
		p.access.Run(ctx)
	}
}

func (p *Publisher) roleRoutes(mux *http.ServeMux) {
	handle := func(pattern string, f func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			err := errNoOpenFGA
			if p.access != nil {
				err = f(context.WithoutCancel(r.Context()), rw, r)
			}
			if err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
			}
		})
	}
	handle("GET /users", p.adminUsers)
	handle("POST /role/{user}/{role}", p.adminRole)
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
	handle("POST /access-start", p.adminAccessStart)
}

// roleLock keeps the order of changes the same in the audit log and in OpenFGA.
func (p *Publisher) roleLock(ctx context.Context) (unlock func(), err error) {
	unlock, err = p.tryLock(ctx, "roles")
	if errors.Is(err, errLocked) {
		return nil, errors.New("another change of roles is under way. Try again")
	}
	return unlock, err
}

// setRole needs roleLock. The audit log comes first: an attempt too many in it
// does no harm.
func (p *Publisher) setRole(ctx context.Context, user string, role access.Role) error {
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		return p.audit(ctx, tx, operator, "", roleChanged, user+" "+string(role), "")
	}); err != nil {
		return err
	}
	if err := p.access.SetRole(ctx, user, role); err != nil {
		return fmt.Errorf("%s may not have become %s. Run the command again: %w", user, role, err)
	}
	return nil
}

func (p *Publisher) adminRole(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	user, role := r.PathValue("user"), access.Role(r.PathValue("role"))
	if !access.UserID.MatchString(user) {
		return errors.New("that isn't a user's ID. `admin users` shows them, and so does the login's administration")
	}
	if !slices.Contains([]access.Role{access.None, access.Viewer, access.Creator}, role) {
		return errors.New("the role must be viewer, creator or none")
	}
	who := user
	var name string
	switch err := p.db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = $1`, user).Scan(&name); {
	case err == nil:
		who = fmt.Sprintf("%s (%s)", name, user)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return err
	}
	before := roles[user]
	if before == "" {
		before = access.None
	}
	if err := p.setRole(ctx, user, role); err != nil {
		return err
	}
	fmt.Fprintf(rw, "%s: %s, was %s\n", who, role, before)
	if name == "" {
		fmt.Fprintln(rw, "This ID has never visited the console or connected an agent. If you didn't expect that, check that it is right.")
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
	rows, err := p.db.QueryContext(ctx, `SELECT name FROM apps WHERE owner = $1 AND deleted IS NULL ORDER BY name`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var apps []string
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, err
		}
		if there[app].State == "running" {
			apps = append(apps, app)
		}
	}
	return apps, rows.Err()
}

type person struct {
	id, name  string
	firstSeen time.Time
	apps      int  // now
	created   bool // ever
}

func (p *Publisher) people(ctx context.Context) ([]person, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, users.name, first_seen, count(apps.name) FILTER (WHERE deleted IS NULL), count(apps.name) > 0
		FROM users LEFT JOIN apps ON owner = id GROUP BY id ORDER BY users.name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []person
	for rows.Next() {
		var u person
		var seen int64
		if err := rows.Scan(&u.id, &u.name, &seen, &u.apps, &u.created); err != nil {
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
	roles, rolesErr := p.access.Roles(ctx)
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tID\tROLE\tFIRST VISIT\tAPPS")
	for _, u := range people {
		role := roles[u.id]
		switch {
		case rolesErr != nil:
			role = "unknown"
		case role == "":
			role = access.None
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\n", u.name, u.id, role, u.firstSeen.Format(time.DateOnly), u.apps)
		delete(roles, u.id)
	}
	var others []string
	for id := range roles {
		others = append(others, id)
	}
	slices.Sort(others)
	for _, id := range others {
		fmt.Fprintf(w, "-\t%.70s\t%s\tnever\t0\n", id, roles[id])
	}
	w.Flush()
	if rolesErr != nil {
		fmt.Fprintln(rw, "error:", rolesErr)
	}
	return nil
}

// adminAccessStart gives everyone in the record a first role: creator to those
// who ever created an app, viewer to the others. It leaves alone whoever has a
// role, or lost it by the operator's hand.
func (p *Publisher) adminAccessStart(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	if p.cfg.Enforce {
		return errors.New("roles are enforced already, so this could give someone what they shouldn't have. Use `admin role`")
	}
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	people, err := p.people(ctx)
	if err != nil {
		return err
	}
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return err
	}
	for _, u := range people {
		say := func(what string) { fmt.Fprintf(rw, "%s (%s): %s\n", u.name, u.id, what) }
		last, err := p.lastRole(ctx, u.id)
		if err != nil {
			return err
		}
		if role, ok := roles[u.id]; ok {
			if last != "" && last != role {
				say(fmt.Sprintf("still %s, though you decided %s. Run `admin role` again", role, last))
			} else {
				say(string(role) + " already")
			}
			continue
		}
		role := last // recorded, but the write to OpenFGA failed
		switch {
		case last == access.None:
			say("left without a role, as you decided")
			continue
		case last != "":
		case u.created:
			role = access.Creator
		default:
			role = access.Viewer
		}
		if err := p.setRole(ctx, u.id, role); err != nil {
			return err
		}
		say("now " + string(role))
	}
	return nil
}

// lastRole is what the audit log says someone was given last, or "".
func (p *Publisher) lastRole(ctx context.Context, user string) (access.Role, error) {
	var role access.Role
	err := p.db.QueryRowContext(ctx, `SELECT split_part(detail, ' ', 2) FROM audit WHERE user_id = $1 AND event = $2 AND split_part(detail, ' ', 1) = $3 ORDER BY id DESC LIMIT 1`,
		operator.ID, roleChanged, user).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return role, err
}

// firstVisit is what the operator is told about someone new, with what they need
// to give them a role.
func (p *Publisher) firstVisit(ctx context.Context, u User) string {
	text := u.Name + " signed in for the first time"
	if p.access == nil {
		return text
	}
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
