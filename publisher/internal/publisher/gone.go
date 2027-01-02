package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Whoever has no account in the login any more is paused, and deleted here after a
// week with all that they have (docs/21-people-from-the-login.md, D8 to D10). There
// are no backups, so each step asks for more than the one before.

const (
	personGone    = "person.gone"    // the audit log's detail is "<user ID>", as for the next ones
	personDeleted = "person.deleted" // and the operator's ID is who did it at once
	personHeld    = "person.held"    // "<user ID> on" or off
	peopleAsked   = "person.asked"   // the operator was asked whether someone is gone

	goneAnswers = 3 // in a row, and
	goneFor     = 9 * time.Minute
	mostGone    = 3 // in a day. More, and the operator is asked

	keptFor = 7 * 24 * time.Hour
	warned  = 24 * time.Hour // between the second notification and the deletion
)

// goneOrNot is what the login's answers say about someone who has a copy.
const goneOrNot = `CASE WHEN missing = 0 AND enabled THEN '' WHEN missing = 0 THEN 'disabled'
	WHEN missing >= 3 AND missing_since <= unixepoch() - 540 THEN 'gone' ELSE 'not sure' END`

// userName is for who may have been deleted.
const userName = `CASE WHEN users.removed IS NULL THEN users.name ELSE 'someone who was deleted' END`

// pauseGone pauses these people, whom the login doesn't know any more, unless there
// are too many at once.
func (p *Publisher) pauseGone(ctx context.Context, ids []string) error {
	p.goneWaiting.Store(0)
	if len(ids) == 0 {
		return nil
	}
	var lately int
	confirmed := map[string]bool{}
	asked := map[string]bool{}
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE event = $1 AND time > $2`, personGone, time.Now().Add(-24*time.Hour).Unix()).Scan(&lately); err != nil {
		return err
	}
	rows, err := p.db.QueryContext(ctx, `SELECT user_id, asked, confirmed FROM login_people WHERE user_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a, c bool
		if err := rows.Scan(&id, &a, &c); err != nil {
			return err
		}
		asked[id], confirmed[id] = a, c
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	unsure := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return confirmed[id] })
	var failed error
	// Whom the operator was asked about waits for the answer, also if it came for
	// some of them and the rest are few.
	if len(unsure) > 0 && (len(unsure)+lately > mostGone || slices.ContainsFunc(unsure, func(id string) bool { return asked[id] })) {
		p.goneWaiting.Store(int64(len(unsure)))
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !confirmed[id] })
		if slices.ContainsFunc(unsure, func(id string) bool { return !asked[id] }) {
			failed = p.askAboutGone(ctx, unsure)
		}
	}
	for _, id := range ids {
		if err := p.pausePerson(ctx, id, whyGone); err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", id, err))
		}
	}
	return failed
}

func (p *Publisher) askAboutGone(ctx context.Context, ids []string) error {
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	var who []string
	for _, id := range ids[:min(len(ids), 10)] {
		who = append(who, called(names[id], id))
	}
	if more := len(ids) - len(who); more > 0 {
		who = append(who, fmt.Sprintf("and %d more", more))
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE login_people SET asked = true WHERE user_id = ANY($1)`, ids); err != nil {
			return err
		}
		return p.audit(ctx, tx, theLogin, "", peopleAsked, strings.Join(ids, " "),
			fmt.Sprintf("The login doesn't know %d people any more, which is more than usual in a day: %s. So nothing was done. If the login is right, say so for each: /publisher admin gone <ID>", len(ids), strings.Join(who, ", ")))
	})
}

// deletion is when someone is deleted, if nobody holds it.
func (one *pausedPerson) deletion() time.Time {
	at := one.gone.Add(keptFor)
	if !one.reminded.IsZero() && one.reminded.Add(warned).After(at) {
		at = one.reminded.Add(warned)
	}
	return at
}

// keepGone reminds of deletions, and does them. fresh says that the login's last
// answer is new enough to go by.
func (p *Publisher) keepGone(ctx context.Context) error {
	var fresh bool
	if err := p.db.QueryRowContext(ctx, `SELECT answered > $1 FROM login_state`, time.Now().Add(-freshAnswer).Unix()).Scan(&fresh); err != nil {
		return err
	}
	all, err := pauses(ctx, p.db)
	if err != nil {
		return err
	}
	var failed error
	for id, one := range all {
		if one.why != whyGone {
			continue
		}
		var still bool // in the last answer too
		if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM login_people WHERE user_id = $1 AND missing > 0)`, id).Scan(&still); err != nil {
			return err
		}
		switch now := time.Now(); {
		case !still: // they are back, and the pause couldn't end yet
			continue
		case one.atOnce:
			err = p.deletePerson(ctx, id)
		case one.held || !fresh:
			continue
		case one.reminded.IsZero() && now.After(one.gone.Add(keptFor-warned)):
			err = p.remindOfGone(ctx, id)
		case !one.reminded.IsZero() && now.After(one.deletion()):
			err = p.deletePerson(ctx, id)
		default:
			continue
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", id, err))
		}
	}
	return failed
}

func (p *Publisher) remindOfGone(ctx context.Context, id string) error {
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE pauses SET reminded = $1 WHERE user_id = $2 AND reminded = 0 AND why = $3 AND NOT held`, time.Now().Unix(), id, whyGone)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil
		}
		with, err := withTheirApps(ctx, tx, id)
		if err != nil {
			return err
		}
		return p.audit(ctx, tx, theLogin, "", "person.reminded", id, fmt.Sprintf("Tomorrow %s is deleted%s. To stop that: /publisher admin hold %s", called(names[id], id), with, id))
	})
}

// withTheirApps names the apps that go with someone, or is empty.
func withTheirApps(ctx context.Context, q querier, id string) (string, error) {
	var apps string
	err := q.QueryRowContext(ctx, `SELECT coalesce(string_agg(name, ', ' ORDER BY name), '') FROM apps WHERE owner = $1 AND deleted IS NULL`, id).Scan(&apps)
	if apps == "" {
		return "", err
	}
	return ", with these apps and their data: " + apps, err
}

// errCalledOff is when an operator holds a deletion that has begun, or the login
// knows the person again. What is deleted already stays so.
var errCalledOff = errors.New("the deletion was called off")

// stillToDelete returns errCalledOff unless someone is gone, by the last answer
// too, and nobody holds it. In a transaction neither can change until it ends.
func stillToDelete(ctx context.Context, q querier, id string) error {
	var yes bool
	err := q.QueryRowContext(ctx, `SELECT why = $2 AND (at_once OR NOT held) AND missing > 0 FROM pauses JOIN login_people USING (user_id) WHERE user_id = $1 FOR UPDATE`, id, whyGone).Scan(&yes)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !yes {
		return errCalledOff
	}
	return err
}

// deletePerson deletes someone who is gone, with all that they have. It can be cut
// off anywhere, and is then done again. Their ID stays, and so do the names of
// their apps, which nobody else gets.
func (p *Publisher) deletePerson(ctx context.Context, id string) error {
	err := p.deleteAllOf(ctx, id)
	if errors.Is(err, errCalledOff) {
		p.log.Info("the deletion of someone was called off when it had begun", "user", id)
		return nil
	}
	return err
}

func (p *Publisher) deleteAllOf(ctx context.Context, id string) error {
	names, err := p.names(ctx)
	if err != nil {
		return err
	}
	name := called(names[id], id)
	var had int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM apps WHERE owner = $1`, id).Scan(&had); err != nil {
		return err
	}
	apps, err := p.appNames(ctx, `SELECT name FROM apps WHERE owner = $1 AND deleted IS NULL ORDER BY name`, id)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if err := p.deleteAppOfGone(ctx, id, app); err != nil {
			return fmt.Errorf("deleting %s: %w", app, err)
		}
	}
	// As when the author removes them, which ends the app's link: they know it.
	places, err := p.appNames(ctx, `SELECT app FROM guests JOIN apps ON apps.name = app WHERE user_id = $1 AND deleted IS NULL ORDER BY app`, id)
	if err != nil {
		return err
	}
	for _, app := range places {
		if err := p.changeSharing(ctx, theLogin, app, func(tx *sql.Tx, s *sharing, _ int64) (string, error) {
			if err := stillToDelete(ctx, tx, id); err != nil {
				return "", err
			}
			return removeGuest(ctx, tx, s, id)
		}); err != nil && !errors.Is(err, errNotCopied) {
			return fmt.Errorf("removing them from %s: %w", app, err)
		}
	}
	unlock, err := p.roleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := stillToDelete(ctx, p.db, id); err != nil {
		return err
	}
	// Also of apps that were deleted before, if that was cut off.
	apps, err = p.appNames(ctx, `SELECT name FROM apps WHERE owner = $1 ORDER BY name`, id)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if err := p.prune(ctx, app); err != nil {
			return fmt.Errorf("deleting the sources of %s: %w", app, err)
		}
	}
	if err := p.access.SetStanding(ctx, id, access.None, false); err != nil {
		return err
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := stillToDelete(ctx, tx, id); err != nil {
			return err
		}
		var left int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM apps WHERE owner = $1 AND deleted IS NULL) + (SELECT count(*) FROM guests JOIN apps ON apps.name = app WHERE user_id = $1 AND deleted IS NULL)`, id).Scan(&left); err != nil {
			return err
		} else if left > 0 {
			return errors.New("something of theirs came meanwhile")
		}
		// So that the comparison with OpenFGA finds the same, and their links end.
		if err := p.audit(ctx, tx, theLogin, "", roleChanged, id+" "+string(access.None), ""); err != nil {
			return err
		}
		if err := p.audit(ctx, tx, theLogin, "", operatorChanged, id+" off", ""); err != nil {
			return err
		}
		for _, q := range []string{
			`DELETE FROM pauses WHERE user_id = $1`,
			`DELETE FROM login_people WHERE user_id = $1`,
			`DELETE FROM guests WHERE user_id = $1`, // of deleted apps
			`UPDATE users SET removed = unixepoch(), name = '', full_name = '', memory_mb = NULL, disk_mb = NULL, invites = 0, agent_since = NULL, default_computer = NULL, passkey_asked = NULL WHERE id = $1`,
			`UPDATE joins SET name = '' WHERE user_id = $1`,
			`UPDATE creator_joins SET name = '' WHERE user_id = $1`,
			`UPDATE computers SET cut_off = unixepoch() WHERE owner = $1 AND cut_off IS NULL`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		with := ""
		if had > 0 {
			with = ", with their apps and the data"
		}
		return p.audit(ctx, tx, theLogin, "", personDeleted, id, fmt.Sprintf("%s is deleted%s. The login doesn't know them any more", name, with))
	}); err != nil {
		return err
	}
	p.tellRelayNow(ctx) // their computers are cut off
	return nil
}

func (p *Publisher) deleteAppOfGone(ctx context.Context, id, app string) error {
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()
	if n, err := unfinished(ctx, p.db, app); err != nil {
		return err
	} else if n != 0 {
		return fmt.Errorf("version %d is still being deployed", n)
	}
	// Only if it is still so: the apps before may have taken a while.
	if err := stillToDelete(ctx, p.db, id); err != nil {
		return err
	}
	return p.remove(ctx, theLogin, app, "", false)
}

func (p *Publisher) appNames(ctx context.Context, query string, args ...any) (all []string, err error) {
	rows, err := p.db.QueryContext(ctx, query, args...)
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

// What an operator can do about someone who is gone.
const (
	holdGone    = "hold"   // not to delete them
	unholdGone  = "unhold" // after all
	deleteGone  = "delete-person"
	confirmGone = "gone" // that the login is right about many
)

// decideGone is an operator's decision. The leader does what follows from it.
func (p *Publisher) decideGone(ctx context.Context, by User, what, id, name string) error {
	if !p.cfg.PeopleFromLogin {
		return refuse("the login isn't asked about people, so nobody is deleted for being gone from it")
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if what == confirmGone {
			r, err := tx.ExecContext(ctx, `UPDATE login_people SET confirmed = true WHERE user_id = $1 AND missing > 0 AND user_id NOT IN (SELECT user_id FROM pauses WHERE why = $2)`, id, whyGone)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return refuse("the login doesn't say that %s is gone, or it is settled already", called(name, id))
			}
			return p.audit(ctx, tx, by, "", "person.confirmed", id, news(by, "confirmed that %s is gone from the login", called(name, id)))
		}
		set, event, detail, said := `held = true, reminded = 0, at_once = false`, personHeld, id+" on", "stopped that %s is deleted"
		switch what {
		case holdGone:
		case unholdGone: // the day between the notification and the deletion begins anew
			set, detail, said = `held = false`, id+" off", "let %s be deleted after all"
		case deleteGone:
			set, event, detail, said = `at_once = true`, "person.at_once", id, "had %s deleted at once"
		default:
			return errors.New("nothing to decide")
		}
		r, err := tx.ExecContext(ctx, `UPDATE pauses SET `+set+` WHERE user_id = $1 AND why = $2`, id, whyGone)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return refuse("%s isn't waiting to be deleted. That is only for who is gone from the login", called(name, id))
		}
		return p.audit(ctx, tx, by, "", event, detail, news(by, said, called(name, id)))
	})
}

func (p *Publisher) adminGone(what string) func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	return func(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
		now, err := p.standing(ctx)
		if err != nil {
			return err
		}
		id, name, err := p.findPerson(ctx, r.PathValue("user"), now)
		if err != nil {
			return err
		}
		if err := p.decideGone(ctx, operator, what, id, name); err != nil {
			return err
		}
		fmt.Fprintf(rw, "%s %s\n", called(name, id), map[string]string{
			holdGone:    "stays paused, and isn't deleted until you say unhold",
			unholdGone:  "is deleted after the seven days, and not sooner than a day after another notification",
			deleteGone:  "is being deleted. A notification says when it is done",
			confirmGone: "is paused now, and deleted after seven days",
		}[what])
		return nil
	}
}
