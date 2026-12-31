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
)

// adminRebuildAll says how each app went, as it goes.
func (p *Publisher) adminRebuildAll(rw http.ResponseWriter, r *http.Request) {
	run, err := p.startRebuild(context.WithoutCancel(r.Context()), operator)
	switch {
	case errors.Is(err, errLocked):
		http.Error(rw, "a rebuild is under way: follow it with `publisher admin list`", http.StatusConflict)
	case errors.Is(err, errWorkerAway):
		http.Error(rw, err.Error(), http.StatusBadGateway)
	case err != nil:
		http.Error(rw, err.Error(), http.StatusInternalServerError)
	}
	if err != nil {
		return
	}
	<-run.do(func(format string, args ...any) {
		fmt.Fprintf(rw, format+"\n", args...)
		http.NewResponseController(rw).Flush()
	})
}

var errWorkerAway = errors.New("the worker doesn't answer")

// A rebuild deploys the live version of every app that the worker lost, one
// after another. It goes on if the caller leaves, and can be repeated: an app
// that has a version there is left alone. What it did is in the database.
type rebuild struct {
	p     *Publisher
	id    int64
	by    User
	lock  *sql.Conn // there is one at a time, whoever started it
	there *workerState
	apps  []App
}

const rebuildLock = "rebuild"

func (p *Publisher) startRebuild(ctx context.Context, by User) (_ *rebuild, err error) {
	r := &rebuild{p: p, by: by}
	if r.lock, err = hold(ctx, p.locks, rebuildLock); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			release(r.lock, rebuildLock)
		}
	}()
	if r.there, err = p.worker.state(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", errWorkerAway, err)
	}
	if r.apps, err = p.published(ctx); err != nil {
		return nil, err
	}
	return r, inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO rebuilds (user_id, started) VALUES ($1, $2) RETURNING id`, by.ID, time.Now().Unix()).Scan(&r.id); err != nil {
			return err
		}
		for i, a := range r.apps {
			if _, err := tx.ExecContext(ctx, `INSERT INTO rebuilt (run, place, app) VALUES ($1, $2, $3)`, r.id, i, a.Name); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, by, "", "rebuild.started", fmt.Sprintf("run %d", r.id), news(by, "started a rebuild of all apps"))
	})
}

// do works until the end or until the publisher closes, and says so. Whoever
// waits for it may leave.
func (r *rebuild) do(say func(format string, args ...any)) (done <-chan struct{}) {
	ended := make(chan struct{})
	r.p.jobs.Go(func() {
		defer close(ended)
		defer release(r.lock, rebuildLock)
		ctx := r.p.closing
		for _, a := range r.apps {
			// Without the lock another run may have started.
			if _, err := r.lock.ExecContext(ctx, `SELECT 1`); err != nil {
				r.p.log.Warn("a rebuild was cut short", "err", err)
				return
			}
			if r.one(ctx, a, say); ctx.Err() != nil {
				return
			}
		}
		if _, err := r.p.db.ExecContext(ctx, `UPDATE rebuilds SET ended = $1 WHERE id = $2`, time.Now().Unix(), r.id); err != nil {
			r.p.log.Error("recording a rebuild", "err", err)
		}
		say("done")
	})
	return ended
}

func (r *rebuild) one(ctx context.Context, a App, say func(format string, args ...any)) {
	note := func(result, why string, lost int) {
		// Once there is a version, the record knows how it goes.
		if _, err := r.p.db.ExecContext(ctx, `UPDATE rebuilt SET result = $1, error = $2, lost = $3 WHERE run = $4 AND app = $5 AND version IS NULL`,
			result, why, lost, r.id, a.Name); err != nil && ctx.Err() == nil {
			r.p.log.Error("recording a rebuild", "app", a.Name, "err", err)
		}
	}
	failed := func(err error, lost int) {
		if ctx.Err() != nil {
			return // that says nothing about the app
		}
		say("%s: %v", a.Name, err)
		why := "Something went wrong in the publisher. Its log says more."
		var told *userError
		if errors.As(err, &told) {
			why = capital(told.text) + "."
		} else {
			r.p.log.Error("rebuilding", "app", a.Name, "err", err)
		}
		note("failed", why, lost)
	}
	there := r.there.apps[a.Name]
	if a.Stopped && there.Current == 0 {
		say("%s: skipped, as you stopped it. After a release, run this again", a.Name)
		note("skipped", "", 0)
		return
	}
	note("begun", "", 0)
	lost, err := r.p.lostSecrets(ctx, a.Name, there.Secrets)
	if err != nil {
		failed(err, 0)
		return
	}
	missing, err := r.p.missingKeys(ctx, a.Name, r.there)
	if err != nil {
		failed(err, len(lost))
		return
	}
	if there.Current != 0 {
		say("%s: still there", a.Name)
		note("there", "", len(lost))
	} else if len(missing) > 0 {
		// It would fail, and need another version to try again.
		keys := strings.Join(missing, ", ")
		say("%s: skipped, as the worker doesn't hold the private key that its secrets are sealed for: %s. A new VM may get it a little later than the rest: run this again then", a.Name, keys)
		note("failed", "The worker doesn't hold the private key that its secrets are sealed for: "+keys+". A new VM may get it a little later than the rest. Start a rebuild again then.", len(lost))
	} else {
		note("begun", "", len(lost))
		if v, err := r.deploy(ctx, a.Name, there.Last); err != nil {
			failed(err, len(lost))
		} else if v.State == "live" {
			say("%s: live again, as version %d", a.Name, v.Version)
		} else {
			say("%s: version %d failed: %s", a.Name, v.Version, v.Error)
		}
	}
	// Also of an app that is still there: the run that brought it back may
	// have had nobody listening.
	if len(lost) > 0 && ctx.Err() == nil {
		say("%s: its author must set these secrets again: %s", a.Name, strings.Join(lost, ", "))
	}
}

// published lists the apps that had a version that worked.
func (p *Publisher) published(ctx context.Context) ([]App, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name, stopped FROM apps WHERE live != 0 AND deleted IS NULL ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []App
	for rows.Next() {
		var a App
		if err := rows.Scan(&a.Name, &a.Stopped); err != nil {
			return nil, err
		}
		all = append(all, a)
	}
	return all, rows.Err()
}

// missingKeys is the keys that the worker needs for an app's secrets, and doesn't
// hold. If it is ahead, it gets no secrets from here.
func (p *Publisher) missingKeys(ctx context.Context, app string, w *workerState) (missing []string, err error) {
	if p.sealer == nil {
		return nil, nil
	}
	ours, err := p.savedOf(ctx, app)
	if err != nil || w.apps[app].ahead(ours) {
		return nil, err
	}
	for _, s := range ours.Secrets {
		if !w.keys[s.Key] && !slices.Contains(missing, s.Key) {
			missing = append(missing, s.Key)
		}
	}
	slices.Sort(missing)
	return missing, nil
}

// lostSecrets names what was set and is neither there nor in the database.
func (p *Publisher) lostSecrets(ctx context.Context, app string, there []string) (lost []string, err error) {
	if p.sealer != nil {
		ours, err := p.savedOf(ctx, app)
		if err != nil {
			return nil, err
		}
		there = append(ours.names(), there...)
	}
	rows, err := p.db.QueryContext(ctx, `SELECT detail FROM audit AS a WHERE app = $1 AND event = 'secret.set'
		AND id = (SELECT max(id) FROM audit WHERE app = a.app AND detail = a.detail AND event IN ('secret.set', 'secret.removed'))
		AND id > (SELECT coalesce(max(id), 0) FROM audit WHERE app = a.app AND event = 'app.created') ORDER BY detail`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !slices.Contains(there, name) {
			lost = append(lost, name)
		}
	}
	return lost, rows.Err()
}

// deploy makes a new version of the live one's source, and waits. The old
// number wouldn't do: the worker refuses it if an attempt has failed.
func (r *rebuild) deploy(ctx context.Context, app string, ahead int) (*Version, error) {
	version, err := r.redeploy(ctx, app, ahead)
	if err != nil {
		return nil, err
	}
	for {
		if v, err := getVersion(ctx, r.p.db, app, version); err != nil || v.done() {
			return v, err
		}
		if !pause(ctx, r.p.poll) {
			return nil, ctx.Err()
		}
	}
}

func (r *rebuild) redeploy(ctx context.Context, app string, ahead int) (version int, err error) {
	unlock, err := r.p.lock(ctx, app)
	if err != nil {
		return 0, err
	}
	defer unlock()
	err = inTx(ctx, r.p.db, func(tx *sql.Tx) error {
		// Again, now that nothing else changes it.
		u := User{}
		if err := tx.QueryRowContext(ctx, `SELECT owner FROM apps WHERE name = $1`, app).Scan(&u.ID); err != nil {
			return err
		}
		a, err := changeable(ctx, tx, u, app)
		if err != nil {
			return err
		}
		id, _, _ := newToken()
		if version, err = r.p.addVersion(ctx, tx, a, ahead, r.p.sourcePath(app, a.Live), id); err != nil {
			return err
		}
		// With the version, or a run that ends here couldn't say what became of it.
		if _, err := tx.ExecContext(ctx, `UPDATE rebuilt SET result = 'deployed', version = $1 WHERE run = $2 AND app = $3`, version, r.id, app); err != nil {
			return err
		}
		// Not as a deployment of theirs: it doesn't count towards their limit.
		return r.p.audit(ctx, tx, r.by, app, "rebuild.deployed", fmt.Sprintf("version %d, from version %d", version, a.Live), "")
	})
	return version, err
}

// rebuildState is the last run, as the record has it.
type rebuildState struct {
	by             User
	started, ended time.Time // ended is zero if it is under way, or cut short
	underWay       bool
	apps           []rebuiltApp
}

type rebuiltApp struct {
	name, result, why string
	version           int
	state             string // of the version. It is empty if that is gone, with its app
	lost              int
}

// lastRebuild returns nil if there never was one.
func (p *Publisher) lastRebuild(ctx context.Context) (*rebuildState, error) {
	var id, started int64
	var ended sql.NullInt64
	s := &rebuildState{}
	last := func() error {
		return p.db.QueryRowContext(ctx, `SELECT rebuilds.id, user_id, coalesce(name, ''), started, ended FROM rebuilds LEFT JOIN users ON users.id = user_id ORDER BY rebuilds.id DESC LIMIT 1`).
			Scan(&id, &s.by.ID, &s.by.Name, &started, &ended)
	}
	if err := last(); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if !ended.Valid {
		// It has the lock from before its first row until after its last.
		if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1 AND granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND (classid::bigint << 32) | objid::bigint = hashtextextended($1, 0))`, rebuildLock).Scan(&s.underWay); err != nil {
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
	rows, err := p.db.QueryContext(ctx, `SELECT r.app, result, r.error, coalesce(r.version, 0), coalesce(v.state, ''), lost
		FROM rebuilt AS r LEFT JOIN versions AS v ON v.app = r.app AND v.version = r.version WHERE run = $1 ORDER BY place`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a rebuiltApp
		if err := rows.Scan(&a.name, &a.result, &a.why, &a.version, &a.state, &a.lost); err != nil {
			return nil, err
		}
		s.apps = append(s.apps, a)
	}
	return s, rows.Err()
}
