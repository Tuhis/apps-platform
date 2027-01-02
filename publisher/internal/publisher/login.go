package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

// What the login says about the people who have a role here
// (docs/21-people-from-the-login.md). The registrar asks it, and this keeps a
// copy, apart from the record of who has visited.

const (
	askLoginEvery = 5 * time.Minute
	// Between two questions if one failed or somebody waits for the answer.
	askLoginAgain = time.Minute
)

// FollowLogin keeps the copy up to date, until ctx ends.
func (p *Publisher) FollowLogin(ctx context.Context) {
	if !p.cfg.PeopleFromLogin {
		return
	}
	// The age of an answer counts from when this was first switched on.
	if _, err := p.db.ExecContext(ctx, `UPDATE login_state SET since = $1 WHERE since = 0`, time.Now().Unix()); err != nil && ctx.Err() == nil {
		p.log.Warn("asking the login about people", "err", err)
	}
	var next time.Time
	for {
		if !time.Now().Before(next) {
			wait := p.askLoginEvery
			if err := p.askLogin(ctx); err != nil && ctx.Err() == nil {
				p.log.Warn("asking the login about people", "err", err)
				wait = min(wait, askLoginAgain)
			}
			next = time.Now().Add(wait)
		}
		if err := p.keepPauses(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("pausing people as the login says", "err", err)
		}
		if !pause(ctx, min(p.accessEvery, p.askLoginEvery)) {
			return
		}
	}
}

// askLogin asks about everyone who has something here, and replaces the copy.
func (p *Publisher) askLogin(ctx context.Context) error {
	unlock, err := p.tryLock(ctx, "login")
	if err != nil {
		return err
	}
	defer unlock()
	return p.askLoginLocked(ctx, true)
}

// askLoginLocked needs the lock, so that an answer never replaces a newer one. Who
// is missing only counts in the answers that come at their time.
func (p *Publisher) askLoginLocked(ctx context.Context, counts bool) error {
	if _, err := p.db.ExecContext(ctx, `UPDATE login_state SET tried = $1`, time.Now().Unix()); err != nil {
		return err
	}
	now, err := p.access.Standing(ctx)
	if err != nil {
		return err
	}
	all, err := p.answerAbout(ctx, now)
	if err != nil {
		return err
	}
	if len(all) > 0 && !slices.ContainsFunc(all, func(a registrar.Person) bool { return a.There }) {
		return fmt.Errorf("the login says that it has none of %d people, which counts for nothing", len(all))
	}
	return p.copyPeople(ctx, all, counts)
}

// answerAbout returns the login's answer about everyone with a role or an app,
// and everyone who is paused, or an error.
func (p *Publisher) answerAbout(ctx context.Context, now *access.Standing) (all []registrar.Person, err error) {
	either := map[string]bool{}
	for id := range now.Roles {
		either[id] = true
	}
	for id := range now.Operators {
		either[id] = true
	}
	rows, err := p.db.QueryContext(ctx, `SELECT user_id FROM pauses UNION SELECT owner FROM apps WHERE deleted IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if access.UserID.MatchString(id) { // or the registrar takes no order
			either[id] = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(either)), registrar.MostPeople) {
		some, err := p.registrar.People(ctx, ids)
		if err != nil {
			return nil, err
		}
		all = append(all, some...)
	}
	return all, nil
}

// copyPeople replaces the copy by a whole answer. Of someone whom the login
// doesn't know, what it said before stays.
func (p *Publisher) copyPeople(ctx context.Context, all []registrar.Person, counts bool) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		ids := make([]string, 0, len(all))
		for _, a := range all {
			ids = append(ids, a.ID)
			if !a.There {
				if !counts {
					continue
				}
				now := time.Now().Unix()
				if _, err := tx.ExecContext(ctx, `INSERT INTO login_people (user_id, name, full_name, email, checked, enabled, missing, missing_since) VALUES ($1, '', '', '', false, true, 1, $2::bigint)
					ON CONFLICT (user_id) DO UPDATE SET missing = login_people.missing + 1, missing_since = CASE WHEN login_people.missing = 0 THEN $2 ELSE login_people.missing_since END`, a.ID, now); err != nil {
					return err
				}
				continue
			}
			name, full := loginNames(a)
			if _, err := tx.ExecContext(ctx, `INSERT INTO login_people (user_id, name, full_name, email, checked, enabled) VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (user_id) DO UPDATE SET name = excluded.name, full_name = excluded.full_name, email = excluded.email, checked = excluded.checked, enabled = excluded.enabled,
					missing = 0, missing_since = 0, asked = false, confirmed = false`,
				a.ID, name, full, address(a.Email), a.Checked, a.Enabled); err != nil {
				return err
			}
			// Only who has been here: a first visit is noted when it happens.
			if _, err := tx.ExecContext(ctx, `UPDATE users SET name = $1, full_name = $2 WHERE id = $3 AND (name, full_name) <> ($1, $2)`, name, full, a.ID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_people WHERE NOT user_id = ANY($1)`, ids); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE login_state SET answered = $1`, time.Now().Unix())
		return err
	})
}

// loginNames are what the proxy's headers would give for the same person.
func loginNames(a registrar.Person) (name, full string) {
	if name = oneName([]string{a.Username}); name == "" {
		name = noName
	}
	return name, strings.TrimSpace(oneName([]string{a.First}) + " " + oneName([]string{a.Last}))
}

// address is one to compare others with, or empty if it can't be one.
func address(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 320 || !strings.Contains(s, "@") || s != oneWord(s) {
		return ""
	}
	return strings.ToLower(s)
}

// oneWord leaves out what one can't see, and everything after a space.
func oneWord(s string) string {
	word, _, _ := strings.Cut(strings.Join(strings.Fields(clean(s)), " "), " ")
	return word
}

// lookAgain asks the login once more, for somebody who wasn't found. It says
// whether there is a new answer. All of them together get one a minute.
func (p *Publisher) lookAgain(ctx context.Context) bool {
	if !p.cfg.PeopleFromLogin {
		return false
	}
	unlock, err := p.tryLock(ctx, "login")
	if errors.Is(err, errLocked) {
		return false // somebody asks already
	}
	if err == nil {
		defer unlock()
		var tried int64
		if err = p.db.QueryRowContext(ctx, `SELECT tried FROM login_state`).Scan(&tried); err == nil {
			if time.Since(time.Unix(tried, 0)) < askLoginAgain {
				return false
			}
			err = p.askLoginLocked(ctx, false)
		}
	}
	if err != nil {
		p.log.Warn("asking the login about people once more", "err", err)
	}
	return err == nil
}

// known is everyone who has been here, and whom the login told of.
func (p *Publisher) known(ctx context.Context) ([]person, error) {
	all, err := p.people(ctx)
	if err != nil || !p.cfg.PeopleFromLogin {
		return all, err
	}
	rows, err := p.db.QueryContext(ctx, `SELECT user_id, name, full_name, CASE WHEN checked OR NOT $1 THEN email ELSE '' END FROM login_people WHERE name <> '' ORDER BY name, user_id`, p.cfg.CheckedEmailsOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	visited := map[string]int{}
	for i, u := range all {
		visited[u.id] = i
	}
	for rows.Next() {
		var u person
		if err := rows.Scan(&u.id, &u.name, &u.full, &u.email); err != nil {
			return nil, err
		}
		if i, ok := visited[u.id]; ok {
			all[i].email = u.email
		} else {
			all = append(all, u)
		}
	}
	return all, rows.Err()
}

// sinceAnswer is the age of the login's last whole answer in seconds, or since
// this is to be known.
func (p *Publisher) sinceAnswer(ctx context.Context) (seconds int64, err error) {
	err = p.db.QueryRowContext(ctx, `SELECT unixepoch() - greatest(answered, since) FROM login_state`).Scan(&seconds)
	if err != nil {
		return 0, fmt.Errorf("the age of the login's answer: %w", err)
	}
	return seconds, nil
}
