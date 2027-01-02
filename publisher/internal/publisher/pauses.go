package publisher

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Whoever is disabled in the login is paused here: they keep everything, and can
// use none of it (docs/21-people-from-the-login.md, D5). OpenFGA loses their roles,
// so that every way in closes at once, and this database remembers them. Their
// apps are shut down by stopAndStart.

const (
	personPaused  = "person.paused"  // the audit log's detail is "<user ID> <why>"
	personResumed = "person.resumed" // and here "<user ID>"

	// ownerPaused and isStopped are conditions on a row of apps.
	ownerPaused = `apps.owner IN (SELECT user_id FROM pauses)`
	isStopped   = `(stopped OR ` + ownerPaused + `)`

	// An older answer pauses nobody, and ends no pause.
	freshAnswer = 20 * time.Minute
)

// theLogin is who pauses people, in the audit log.
var theLogin = User{ID: "login", Name: "the login"}

// Why someone is paused.
const (
	whyDisabled = "disabled"
	whyGone     = "gone"
)

// pausedPerson is what someone gets back.
type pausedPerson struct {
	since    time.Time
	why      string
	gone     time.Time // since when. The next ones are only for who is: see gone.go
	reminded time.Time // zero for not yet
	held     bool
	atOnce   bool
	unsure   bool        // only set by pausedOrUnsure, and then since is zero if they aren't paused
	role     access.Role // none for none
	operator bool
}

const pauseColumns = `since, role, operator, why, gone, reminded, held, at_once`

func scanPause(row interface{ Scan(...any) error }, before ...any) (*pausedPerson, error) {
	one := &pausedPerson{}
	var since, gone, reminded int64
	if err := row.Scan(append(before, &since, &one.role, &one.operator, &one.why, &gone, &reminded, &one.held, &one.atOnce)...); err != nil {
		return nil, err
	}
	one.since, one.gone = time.Unix(since, 0), time.Unix(gone, 0)
	if reminded > 0 {
		one.reminded = time.Unix(reminded, 0)
	}
	return one, nil
}

// pauses are everyone who is paused, by their ID.
func pauses(ctx context.Context, q rowsQuerier) (map[string]*pausedPerson, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id, `+pauseColumns+` FROM pauses`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]*pausedPerson{}
	for rows.Next() {
		var id string
		one, err := scanPause(rows, &id)
		if err != nil {
			return nil, err
		}
		all[id] = one
	}
	return all, rows.Err()
}

// pausedOrUnsure also has who seems to be gone, and the operator is asked about.
func (p *Publisher) pausedOrUnsure(ctx context.Context) (map[string]*pausedPerson, error) {
	all, err := pauses(ctx, p.db)
	if err != nil || !p.cfg.PeopleFromLogin {
		return all, err
	}
	rows, err := p.db.QueryContext(ctx, `SELECT user_id FROM login_people WHERE asked AND NOT confirmed AND missing > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if one := all[id]; one == nil {
			all[id] = &pausedPerson{unsure: true}
		} else if one.why != whyGone {
			one.unsure = true
		}
	}
	return all, rows.Err()
}

// withPauses is what people have, as if nobody were paused.
func withPauses(now *access.Standing, paused map[string]*pausedPerson) *access.Standing {
	all := &access.Standing{Roles: maps.Clone(now.Roles), Operators: maps.Clone(now.Operators)}
	for id, one := range paused {
		delete(all.Roles, id)
		delete(all.Operators, id)
		if one.role != access.None {
			all.Roles[id] = one.role
		}
		if one.operator {
			all.Operators[id] = true
		}
	}
	return all
}

// standing is what people have, and what those who are paused get back. Nobody
// gets in by it: only OpenFGA decides that.
func (p *Publisher) standing(ctx context.Context) (*access.Standing, error) {
	now, err := p.access.Standing(ctx)
	if err != nil {
		return nil, err
	}
	paused, err := pauses(ctx, p.db)
	if err != nil {
		return nil, err
	}
	return withPauses(now, paused), nil
}

// keepPauses does what the login's last answer says, and finishes what was left
// unfinished. It can be cut off anywhere.
func (p *Publisher) keepPauses(ctx context.Context) error {
	rows, err := p.db.QueryContext(ctx, `SELECT user_id, `+goneOrNot+`, coalesce(pauses.why, '') FROM login_people LEFT JOIN pauses USING (user_id)
		WHERE `+goneOrNot+` <> coalesce(pauses.why, '') AND (SELECT answered FROM login_state) > $1 ORDER BY user_id`, time.Now().Add(-freshAnswer).Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct{ id, to, was string }
	var changes []change
	var gone []string
	for rows.Next() {
		var c change
		if err := rows.Scan(&c.id, &c.to, &c.was); err != nil {
			return err
		}
		switch c.to {
		case whyGone:
			gone = append(gone, c.id)
		case "", whyDisabled:
			changes = append(changes, c)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failed error
	for _, c := range changes {
		if c.to == "" {
			err = p.resumePerson(ctx, theLogin, c.id)
		} else {
			err = p.pausePerson(ctx, c.id, whyDisabled)
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", c.id, err))
		}
	}
	failed = errors.Join(failed, p.pauseGone(ctx, gone))
	failed = errors.Join(failed, p.enforcePauses(ctx))
	if len(changes)+len(gone) > 0 && ctx.Err() == nil { // not only within half a minute
		failed = errors.Join(failed, p.check(ctx))
	}
	return errors.Join(failed, p.keepGone(ctx))
}

// enforcePauses takes from everyone who is paused what OpenFGA still has of them,
// or has again.
func (p *Publisher) enforcePauses(ctx context.Context) error {
	has := func() (ids []string, err error) {
		paused, err := pauses(ctx, p.db)
		if err != nil || len(paused) == 0 {
			return nil, err
		}
		now, err := p.access.Standing(ctx)
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(slices.Sorted(maps.Keys(paused)), func(id string) bool { return !now.Knows(id) }), nil
	}
	if ids, err := has(); err != nil || ids == nil {
		return err
	}
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ids, err := has() // one may just have ended
	for _, id := range ids {
		err = errors.Join(err, p.access.SetStanding(ctx, id, access.None, false))
	}
	return err
}

// pausePerson remembers what someone has, and takes it out of OpenFGA. In this
// order: if the second fails, enforcePauses does it. Of someone who is paused
// already it changes why.
func (p *Publisher) pausePerson(ctx context.Context, id, why string) error {
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	now, err := p.access.Standing(ctx)
	if err != nil {
		return err
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO pauses (user_id, since, role, operator, why, gone) VALUES ($1, $2::bigint, $3, $4, $5::text, CASE WHEN $5 = 'gone' THEN $2 ELSE 0 END)
			ON CONFLICT (user_id) DO UPDATE SET why = excluded.why, gone = excluded.gone, reminded = 0, held = false, at_once = false WHERE pauses.why <> excluded.why`,
			id, time.Now().Unix(), cmp.Or(now.Roles[id], access.None), now.Operators[id], why)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil
		}
		if why == whyGone {
			with, err := withTheirApps(ctx, tx, id)
			if err != nil {
				return err
			}
			return p.audit(ctx, tx, theLogin, "", personGone, id, fmt.Sprintf("%s has no account in the login any more, so they can use nothing here. On %s they are deleted%s. To stop that: /publisher admin hold %s",
				called(names[id], id), time.Now().Add(keptFor).UTC().Format(time.DateOnly), with, id))
		}
		apps, err := appsOf(ctx, tx, id)
		if err != nil {
			return err
		}
		message := fmt.Sprintf("%s is disabled in the login, so they can use nothing here", called(names[id], id))
		if apps > 0 {
			message += fmt.Sprintf(", and their %s shut down", counted(apps, "app is", "apps are"))
		}
		return p.audit(ctx, tx, theLogin, "", personPaused, id+" "+why, message+". Nothing is deleted")
	}); err != nil {
		return err
	}
	return p.access.SetStanding(ctx, id, access.None, false)
}

// resumePerson gives someone back what they had. In this order: if the second
// fails, all of it is done again.
func (p *Publisher) resumePerson(ctx context.Context, by User, id string) error {
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	had, err := pauseOf(ctx, p.db, id)
	if err != nil || had == nil {
		return err
	}
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	if err := p.access.SetStanding(ctx, id, had.role, had.operator); err != nil {
		return err
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pauses WHERE user_id = $1`, id); err != nil {
			return err
		}
		has := "no role"
		if had.role != access.None {
			has = "the role " + string(had.role)
		}
		if had.operator {
			has += ", and is an operator"
		}
		message := fmt.Sprintf("%s is enabled in the login again, and has here what they had: %s", called(names[id], id), has)
		if by != theLogin {
			message = news(by, "ended the pause of %s", called(names[id], id))
		}
		return p.audit(ctx, tx, by, "", personResumed, id, message)
	})
}

// pauseOf is nil for someone who isn't paused.
func pauseOf(ctx context.Context, q querier, id string) (*pausedPerson, error) {
	one, err := scanPause(q.QueryRowContext(ctx, `SELECT `+pauseColumns+` FROM pauses WHERE user_id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return one, err
}

func appsOf(ctx context.Context, q querier, id string) (n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT count(*) FROM apps WHERE owner = $1 AND deleted IS NULL`, id).Scan(&n)
	return n, err
}

// adminResume is for who was paused when the login still told about people.
func (p *Publisher) adminResume(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	if p.cfg.PeopleFromLogin {
		return refuse("they are paused because the login says so. Enable them there, and the pause ends within a few minutes")
	}
	now, err := p.standing(ctx)
	if err != nil {
		return err
	}
	id, name, err := p.findPerson(ctx, r.PathValue("user"), now)
	if err != nil {
		return err
	}
	if had, err := pauseOf(ctx, p.db, id); err != nil {
		return err
	} else if had == nil {
		return refuse("%s isn't paused", called(name, id))
	}
	if err := p.resumePerson(ctx, operator, id); err != nil {
		return err
	}
	fmt.Fprintf(rw, "%s isn't paused any more. Their apps start within half a minute\n", called(name, id))
	return nil
}
