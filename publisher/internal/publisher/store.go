// Package publisher decides who may do what with which app. It keeps the
// record (SQLite) and every version's source, and gives orders to the worker,
// which runs the apps somewhere less trusted.
package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "modernc.org/sqlite"
)

// Times are Unix seconds. Never edit an entry that has been released: append.
var migrations = []string{`
CREATE TABLE users (
	id         TEXT PRIMARY KEY, -- the login's stable ID
	name       TEXT NOT NULL,
	first_seen INTEGER NOT NULL
) STRICT;

-- A deleted app's row stays, so that nobody else gets its address (visitors'
-- browsers still hold what the old app stored there) and its version numbers
-- keep growing.
CREATE TABLE apps (
	name       TEXT PRIMARY KEY,
	owner      TEXT NOT NULL REFERENCES users(id),
	created    INTEGER NOT NULL,
	deleted    INTEGER,
	stopped    INTEGER NOT NULL DEFAULT 0, -- by the operator: the author can't change it
	announced  INTEGER NOT NULL DEFAULT 0, -- app.published was sent
	live       INTEGER NOT NULL DEFAULT 0, -- a version, 0 for none
	last       INTEGER NOT NULL DEFAULT 0  -- the newest version
) STRICT;

CREATE TABLE versions (
	app     TEXT NOT NULL REFERENCES apps(name),
	version INTEGER NOT NULL,
	upload  TEXT NOT NULL UNIQUE, -- the upload it was made from
	created INTEGER NOT NULL,
	state   TEXT NOT NULL,        -- queued, building, starting, live, failed
	error   TEXT NOT NULL DEFAULT '',
	log     TEXT NOT NULL DEFAULT '',
	output  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (app, version)
) STRICT;

CREATE TABLE uploads (
	id      TEXT PRIMARY KEY,
	app     TEXT NOT NULL REFERENCES apps(name),
	token   BLOB,             -- SHA-256; NULL once used
	expires INTEGER NOT NULL,
	ready   INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE downloads (
	id      TEXT PRIMARY KEY,
	app     TEXT NOT NULL REFERENCES apps(name),
	version INTEGER NOT NULL,
	token   BLOB NOT NULL,
	expires INTEGER NOT NULL
) STRICT;

CREATE TABLE audit (
	id     INTEGER PRIMARY KEY,
	time   INTEGER NOT NULL,
	user   TEXT NOT NULL,
	app    TEXT NOT NULL,
	event  TEXT NOT NULL,
	detail TEXT NOT NULL
) STRICT;
CREATE INDEX audit_app ON audit(app, event, time);

-- Written in the same transaction as the change it tells about.
CREATE TABLE outbox (
	id        INTEGER PRIMARY KEY,
	time      INTEGER NOT NULL,
	recipient TEXT NOT NULL, -- only 'owner' so far
	event     TEXT NOT NULL,
	message   TEXT NOT NULL,
	url       TEXT NOT NULL,
	sent      INTEGER
) STRICT;
CREATE INDEX outbox_unsent ON outbox(id) WHERE sent IS NULL;
`, `
-- How far the log collector has what an app wrote.
CREATE TABLE log_positions (
	app      TEXT PRIMARY KEY, -- '' for the VM's own services
	position TEXT NOT NULL     -- a time in nanoseconds, or the journal's cursor
) STRICT;
`}

func openDB(dir string) (*sql.DB, error) {
	q := url.Values{"_pragma": {"journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(1)", "busy_timeout(5000)"}, "_txlock": {"immediate"}}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "publisher.db")+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	// One connection makes every transaction serial. Inside one, use only tx:
	// waiting for a second connection would wait forever.
	db.SetMaxOpenConns(1)
	var done int
	if err := db.QueryRow("PRAGMA user_version").Scan(&done); err != nil {
		db.Close()
		return nil, err
	}
	if done > len(migrations) {
		db.Close()
		return nil, fmt.Errorf("the database is from a newer version (%d)", done)
	}
	for ; done < len(migrations); done++ {
		if err := inTx(context.Background(), db, func(tx *sql.Tx) error {
			_, err := tx.Exec(migrations[done] + fmt.Sprintf(";PRAGMA user_version = %d", done+1))
			return err
		}); err != nil {
			db.Close()
			return nil, fmt.Errorf("migration %d: %w", done+1, err)
		}
	}
	return db, nil
}

func inTx(ctx context.Context, db *sql.DB, f func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// App is one row of apps.
type App struct {
	Name    string
	Owner   string
	Stopped bool
	Live    int
	Last    int // the highest version number ever used, also before a deletion
	Newest  int // the newest version since then, 0 for none
}

const newest = `(SELECT coalesce(max(version), 0) FROM versions WHERE app = apps.name)`

// ownApp is the only way to an app on a user's behalf. Someone else's app and
// a deleted one look the same as one that never was. Call it before lock, or
// others could hold up an app and see when it changes.
func ownApp(ctx context.Context, q querier, u User, name string) (*App, error) {
	a := &App{Name: name, Owner: u.ID}
	err := q.QueryRowContext(ctx, `SELECT stopped, live, last, `+newest+` FROM apps WHERE name = ? AND owner = ? AND deleted IS NULL`,
		name, u.ID).Scan(&a.Stopped, &a.Live, &a.Last, &a.Newest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refuse("you have no app called %q", name)
	}
	return a, err
}

// Version is one deployment.
type Version struct {
	Version int
	Created time.Time
	State   string
	Error   string
	Log     string // written by the build: untrusted
	Output  string // written by the app: untrusted
}

func (v *Version) done() bool { return v.State == "live" || v.State == "failed" }

func getVersion(ctx context.Context, q querier, app string, version int) (*Version, error) {
	v := &Version{Version: version}
	var created int64
	err := q.QueryRowContext(ctx, `SELECT created, state, error, log, output FROM versions WHERE app = ? AND version = ?`,
		app, version).Scan(&created, &v.State, &v.Error, &v.Log, &v.Output)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refuse("%s has no version %d", app, version)
	}
	v.Created = time.Unix(created, 0)
	return v, err
}

// unfinished is the version being deployed, or 0.
func unfinished(ctx context.Context, q querier, app string) (n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM versions WHERE app = ? AND state NOT IN ('live', 'failed')`, app).Scan(&n)
	return n, err
}

// audit records an event. With a message it is also sent to the operator, so
// the message must hold nothing but checked app names, user names and numbers.
func (p *Publisher) audit(ctx context.Context, tx *sql.Tx, u User, app, event, detail, message string) error {
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit (time, user, app, event, detail) VALUES (?, ?, ?, ?, ?)`, now, u.ID, app, event, detail); err != nil {
		return err
	}
	p.log.Info("audit", "event", event, "user", u.ID, "name", u.Name, "app", app, "detail", detail)
	if message == "" {
		return nil
	}
	link := p.cfg.PublicURL
	if app != "" && event != "app.deleted" {
		link = p.appURL(app)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO outbox (time, recipient, event, message, url) VALUES (?, 'owner', ?, ?, ?)`, now, event, message, link)
	return err
}

func (p *Publisher) uploadPath(id string) string {
	return filepath.Join(p.cfg.DataDir, "uploads", id+".tar.gz")
}

func (p *Publisher) sourcePath(app string, version int) string {
	return filepath.Join(p.cfg.DataDir, "sources", app, fmt.Sprintf("%d.tar.gz", version))
}

// Sources to keep per app, besides the live version's.
const keepSources = 10

// prune removes the sources of old versions.
func (p *Publisher) prune(ctx context.Context, app string) error {
	var live, last int
	var deleted bool
	if err := p.db.QueryRowContext(ctx, `SELECT live, last, deleted IS NOT NULL FROM apps WHERE name = ?`, app).Scan(&live, &last, &deleted); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(p.cfg.DataDir, "sources", app, "*.tar.gz"))
	var kept []int
	for _, f := range files {
		var n int
		if _, err := fmt.Sscanf(filepath.Base(f), "%d.tar.gz", &n); err == nil {
			kept = append(kept, n)
		}
	}
	// By rank: the numbers can have gaps. The last version may be about to be
	// sent, and isn't the highest if files are left from a newer record.
	slices.Sort(kept)
	for i, n := range kept {
		if deleted || (n != live && n != last && i < len(kept)-keepSources) {
			err = errors.Join(err, os.Remove(p.sourcePath(app, n)))
		}
	}
	return err
}
