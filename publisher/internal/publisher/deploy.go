package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maxJump is how far the worker's version numbers may be ahead of the record's.
// It isn't trusted, and one absurd answer would otherwise spoil them for good.
const maxJump = 1000

// Deploy records a new version and starts deploying it. Deploying the same
// upload again returns the version it became, so that an agent can repeat a
// call whose answer it lost.
func (p *Publisher) Deploy(ctx context.Context, u User, app, upload string) (version int, err error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return 0, err
	}
	if !idRE.MatchString(upload) {
		return 0, p.readyUpload(ctx, p.db, app, upload)
	}
	deployed := func(q querier) error {
		return q.QueryRowContext(ctx, `SELECT version FROM versions WHERE app = $1 AND upload = $2`, app, upload).Scan(&version)
	}
	if err := deployed(p.db); !errors.Is(err, sql.ErrNoRows) {
		return version, err
	}
	// The worker may be ahead, if an old copy of the record was restored. It
	// would then answer for its own version of the same number.
	there, err := p.at(ctx, app).apps(ctx)
	if err != nil {
		return 0, told(err)
	}
	ahead := there[app].Last
	if err := p.inForce(ctx, app); err != nil { // or it would run under older access
		return 0, err
	}
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return 0, err
	}
	defer unlock()
	started := false
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := ownApp(ctx, tx, u, app); err != nil {
			return err
		}
		if err := deployed(tx); !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		a, err := changeable(ctx, tx, u, app)
		if err != nil {
			return err
		}
		if err := p.readyUpload(ctx, tx, app, upload); err != nil {
			return err
		}
		if err := mayDeploy(ctx, tx, u, app); err != nil {
			return err
		}
		if version, err = p.addVersion(ctx, tx, a, ahead, p.uploadPath(upload), upload); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE id = $1`, upload); err != nil {
			return err
		}
		started = true
		return p.audit(ctx, tx, u, app, "deploy.started", fmt.Sprintf("version %d", version), "")
	})
	if err != nil || !started {
		return version, p.noted(ctx, u, app, err)
	}
	os.Remove(p.uploadPath(upload))
	if err := p.prune(ctx, app); err != nil {
		p.log.Error("removing old sources", "app", app, "err", err)
	}
	return version, nil // the leader does the rest
}

// addVersion records a version with a copy of the source at from. ahead is the
// last version that the worker knows.
func (p *Publisher) addVersion(ctx context.Context, tx *sql.Tx, a *App, ahead int, from, upload string) (version int, err error) {
	if ahead > a.Last+maxJump {
		return 0, fmt.Errorf("%w (its last version is %d, ours %d)", refuse("the app server gave an answer that makes no sense. Tell the operator"), ahead, a.Last)
	}
	version = max(a.Last, ahead) + 1
	// A link, so that the original is still there if the commit fails.
	to := p.sourcePath(a.Name, version)
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return 0, err
	}
	if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	if err := os.Link(from, to); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO versions (app, version, upload, created, state) VALUES ($1, $2, $3, $4, 'queued')`, a.Name, version, upload, time.Now().Unix()); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE apps SET last = $1 WHERE name = $2`, version, a.Name)
	return version, err
}

// Follow sees every deployment through until ctx ends, whichever copy of the
// publisher recorded it.
func (p *Publisher) Follow(ctx context.Context) {
	type id struct {
		app     string
		version int
	}
	var mu sync.Mutex
	following := map[id]bool{}
	var running sync.WaitGroup
	defer running.Wait()
	for {
		// The list is made under the lock. A deployment that ended after an
		// older list would be followed again, and sent again if it was refused.
		mu.Lock()
		all, err := p.allUnfinished(ctx)
		if err != nil && ctx.Err() == nil {
			p.log.Error("looking for deployments", "err", err)
		}
		for app, version := range all {
			d := id{app, version}
			if following[d] {
				continue
			}
			following[d] = true
			running.Go(func() {
				p.follow(ctx, app, version)
				mu.Lock()
				defer mu.Unlock()
				delete(following, d)
			})
		}
		mu.Unlock()
		if !pause(ctx, p.poll) {
			return
		}
	}
}

// allUnfinished maps apps to the version being deployed. There is one at most.
func (p *Publisher) allUnfinished(ctx context.Context) (map[string]int, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT app, version FROM versions WHERE state NOT IN ('live', 'failed')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]int{}
	for rows.Next() {
		var app string
		var version int
		if err := rows.Scan(&app, &version); err != nil {
			return nil, err
		}
		all[app] = version
	}
	return all, rows.Err()
}

// follow may be cut off anywhere by the end of ctx, and start again elsewhere:
// the worker takes a version once, and record records its end once.
func (p *Publisher) follow(ctx context.Context, app string, version int) {
	log := p.log.With("app", app, "version", version)
	var d *workerDeployment
	var brought orders // with the source
	lastRefusal := "the app server kept failing to take the source"
	for sent := 0; ; {
		var err error
		d, err = p.at(ctx, app).deployment(ctx, app, version)
		if isStatus(err, http.StatusNotFound) {
			// Not there (yet, or after a request that broke off).
			if sent == 5 {
				d = &workerDeployment{State: "failed", Error: lastRefusal}
			} else if mine, turnErr := p.turn(ctx, app, version); errors.Is(turnErr, errStopped) {
				d = &workerDeployment{State: "failed", Error: errStopped.Error()}
			} else if turnErr != nil || !mine {
				if turnErr != nil && ctx.Err() == nil {
					log.Error("looking whose turn it is", "err", turnErr)
				}
				if !pause(ctx, p.poll) {
					return
				}
				continue
			} else if brought, err = p.send(ctx, app, version); err == nil {
				sent++
				if !pause(ctx, p.poll) {
					return
				}
				continue
			} else if errors.Is(err, errNotNow) {
				// Not an attempt: the worker wasn't asked.
				if !errors.Is(err, errLocked) && ctx.Err() == nil {
					log.Warn("sending secrets before a deployment", "err", err)
				}
				if !pause(ctx, p.poll) {
					return
				}
				continue
			} else if refused := (*workerError)(nil); errors.As(err, &refused) && refused.status != http.StatusConflict {
				d = &workerDeployment{State: "failed", Error: refused.text}
			} else {
				// Also after a conflict: an earlier request may have arrived
				// after all, and only asking again tells.
				sent++
				if refused != nil {
					lastRefusal = refused.text
				}
			}
		}
		if err == nil && sent > 0 {
			brought = p.sendChanged(ctx, app, brought)
		}
		if ctx.Err() != nil {
			return
		}
		if d == nil {
			if why := p.gaveUp(ctx, app, version, err); why != "" {
				d = &workerDeployment{State: "failed", Error: why}
			}
		}
		wait := p.poll
		if d == nil {
			// It may come back with the version live, so this never
			// gives up on the cloud. A new version couldn't be deployed either.
			log.Warn("the worker doesn't answer", "err", err)
			wait = 11 * p.poll
		} else if err := p.record(ctx, app, version, d); err != nil {
			if ctx.Err() == nil {
				log.Error("recording a deployment", "err", err)
			}
		} else if d.State == "live" || d.State == "failed" {
			return
		}
		if !pause(ctx, wait) {
			return
		}
	}
}

// turn says whether a version may go to the worker, and notes that it does. The
// worker builds one after another, in the order that they come. So it has at
// most one of each author, their oldest, and the others get theirs in between.
// An author's computer has a line of its own.
// A version of an app that the operator has stopped never gets one, nor one whose
// author is paused.
func (p *Publisher) turn(ctx context.Context, app string, version int) (bool, error) {
	r, err := p.db.ExecContext(ctx, `UPDATE versions AS v SET sent = coalesce(sent, nextval('sendings')) FROM apps WHERE apps.name = v.app AND v.app = $1 AND v.version = $2 AND NOT `+isStopped+`
		AND NOT EXISTS (SELECT 1 FROM versions AS o JOIN apps AS a ON a.name = o.app WHERE a.owner = apps.owner AND a.computer IS NOT DISTINCT FROM apps.computer AND o.seq < v.seq AND o.state NOT IN ('live', 'failed'))`, app, version)
	if err != nil {
		return false, err
	}
	if n, err := r.RowsAffected(); err != nil || n == 1 {
		return n == 1, err
	}
	var stopped bool
	if err := p.db.QueryRowContext(ctx, `SELECT `+isStopped+` FROM apps WHERE name = $1`, app).Scan(&stopped); err != nil {
		return false, err
	}
	if stopped {
		return false, errStopped
	}
	return false, nil
}

var errStopped = errors.New("the app was stopped before this version was sent to the app server. Ask the operator about it")

// ahead counts the deployments whose turn comes before this one's, if nobody
// asks for another: first what the worker has, then each author's next.
func (p *Publisher) ahead(ctx context.Context, app string, version int) (n int, err error) {
	err = p.db.QueryRowContext(ctx, `WITH waiting AS (
			SELECT app, version, seq, row_number() OVER mine AS nth, first_value(sent) OVER mine AS first
				FROM versions JOIN apps ON apps.name = app WHERE state NOT IN ('live', 'failed')
					AND computer IS NOT DISTINCT FROM (SELECT computer FROM apps WHERE name = $1) WINDOW mine AS (PARTITION BY owner ORDER BY seq)),
		line AS (SELECT app, version, row_number() OVER (ORDER BY nth, first NULLS LAST, seq) - 1 AS ahead FROM waiting)
		SELECT coalesce(max(ahead), 0) FROM line WHERE app = $1 AND version = $2`, app, version).Scan(&n)
	return n, err
}

// pause returns false if ctx ends first.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// send brings the worker the app's secrets, if it is behind, and the source.
func (p *Publisher) send(ctx context.Context, app string, version int) (orders, error) {
	f, err := os.Open(p.sourcePath(app, version))
	if errors.Is(err, os.ErrNotExist) {
		return orders{}, &workerError{text: "the source is gone"}
	} else if err != nil {
		return orders{}, err
	}
	defer f.Close()
	if err := p.secretsFirst(ctx, app); err != nil {
		return orders{}, err
	}
	o, err := p.orders(ctx, app)
	if err != nil {
		return orders{}, err
	}
	return o[app], p.at(ctx, app).deploy(ctx, app, version, o[app], f)
}

// sendChanged tells the worker the app's limits if they aren't those that it
// has: the operator may change them while a source is on its way. It returns
// what the worker has now.
func (p *Publisher) sendChanged(ctx context.Context, app string, has orders) orders {
	record, err := p.orders(ctx, app)
	now, ok := record[app]
	if err != nil || !ok || now == has {
		return has
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = p.at(ctx, app).setLimits(ctx, app, now)
	if err != nil {
		p.log.Warn("limits changed during a deployment", "app", app, "err", err)
	}
	if refused := (*workerError)(nil); err != nil && !errors.As(err, &refused) {
		return has // so it is tried again
	}
	return now
}

// record writes what the worker said about a version. Who owns it, and which
// version it is, come from the record. Nothing changes a version that is
// finished, so that two copies can't both announce it.
func (p *Publisher) record(ctx context.Context, app string, version int, d *workerDeployment) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if r, err := tx.ExecContext(ctx, `UPDATE versions SET state = $1, error = $2, log = $3, output = $4, sent = coalesce(sent, nextval('sendings')) WHERE app = $5 AND version = $6 AND state NOT IN ('live', 'failed')`,
			d.State, d.Error, d.Log, d.Output, app, version); err != nil {
			return err
		} else if n, _ := r.RowsAffected(); n == 0 {
			return nil
		}
		var u User
		var announced bool
		if err := tx.QueryRowContext(ctx, `SELECT users.id, users.name, announced FROM apps JOIN users ON users.id = owner WHERE apps.name = $1`, app).Scan(&u.ID, &u.Name, &announced); err != nil {
			return err
		}
		what := fmt.Sprintf("version %d", version)
		switch {
		case d.State == "failed":
			return p.audit(ctx, tx, u, app, "deploy.failed", what, "")
		case d.State != "live":
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET live = $1, announced = true WHERE name = $2`, version, app); err != nil {
			return err
		}
		if announced {
			return p.audit(ctx, tx, u, app, "app.updated", what, "")
		}
		return p.audit(ctx, tx, u, app, "app.published", what, fmt.Sprintf("%s published %s", u.Name, app))
	})
}

func (p *Publisher) Deployment(ctx context.Context, u User, app string, version int) (*Version, error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return nil, err
	}
	v, err := getVersion(ctx, p.db, app, version)
	if err == nil && v.State == "queued" {
		v.Ahead, err = p.ahead(ctx, app, version)
	}
	return v, err
}

// WaitFor returns when the version is live or failed, or after a while.
func (p *Publisher) WaitFor(ctx context.Context, u User, app string, version int) (*Version, error) {
	end := time.Now().Add(p.wait)
	for {
		v, err := p.Deployment(ctx, u, app, version)
		if err != nil || v.done() || time.Now().After(end) {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, nil
		case <-time.After(p.poll):
		}
	}
}

// Housekeep runs until ctx ends.
func (p *Publisher) Housekeep(ctx context.Context) {
	for {
		if err := p.tidy(ctx); err != nil {
			p.log.Error("tidying up", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
