package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Roles are kept in OpenFGA (docs/01-roles.md). Only the operator's commands
// here change them, and those can't be reached from outside the pod.

const roleChanged = "role.changed" // the audit log's detail is "<user ID> <role>"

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
	p.sharingRoutes(handle)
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

// The login's IDs look like this. Whoever chose such a username would otherwise
// get the role of the person with that ID.
var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// findPerson takes an ID or a username. A username only counts if exactly one
// person in the record has it. name is empty for someone who never visited.
func (p *Publisher) findPerson(ctx context.Context, who string, roles map[string]access.Role) (id, name string, err error) {
	people, err := p.people(ctx)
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
	if _, ok := roles[who]; ok || uuidRE.MatchString(who) {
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
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	roles, err := p.access.Roles(ctx)
	if err != nil {
		return err
	}
	user, name, err := p.findPerson(ctx, r.PathValue("user"), roles)
	if err != nil {
		return err
	}
	who := user
	if name != "" {
		who = fmt.Sprintf("%s (%s)", name, user)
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
	apps      int
}

func (p *Publisher) people(ctx context.Context) ([]person, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, users.name, first_seen, count(apps.name) FILTER (WHERE deleted IS NULL)
		FROM users LEFT JOIN apps ON owner = id GROUP BY id ORDER BY users.name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []person
	for rows.Next() {
		var u person
		var seen int64
		if err := rows.Scan(&u.id, &u.name, &seen, &u.apps); err != nil {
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
