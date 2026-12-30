package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
	deployed := func(q querier) error {
		return q.QueryRowContext(ctx, `SELECT version FROM versions WHERE app = ? AND upload = ?`, app, upload).Scan(&version)
	}
	if err := deployed(p.db); !errors.Is(err, sql.ErrNoRows) {
		return version, err
	}
	// The worker may be ahead, if an old copy of the record was restored. It
	// would then answer for its own version of the same number.
	there, err := p.worker.apps(ctx)
	if err != nil {
		return 0, told(err)
	}
	ahead := there[app].Last
	unlock, err := p.lock(app)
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
		if version, err = p.addVersion(ctx, tx, a, ahead, p.uploadPath(upload), upload); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE id = ?`, upload); err != nil {
			return err
		}
		started = true
		return p.audit(ctx, tx, u, app, "deploy.started", fmt.Sprintf("version %d", version), "")
	})
	if err != nil || !started {
		return version, err
	}
	os.Remove(p.uploadPath(upload))
	if err := p.prune(ctx, app); err != nil {
		p.log.Error("removing old sources", "app", app, "err", err)
	}
	p.follow(app, version)
	return version, nil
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO versions (app, version, upload, created, state) VALUES (?, ?, ?, ?, 'queued')`, a.Name, version, upload, time.Now().Unix()); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE apps SET last = ? WHERE name = ?`, version, a.Name)
	return version, err
}

// Resume follows the deployments that were under way when the publisher last
// stopped. Call it once, before serving.
func (p *Publisher) Resume(ctx context.Context) error {
	rows, err := p.db.QueryContext(ctx, `SELECT app, version FROM versions WHERE state NOT IN ('live', 'failed')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		var version int
		if err := rows.Scan(&app, &version); err != nil {
			return err
		}
		p.follow(app, version)
	}
	return rows.Err()
}

func (p *Publisher) follow(app string, version int) {
	p.running.Go(func() {
		log := p.log.With("app", app, "version", version)
		var d *workerDeployment
		lastRefusal := "the app server kept failing to take the source"
		for sent := 0; ; time.Sleep(p.poll) {
			var err error
			d, err = p.worker.deployment(context.Background(), app, version)
			if isStatus(err, http.StatusNotFound) {
				// Not there (yet, or after a request that broke off).
				if sent == 5 {
					d = &workerDeployment{State: "failed", Error: lastRefusal}
				} else if err = p.send(app, version); err == nil {
					sent++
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
			if d == nil {
				// It may come back with the version live, so this never
				// gives up. A new version couldn't be deployed either.
				log.Warn("the worker doesn't answer", "err", err)
				time.Sleep(10 * p.poll)
				continue
			}
			if err := p.record(app, version, d); err != nil {
				log.Error("recording a deployment", "err", err)
				continue
			}
			if d.State == "live" || d.State == "failed" {
				return
			}
		}
	})
}

func (p *Publisher) send(app string, version int) error {
	f, err := os.Open(p.sourcePath(app, version))
	if err != nil {
		return &workerError{text: "the source is gone"}
	}
	defer f.Close()
	return p.worker.deploy(context.Background(), app, version, f)
}

// record writes what the worker said about a version. Who owns it, and which
// version it is, come from the record.
func (p *Publisher) record(app string, version int, d *workerDeployment) error {
	ctx := context.Background()
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET state = ?, error = ?, log = ?, output = ? WHERE app = ? AND version = ?`,
			d.State, d.Error, d.Log, d.Output, app, version); err != nil {
			return err
		}
		var u User
		var announced bool
		if err := tx.QueryRowContext(ctx, `SELECT users.id, users.name, announced FROM apps JOIN users ON users.id = owner WHERE apps.name = ?`, app).Scan(&u.ID, &u.Name, &announced); err != nil {
			return err
		}
		what := fmt.Sprintf("version %d", version)
		switch {
		case d.State == "failed":
			return p.audit(ctx, tx, u, app, "deploy.failed", what, "")
		case d.State != "live":
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET live = ?, announced = 1 WHERE name = ?`, version, app); err != nil {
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
	return getVersion(ctx, p.db, app, version)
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
