package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// secrets-adopt and secrets-rekey go through all apps, one after another. What a
// run did is in the database, for the operator's page. It goes on if the caller
// leaves, and can be repeated.

// outcome is how it went with one app.
type outcome struct {
	result string // done, same if there was nothing to do, or left if something still is
	text   string // what the command says
	page   string // what the page says: no secret's name (D20)
}

const noSecrets = "It has no secrets."

var deletedMeanwhile = outcome{"same", "nothing done: it was deleted meanwhile", "It was deleted meanwhile."}

// notYet is for what the worker still has to take. A page doesn't say why not: that
// may have a secret's name in it, or something about our network.
func (p *Publisher) notYet(app, text string, err error, page string) outcome {
	p.log.Warn("the worker hasn't taken an app's secrets", "app", app, "err", err)
	return outcome{"left", text + err.Error(), page}
}

// cantOpen is what the pages say about an app whose secrets the worker can't open.
func (a workerApp) cantOpen() string {
	return "The app server can’t open its secrets. It says: " + short(a.SecretsError, 200)
}

// A secretsRun is one of them.
type secretsRun struct {
	p     *Publisher
	kind  string // adopt or rekey
	by    User
	id    int64
	lock  *sql.Conn // there is one at a time, whoever started it
	there *workerState
	apps  []string
}

func (p *Publisher) startSecretsRun(ctx context.Context, kind string, by User) (_ *secretsRun, err error) {
	conflict := func(format string, args ...any) error {
		return &userError{status: http.StatusConflict, text: fmt.Sprintf(format, args...)}
	}
	if p.sealer == nil {
		return nil, conflict("SECRETS_PUBLIC_KEY is not set, so nothing was done for any app: only the worker keeps secrets")
	}
	r := &secretsRun{p: p, kind: kind, by: by}
	if r.lock, err = p.holdSecrets(ctx); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			release(r.lock, secretsLock)
		}
	}()
	if err := p.ownKeyRetired(ctx, p.db); err != nil {
		if asked := (*userError)(nil); errors.As(err, &asked) {
			return nil, conflict("nothing was done for any app: %s", asked.text)
		}
		return nil, err
	}
	if r.there, err = p.worker.state(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", errWorkerAway, err)
	}
	if !r.there.keys[p.sealer.id] {
		return nil, conflict("nothing was done for any app: %s%s", lacksOurKey, p.sealer.id)
	}
	if r.apps, err = p.allApps(ctx); err != nil {
		return nil, err
	}
	holder := 0
	if err := r.lock.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		return nil, err
	}
	what := "started taking over the secrets that only the app server has"
	if kind == "rekey" {
		what = "started sealing the secrets of all apps for the key " + p.sealer.id
	}
	return r, inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO secrets_runs (kind, user_id, started, holder) VALUES ($1, $2, $3, $4) RETURNING id`, kind, by.ID, time.Now().Unix(), holder).Scan(&r.id); err != nil {
			return err
		}
		for i, app := range r.apps {
			if _, err := tx.ExecContext(ctx, `INSERT INTO secrets_ran (run, place, app) VALUES ($1, $2, $3)`, r.id, i, app); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, by, "", "secrets."+kind+"_started", fmt.Sprintf("run %d", r.id), news(by, "%s", what))
	})
}

// do works until the end or until the publisher closes. An app that this cuts
// short is as after a lost answer, and the next run settles it.
func (r *secretsRun) do(say func(format string, args ...any)) (done <-chan struct{}) {
	ended := make(chan struct{})
	r.p.jobs.Go(func() {
		defer close(ended)
		defer release(r.lock, secretsLock)
		ctx := r.p.closing
		for _, app := range r.apps {
			// Without the lock another run may have started.
			if _, err := r.lock.ExecContext(ctx, `SELECT 1`); err != nil {
				r.p.log.Warn("a run over the secrets of all apps was cut short", "kind", r.kind, "err", err)
				say("cut short: run this again")
				return
			}
			if r.one(ctx, app, say); ctx.Err() != nil {
				say("cut short: run this again")
				return
			}
		}
		for _, app := range slices.Sorted(maps.Keys(r.there.apps)) {
			if !slices.Contains(r.apps, app) {
				say("%.60q: nothing done: not in the record", app)
			}
		}
		if r.kind == "rekey" {
			r.p.sayOldKeys(ctx, say)
		}
		if _, err := r.p.db.ExecContext(ctx, `UPDATE secrets_runs SET ended = $1 WHERE id = $2`, time.Now().Unix(), r.id); err != nil {
			r.p.log.Error("recording a run over the secrets of all apps", "err", err)
		}
		say("done")
	})
	return ended
}

func (r *secretsRun) one(ctx context.Context, app string, say func(format string, args ...any)) {
	note := func(result, said string) {
		if _, err := r.p.db.ExecContext(ctx, `UPDATE secrets_ran SET result = $1, said = $2 WHERE run = $3 AND app = $4`, result, said, r.id, app); err != nil && ctx.Err() == nil {
			r.p.log.Error("recording a run over the secrets of all apps", "app", app, "err", err)
		}
	}
	note("begun", "")
	one := r.p.adoptOne
	if r.kind == "rekey" {
		one = r.p.rekeyOne
	}
	did, err := one(ctx, r.by, app)
	switch {
	case ctx.Err() != nil: // that says nothing about the app
	case err != nil:
		say("%s: nothing done: %v", app, err)
		note("failed", r.p.whyFailed(app, err))
	default:
		say("%s: %s", app, did.text)
		note(did.result, did.page)
	}
}

// whyFailed is what the page says of an error. The rest is in the log.
func (p *Publisher) whyFailed(app string, err error) string {
	var asked *userError
	if errors.As(err, &asked) {
		if asked.nameless != "" {
			return curly(capital(asked.nameless)) + "."
		}
		return curly(capital(asked.text)) + "."
	}
	p.log.Error("an app's secrets couldn't be settled", "app", app, "err", err)
	if refused := (*workerError)(nil); errors.As(err, &refused) {
		return "The app server refused. The publisher’s log says why."
	}
	return "Something went wrong in the publisher, or the app server didn’t answer. The publisher’s log says more."
}

// sayOldKeys tells what the other keys are still needed for.
func (p *Publisher) sayOldKeys(ctx context.Context, say func(format string, args ...any)) {
	w, err := p.worker.state(ctx)
	keys, keysErr := p.otherKeys(ctx)
	saved, savedErr := p.savedSecrets(ctx)
	if err := errors.Join(err, keysErr, savedErr); err != nil {
		say("whether an old key is still needed isn't known: %v", err)
		return
	}
	for _, key := range keys {
		if why := w.whyNotRetire(saved, key); len(why) > 0 {
			say("the key %s can't be retired yet:\n  %s", key, strings.ReplaceAll(listed(why), "\n", "\n  "))
		} else {
			say("nothing needs the key %s any more: secrets-retire %[1]s deletes what is still sealed for it", key)
		}
	}
}

// adminSecrets runs one of the two as a command, and says how each app went.
func (p *Publisher) adminSecrets(kind string) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		run, err := p.startSecretsRun(context.WithoutCancel(r.Context()), kind, operator)
		if err != nil {
			text, status := err.Error(), http.StatusInternalServerError
			if asked := (*userError)(nil); errors.As(err, &asked) {
				status = asked.status
			} else if errors.Is(err, errSecretsBusy) {
				status = http.StatusConflict
			} else if errors.Is(err, errWorkerAway) {
				text, status = "nothing was done for any app: "+text, http.StatusBadGateway
			}
			http.Error(rw, text, status)
			return
		}
		<-run.do(func(format string, args ...any) {
			fmt.Fprintf(rw, format+"\n", args...)
			http.NewResponseController(rw).Flush()
		})
	}
}

// secretsRunState is the last run, as the record has it.
type secretsRunState struct {
	kind           string
	by             User
	started, ended time.Time // ended is zero if it is under way, or cut short
	underWay       bool
	apps           []secretsRan
}

type secretsRan struct{ name, result, said string }

// lastSecretsRun returns nil if there never was one.
func (p *Publisher) lastSecretsRun(ctx context.Context) (_ *secretsRunState, err error) {
	var id, started int64
	var ended sql.NullInt64
	var holder int
	s := &secretsRunState{}
	last := func() error {
		return p.db.QueryRowContext(ctx, `SELECT r.id, kind, user_id, coalesce(name, ''), started, ended, holder FROM secrets_runs AS r LEFT JOIN users ON users.id = user_id ORDER BY r.id DESC LIMIT 1`).
			Scan(&id, &s.kind, &s.by.ID, &s.by.Name, &started, &ended, &holder)
	}
	if err := last(); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if !ended.Valid {
		// Others take the same lock: a retirement, and the release before this one.
		if s.underWay, err = p.held(ctx, secretsLock, holder); err != nil {
			return nil, err
		}
		if !s.underWay { // or it ended just now
			if err := last(); err != nil {
				return nil, err
			}
		}
	}
	s.started = time.Unix(started, 0)
	if ended.Valid {
		s.ended, s.underWay = time.Unix(ended.Int64, 0), false
	}
	rows, err := p.db.QueryContext(ctx, `SELECT app, result, said FROM secrets_ran WHERE run = $1 ORDER BY place`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a secretsRan
		if err := rows.Scan(&a.name, &a.result, &a.said); err != nil {
			return nil, err
		}
		s.apps = append(s.apps, a)
	}
	return s, rows.Err()
}
