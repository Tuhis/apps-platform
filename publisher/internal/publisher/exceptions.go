package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// The operator can give one app, or one person's apps together, other limits
// than the worker's defaults. The record holds them, so they last through
// deployments, rollbacks and a rebuild.

// allowance is one limit as the command names it, with its column.
type allowance struct{ name, column, unit string }

var (
	appAllowances  = []allowance{{"memory", "memory_mb", "MB"}, {"cpu", "milli_cpu", "thousandths of a core"}, {"data", "data_mb", "MB"}}
	userAllowances = []allowance{{"memory", "memory_mb", "MB"}, {"disk", "disk_mb", "MB"}}
)

// of finds the limit in l, which is a *Limits or an *OwnerLimits.
func (a allowance) of(l any) *int64 {
	switch l := l.(type) {
	case *Limits:
		return map[string]*int64{"memory": &l.MemoryMB, "cpu": &l.MilliCPU, "data": &l.DataMB}[a.name]
	case *OwnerLimits:
		return map[string]*int64{"memory": &l.MemoryMB, "disk": &l.DiskMB}[a.name]
	}
	panic("no limits")
}

// apply changes l as the arguments of the command say: "default", or some of
// name=number.
func apply(set []string, known []allowance, l any) error {
	if len(set) == 1 && set[0] == "default" {
		for _, a := range known {
			*a.of(l) = 0
		}
		return nil
	}
	seen := map[string]bool{}
	for _, s := range set {
		name, value, _ := strings.Cut(s, "=")
		i := slices.IndexFunc(known, func(a allowance) bool { return a.name == name })
		n, err := strconv.ParseInt(value, 10, 64)
		if i < 0 || err != nil || n < 1 || n > maxLimit || seen[name] {
			return refuse("%q isn't a limit. Give each once, as a whole number without a unit: %s, or only \"default\"", s, names(known))
		}
		seen[name] = true
		*known[i].of(l) = n
	}
	return nil
}

func names(known []allowance) string {
	var all []string
	for _, a := range known {
		all = append(all, a.name+"=<"+a.unit+">")
	}
	return strings.Join(all, " ")
}

func (p *Publisher) adminLimits(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, name := p.appLimits, q.Get("app")
	if q.Has("user") {
		f, name = p.userLimits, q.Get("user")
	}
	var b strings.Builder
	// It goes on if the caller leaves, or the record could stay behind.
	if err := f(context.WithoutCancel(r.Context()), &b, name, q["set"]); err != nil {
		text := err.Error()
		if told := (*userError)(nil); errors.As(err, &told) && told.output != "" {
			text = told.text + ": " + told.output
		}
		http.Error(rw, text, http.StatusBadRequest)
		return
	}
	io.WriteString(rw, b.String())
}

// reportForLimits fails if the worker has no report, as it couldn't take a
// change either.
func (p *Publisher) reportForLimits(ctx context.Context) error {
	use, err := p.worker.usage(ctx)
	refused := (*workerError)(nil)
	switch {
	case errors.As(err, &refused):
		return &userError{text: "nothing is changed, as the worker has no report now", output: refused.text}
	case err != nil:
		return &halfDone{text: "nothing is changed, as the worker doesn't answer", err: err}
	case use == nil:
		return refuse("nothing is changed, as the worker is too old to change limits")
	}
	return nil
}

// notThere says that the worker hasn't got the app yet, and so couldn't check
// what it was told.
const notThere = "The worker has nothing to apply this to yet. It gets it, and checks it, with the next deployment.\n"

// setAppLimits changes what one app may use. set is as in the command. waits
// says that the worker has nothing to apply it to yet.
func (p *Publisher) setAppLimits(ctx context.Context, by User, app string, set []string) (waits bool, err error) {
	if err := p.reportForLimits(ctx); err != nil {
		return false, err
	}
	if !appRE.MatchString(app) {
		return false, refuse("there is no app called %q", app)
	}
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := p.noLimitsHere(ctx, app); err != nil {
		return false, err
	}
	record, err := p.orders(ctx, app)
	if err != nil {
		return false, err
	}
	o, ok := record[app]
	if !ok {
		return false, refuse("there is no app called %q", app)
	}
	if err := apply(set, appAllowances, &o.Limits); err != nil {
		return false, err
	}
	// The worker first: what it refuses must not be in the record, or every
	// deployment would be refused too.
	if err := p.worker.setLimits(ctx, app, o); isStatus(err, http.StatusNotFound) {
		waits = true
	} else if err != nil {
		return false, notChanged(err)
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET memory_mb = nullif($1::bigint, 0), milli_cpu = nullif($2::bigint, 0), data_mb = nullif($3::bigint, 0) WHERE name = $4`,
			o.Limits.MemoryMB, o.Limits.MilliCPU, o.Limits.DataMB, app); err != nil {
			return err
		}
		return p.audit(ctx, tx, by, app, "limits.changed", strings.Join(set, " "), news(by, "changed the limits of %s: %s", app, strings.Join(set, " ")))
	}); err != nil {
		return false, fmt.Errorf("the record isn't changed, and the worker will be told the old limits again: %w", err)
	}
	return waits, nil
}

// noLimitsHere refuses for an app at home.
func (p *Publisher) noLimitsHere(ctx context.Context, app string) error {
	pl, err := p.placeOf(ctx, app)
	if err == nil && pl.home != nil {
		err = refuse("%s runs on its author's own computer, where the limits are set", app)
	}
	return err
}

// appLimits shows an app's limits, after changing them if there is something to
// set.
func (p *Publisher) appLimits(ctx context.Context, w io.Writer, app string, set []string) error {
	if len(set) > 0 {
		if waits, err := p.setAppLimits(ctx, operator, app, set); err != nil {
			return err
		} else if waits {
			fmt.Fprint(w, notThere)
		}
	}
	if !appRE.MatchString(app) {
		return refuse("there is no app called %q", app)
	}
	if err := p.noLimitsHere(ctx, app); err != nil {
		return err
	}
	record, err := p.orders(ctx, app)
	if err != nil {
		return err
	}
	o, ok := record[app]
	if !ok {
		return refuse("there is no app called %q", app)
	}
	use := p.usage(ctx)
	var inForce Limits
	a := use.Apps[app]
	if a != nil {
		inForce = a.Limits
	}
	show(w, app, appAllowances, &o.Limits, &inForce)
	noReport(w, use)
	if a != nil {
		fmt.Fprintf(w, "It uses %s MB of memory (at most %s in the last hour), %s and %s MB of data.\n", inMB(a.Memory), inMB(a.MemoryPeak), cores(a.MilliCPU), inMB(a.Data))
	}
	return nil
}

func noReport(w io.Writer, use *usage) {
	if use.Why != "" {
		fmt.Fprintf(w, "The worker can't say what is in force: %s\n", use.Why)
	}
}

func notChanged(err error) error {
	if refused := (*workerError)(nil); errors.As(err, &refused) && refused.status >= 500 {
		// It answers the same whether it failed before or after saving.
		return &userError{text: "the record isn't changed, as the worker failed. It may have the new limits for a moment, and is told the old ones again", output: refused.text}
	} else if refused != nil {
		return &userError{text: "nothing is changed, as the worker refused", output: refused.text}
	}
	return &halfDone{text: "the record isn't changed, as the worker didn't answer", err: err}
}

// setUserLimits is the same for what the apps of the person with this ID may
// use together.
func (p *Publisher) setUserLimits(ctx context.Context, by User, id string, set []string) (waits bool, err error) {
	if err := p.reportForLimits(ctx); err != nil {
		return false, err
	}
	// All of them are written, so two changes at a time would undo each other.
	unlock, err := p.tryLock(ctx, "limits "+id)
	if errors.Is(err, errLocked) {
		return false, refuse("another change of their limits is under way. Try again")
	} else if err != nil {
		return false, err
	}
	defer unlock()
	u, _, l, err := p.limitsOf(ctx, id)
	if err != nil {
		return false, err
	}
	apps, err := p.appsOf(ctx, u)
	if err != nil {
		return false, err
	}
	if err := apply(set, userAllowances, &l); err != nil {
		return false, err
	}
	// Until the record has it too, or the leader would tell the worker what
	// the record says, by any of these apps.
	for _, app := range apps {
		unlock, err := p.lock(ctx, app)
		if err != nil {
			return false, err
		}
		defer unlock()
	}
	sent := false
	for _, app := range apps { // one that is there carries it
		if sent, err = p.sendOwnerLimits(ctx, app, l); err != nil {
			return false, err
		} else if sent {
			break
		}
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET memory_mb = nullif($1::bigint, 0), disk_mb = nullif($2::bigint, 0) WHERE id = $3`, l.MemoryMB, l.DiskMB, u.ID); err != nil {
			return err
		}
		return p.audit(ctx, tx, by, "", "limits.changed", u.ID+": "+strings.Join(set, " "), news(by, "changed the limits of %s: %s", called(u.Name, u.ID), strings.Join(set, " ")))
	}); err != nil {
		return false, fmt.Errorf("the record isn't changed, and the worker will be told the old limits again: %w", err)
	}
	return !sent, nil
}

// userLimits shows them, as appLimits does.
func (p *Publisher) userLimits(ctx context.Context, w io.Writer, who string, set []string) error {
	id, _, err := p.findPerson(ctx, who, nil)
	if err != nil {
		return err
	}
	if len(set) > 0 {
		if waits, err := p.setUserLimits(ctx, operator, id, set); err != nil {
			return err
		} else if waits {
			fmt.Fprint(w, notThere)
		}
	}
	u, number, l, err := p.limitsOf(ctx, id)
	if err != nil {
		return err
	}
	use := p.usage(ctx)
	var inForce OwnerLimits
	o := use.Owners[number]
	if o != nil {
		inForce = o.Limits
	}
	show(w, "all apps of "+u.Name, userAllowances, &l, &inForce)
	noReport(w, use)
	if o != nil {
		fmt.Fprintf(w, "They use %s MB of memory and %s MB of disk space.\n", inMB(o.Memory), inMB(o.Disk))
	}
	return nil
}

// sendOwnerLimits needs the app's lock.
func (p *Publisher) sendOwnerLimits(ctx context.Context, app string, l OwnerLimits) (sent bool, err error) {
	record, err := p.orders(ctx, app)
	if err != nil {
		return false, err
	}
	o, ok := record[app]
	if !ok {
		return false, nil // deleted just now
	}
	o.OwnerLimits = l
	if err := p.worker.setLimits(ctx, app, o); isStatus(err, http.StatusNotFound) {
		return false, nil
	} else if err != nil {
		return false, notChanged(err)
	}
	return true, nil
}

// limitsOf takes an ID, never a name.
func (p *Publisher) limitsOf(ctx context.Context, id string) (u User, number int64, l OwnerLimits, err error) {
	err = p.db.QueryRowContext(ctx, `SELECT id, name, number, coalesce(memory_mb, 0), coalesce(disk_mb, 0) FROM users WHERE id = $1`, id).Scan(&u.ID, &u.Name, &number, &l.MemoryMB, &l.DiskMB)
	if errors.Is(err, sql.ErrNoRows) {
		err = refuse("nobody with the ID %s has signed in", id)
	}
	return u, number, l, err
}

// appsOf are their apps in the cloud, which alone has limits for a person.
func (p *Publisher) appsOf(ctx context.Context, u User) (all []string, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name FROM apps WHERE owner = $1 AND deleted IS NULL AND computer IS NULL ORDER BY name`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, err
		}
		all = append(all, app)
	}
	return all, rows.Err()
}

func show(w io.Writer, what string, known []allowance, set, inForce any) {
	fmt.Fprintf(w, "Limits of %s:\n", what)
	for _, a := range known {
		text := "the default"
		if n := *a.of(set); n != 0 {
			text = fmt.Sprintf("%d %s", n, a.unit)
			if now := *a.of(inForce); now != 0 && now != n {
				text += fmt.Sprintf(" (the worker still has %d)", now)
			}
		} else if n := *a.of(inForce); n != 0 {
			text = fmt.Sprintf("%d %s, the default", n, a.unit)
		}
		fmt.Fprintf(w, "  %s: %s\n", a.name, text)
	}
}
