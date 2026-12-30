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

// adminRebuildAll deploys the live version of every app that the worker lost,
// one after another, and says how each went. It goes on if the caller leaves,
// and can be repeated: an app that has a version there is left alone.
func (p *Publisher) adminRebuildAll(rw http.ResponseWriter, r *http.Request) {
	unlock, err := p.tryLock(r.Context(), "rebuild")
	if errors.Is(err, errLocked) {
		http.Error(rw, "a rebuild is under way: follow it with `publisher admin list`", http.StatusConflict)
		return
	} else if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	defer unlock()
	ctx := context.WithoutCancel(r.Context())
	there, err := p.worker.apps(ctx)
	if err != nil {
		http.Error(rw, "the worker doesn't answer: "+err.Error(), http.StatusBadGateway)
		return
	}
	apps, err := p.published(ctx)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	say := func(format string, args ...any) {
		fmt.Fprintf(rw, format+"\n", args...)
		http.NewResponseController(rw).Flush()
	}
	for _, a := range apps {
		if a.Stopped && there[a.Name].Current == 0 {
			say("%s: skipped, as you stopped it. After a release, run this again", a.Name)
			continue
		}
		lost, err := p.lostSecrets(ctx, a.Name, there[a.Name].Secrets)
		if err != nil {
			say("%s: %v", a.Name, err)
			continue
		}
		if there[a.Name].Current != 0 {
			say("%s: still there", a.Name)
		} else if v, err := p.rebuild(ctx, a.Name, there[a.Name].Last); err != nil {
			say("%s: %v", a.Name, err)
		} else if v.State == "live" {
			say("%s: live again, as version %d", a.Name, v.Version)
		} else {
			say("%s: version %d failed: %s", a.Name, v.Version, v.Error)
		}
		// Also of an app that is still there: the run that brought it back may
		// have had nobody listening.
		if len(lost) > 0 {
			say("%s: its author must set these secrets again: %s", a.Name, strings.Join(lost, ", "))
		}
	}
	say("done")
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

// lostSecrets names what was set and isn't there. Only the worker had the
// values.
func (p *Publisher) lostSecrets(ctx context.Context, app string, there []string) (lost []string, err error) {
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

// rebuild deploys the live version's source as a new version, and waits. The
// old number wouldn't do: the worker refuses it if an attempt has failed.
func (p *Publisher) rebuild(ctx context.Context, app string, ahead int) (*Version, error) {
	version, err := p.redeploy(ctx, app, ahead)
	if err != nil {
		return nil, err
	}
	for {
		if v, err := getVersion(ctx, p.db, app, version); err != nil || v.done() {
			return v, err
		}
		time.Sleep(p.poll)
	}
}

func (p *Publisher) redeploy(ctx context.Context, app string, ahead int) (version int, err error) {
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return 0, err
	}
	defer unlock()
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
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
		if version, err = p.addVersion(ctx, tx, a, ahead, p.sourcePath(app, a.Live), id); err != nil {
			return err
		}
		return p.audit(ctx, tx, operator, app, "deploy.started", fmt.Sprintf("version %d, from version %d", version, a.Live), "")
	})
	return version, err
}
