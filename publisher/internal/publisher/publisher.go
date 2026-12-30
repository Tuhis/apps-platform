package publisher

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type Config struct {
	Name       string // what agents and their users see this as, for example in Claude Code's /mcp
	PublicURL  string // where the console, /mcp and /uploads/ are
	Issuer     string // the OAuth server that agents sign in to
	Scope      string // what they ask it for
	AppsDomain string // apps are <name>.<AppsDomain>
	DataDir    string

	CodeClientID     string // the OAuth client for Claude Code, for the console
	CodeCallbackPort string // the port in that client's redirect address
	WebClientID      string // the one for claude.ai and Claude Desktop

	NtfyURL       string // a topic
	NtfyTokenFile string

	LogsURL string // an OTLP collector for apps' logs, or empty

	WorkerURL                       string
	WorkerCert, WorkerKey, WorkerCA string // files
}

// User comes from headers that the proxy sets after checking the login.
type User struct{ ID, Name string }

type Publisher struct {
	cfg    Config
	log    *slog.Logger
	db     *sql.DB
	worker *workerClient

	// Held while an app changes on the worker, so that two changes can't
	// leave the record saying something else than what runs.
	mu   sync.Mutex
	busy map[string]bool

	receiving map[string]int // uploads at the same time, by user
	running   sync.WaitGroup // deployments being followed
	workerUp  atomic.Bool

	rebuilding sync.Mutex

	logBudgets  map[[2]string]logBudget // by app and service, of CollectLogs alone
	logsAt      atomic.Int64            // when it last got lines from every source, in Unix seconds
	logsDropped atomic.Int64

	poll time.Duration
	// How often to look for a notification to send. Failures slow it down.
	notifyEvery time.Duration
	wait        time.Duration // how long the deploy tool waits
}

func New(cfg Config, log *slog.Logger) (*Publisher, error) {
	for _, d := range []string{"uploads", "sources"} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, d), 0o700); err != nil {
			return nil, err
		}
	}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	p := &Publisher{cfg: cfg, log: log, db: db, worker: newWorkerClient(&cfg), busy: map[string]bool{},
		receiving: map[string]int{}, logBudgets: map[[2]string]logBudget{}, poll: time.Second, notifyEvery: 5 * time.Second, wait: 55 * time.Second}
	p.logsAt.Store(time.Now().Unix())
	return p, nil
}

func (p *Publisher) Close() error { return p.db.Close() }

// userError is shown to the caller as it is. Anything else is logged, and the
// caller learns only that it happened.
type userError struct {
	text   string
	output string // from the worker: untrusted
}

func (e *userError) Error() string { return e.text }

func refuse(format string, args ...any) error { return &userError{text: fmt.Sprintf(format, args...)} }

// told turns what went wrong with the worker into something for the caller.
func told(err error) error {
	var w *workerError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &w):
		return &userError{text: "the app server refused", output: strings.TrimSpace(w.text + "\n\n" + w.output)}
	}
	return errors.Join(refuse("the app server doesn't answer. Try again in a few minutes"), err)
}

var (
	appRE    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`) // as in the worker
	secretRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)         // as in the worker, which also refuses PORT
	reserved = map[string]bool{"auth": true, "console": true, "publish": true, "www": true, "api": true, "admin": true, "mail": true, "login": true}
)

const (
	maxApps  = 5  // of one user
	maxNames = 50 // of one user, deleted apps included
)

func (p *Publisher) appURL(app string) string { return "https://" + app + "." + p.cfg.AppsDomain }

// lock keeps other changes off an app. It doesn't wait: the caller is an agent
// that can try again.
func (p *Publisher) lock(app string) (unlock func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy[app] {
		return nil, refuse("another change to %s is under way. Try again in a minute", app)
	}
	p.busy[app] = true
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.busy, app)
	}, nil
}

// takeSlot limits how many uploads and data downloads run at the same time, of
// one user and of all. Each may be large, and slow.
func (p *Publisher) takeSlot(user string) (free func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	all := 0
	for _, n := range p.receiving {
		all += n
	}
	if p.receiving[user] >= 2 || all >= 8 {
		return nil, refuse("too many uploads and downloads at the same time. Try the same again in a minute")
	}
	p.receiving[user]++
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.receiving[user]--; p.receiving[user] == 0 {
			delete(p.receiving, user)
		}
	}, nil
}

// changeable is ownApp for a change: not while a version is being deployed,
// and not if the operator stopped the app.
func changeable(ctx context.Context, q querier, u User, name string) (*App, error) {
	a, err := ownApp(ctx, q, u, name)
	if err != nil {
		return nil, err
	}
	if a.Stopped {
		return nil, refuse("the operator has stopped %s. Ask them about it", name)
	}
	if n, err := unfinished(ctx, q, name); err != nil {
		return nil, err
	} else if n != 0 {
		return nil, refuse("version %d of %s is still being deployed. Follow it with get_deployment", n, name)
	}
	return a, nil
}

// Seen notes a user's first visit.
func (p *Publisher) Seen(ctx context.Context, u User) error {
	var name string
	err := p.db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, u.ID).Scan(&name)
	if err == nil && name == u.Name {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO users (id, name, first_seen) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, u.ID, u.Name, time.Now().Unix())
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 1 {
			return p.audit(ctx, tx, u, "", "user.first_signin", u.Name, u.Name+" signed in for the first time")
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ?`, u.Name, u.ID)
		return err
	})
}

// limit records that a user ran into a limit, and tells the operator at most
// once a day per app.
func (p *Publisher) limit(ctx context.Context, u User, app string, reason error) error {
	err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		var today int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE event = 'limit.reached' AND app = ? AND user = ? AND time > ?`,
			app, u.ID, time.Now().Add(-24*time.Hour).Unix()).Scan(&today); err != nil || today > 0 {
			return err
		}
		where := ""
		if app != "" {
			where = " with " + app
		}
		return p.audit(ctx, tx, u, app, "limit.reached", reason.Error(), u.Name+" reached a limit"+where)
	})
	if err != nil {
		p.log.Error("recording a limit", "err", err)
	}
	return reason
}

func (p *Publisher) CreateApp(ctx context.Context, u User, name string) error {
	if !appRE.MatchString(name) {
		return refuse("bad app name: 3 to 40 of a-z, 0-9 and -, starting with a letter and not ending with -")
	}
	taken := refuse("the name %s is taken. Choose another", name)
	if reserved[name] {
		return taken
	}
	// Before the lock: see ownApp.
	var owner string
	if err := p.db.QueryRowContext(ctx, `SELECT owner FROM apps WHERE name = ?`, name).Scan(&owner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	} else if err == nil && owner != u.ID {
		return taken
	}
	unlock, err := p.lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	// The worker may know an app that the record doesn't, such as one from
	// before a restored backup. It must not end up with a new owner.
	there, err := p.worker.apps(ctx)
	if err != nil {
		return told(err)
	}
	if _, ok := there[name]; ok {
		if _, err := ownApp(ctx, p.db, u, name); err == nil {
			return refuse("you already have %s", name)
		}
		return taken
	}
	var full error
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		var owner string
		var deleted bool
		err := tx.QueryRowContext(ctx, `SELECT owner, deleted IS NOT NULL FROM apps WHERE name = ?`, name).Scan(&owner, &deleted)
		known := err == nil
		switch {
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		case known && owner != u.ID:
			return taken
		case known && !deleted:
			return refuse("you already have %s", name)
		}
		var apps, names int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE deleted IS NULL), count(*) FROM apps WHERE owner = ?`, u.ID).Scan(&apps, &names); err != nil {
			return err
		}
		if apps >= maxApps {
			full = refuse("you have %d apps, which is the most one person can have. Delete one first", apps)
			return full
		}
		if !known && names >= maxNames {
			full = refuse("you have used %d names, which is the most one person can have. Reuse a deleted app's name", names)
			return full
		}
		if known {
			_, err = tx.ExecContext(ctx, `UPDATE apps SET deleted = NULL, created = ? WHERE name = ?`, time.Now().Unix(), name)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO apps (name, owner, created) VALUES (?, ?, ?)`, name, u.ID, time.Now().Unix())
		}
		if err != nil {
			return err
		}
		return p.audit(ctx, tx, u, name, "app.created", "", "")
	})
	if full != nil {
		return p.limit(ctx, u, "", full)
	}
	return err
}

// Status is an app as list_apps shows it.
type Status struct {
	App
	State    string // what the worker says
	Latest   *Version
	Versions []int    // those that rollback can use
	Secrets  []string // names
}

func (p *Publisher) Apps(ctx context.Context, u User) ([]Status, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name, stopped, live, last, `+newest+` FROM apps WHERE owner = ? AND deleted IS NULL ORDER BY name`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Status
	for rows.Next() {
		s := Status{App: App{Owner: u.ID}}
		if err := rows.Scan(&s.Name, &s.Stopped, &s.Live, &s.Last, &s.Newest); err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	there, workerErr := p.worker.apps(ctx)
	if workerErr != nil {
		p.log.Warn("asking the worker for its apps", "err", workerErr)
	}
	for i := range all {
		s := &all[i]
		if s.Newest > 0 {
			if s.Latest, err = getVersion(ctx, p.db, s.Name, s.Newest); err != nil {
				return nil, err
			}
		}
		w, ok := there[s.Name]
		switch {
		case s.Stopped:
			s.State = "stopped by the operator"
		case s.Newest == 0:
			s.State = "never deployed"
		case workerErr != nil:
			s.State = "unknown: the app server doesn't answer"
		case !ok:
			s.State = "not on the app server"
		case w.State == "new":
			s.State = "no version has worked yet"
		default:
			s.State = w.State
		}
		s.Versions, s.Secrets = w.Versions, w.Secrets
		// They differ only if an answer from the worker got lost.
		if w.Current > 0 && w.Current <= s.Last {
			s.Live = w.Current
		}
	}
	return all, nil
}

func (p *Publisher) Logs(ctx context.Context, u User, app string, lines int) (string, error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return "", err
	}
	if lines <= 0 {
		lines = 100
	}
	s, err := p.worker.logs(ctx, app, min(lines, 1000))
	return s, told(err)
}

// Rollback changes the code only. The data stays as it is.
func (p *Publisher) Rollback(ctx context.Context, u User, app string, version int) error {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return err
	}
	unlock, err := p.lock(app)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := changeable(ctx, p.db, u, app); err != nil {
		return err
	}
	if _, err := getVersion(ctx, p.db, app, version); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if err := p.worker.rollback(ctx, app, version); isStatus(err, http.StatusNotFound) {
		return refuse("the app server no longer has version %d. To build it again, call put_files with base_version %d and no files, then deploy", version, version)
	} else if err != nil {
		return told(err)
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET live = ? WHERE name = ?`, version, app); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, "app.rolled_back", fmt.Sprintf("to version %d", version), "")
	})
}

func (p *Publisher) DeleteApp(ctx context.Context, u User, app string) error {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return err
	}
	unlock, err := p.lock(app)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := changeable(ctx, p.db, u, app); err != nil {
		return err
	}
	return p.remove(context.WithoutCancel(ctx), u, app, fmt.Sprintf("%s deleted %s", u.Name, app))
}

// remove needs the app's lock.
func (p *Publisher) remove(ctx context.Context, u User, app, message string) error {
	// First on the worker: if the record can't be written after that, deleting
	// again works.
	err := p.worker.delete(ctx, app)
	unknown := isStatus(err, http.StatusNotFound)
	if err != nil && !unknown {
		return told(err)
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if unknown {
			var recorded bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM apps WHERE name = ? AND deleted IS NULL)`, app).Scan(&recorded); err != nil {
				return err
			} else if !recorded {
				return refuse("there is no app called %q", app)
			}
		}
		for _, q := range []string{
			`UPDATE apps SET deleted = unixepoch(), live = 0, announced = 0, stopped = 0 WHERE name = ?`,
			`DELETE FROM versions WHERE app = ?`,
			`DELETE FROM uploads WHERE app = ?`,
			`DELETE FROM downloads WHERE app = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, app); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, u, app, "app.deleted", "", message)
	}); err != nil {
		return err
	}
	if err := p.prune(ctx, app); !errors.Is(err, sql.ErrNoRows) { // only the worker knew it
		return err
	}
	return nil
}

// RequestSecret returns the page where the owner types the value. It never
// passes through the agent.
func (p *Publisher) RequestSecret(ctx context.Context, u User, app, name string) (string, error) {
	a, err := ownApp(ctx, p.db, u, app)
	if err != nil {
		return "", err
	}
	if !secretRE.MatchString(name) || name == "PORT" {
		return "", refuse("bad secret name: capital letters, digits and _, starting with a letter, and not PORT")
	}
	if a.Newest == 0 {
		return "", refuse("deploy %s once first, even if it can't start without the secret. The app server has no place for it before that", app)
	}
	return p.cfg.PublicURL + "/apps/" + url.PathEscape(app) + "/secrets/" + url.PathEscape(name), nil
}

// newToken returns a public ID and a secret token. Only the token's hash is
// stored.
func newToken() (id, token string, hash []byte) {
	b := make([]byte, 48)
	rand.Read(b)
	token = hex.EncodeToString(b[16:])
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(b[:16]), token, h[:]
}

// needRoom refuses new files before the disk is full: the database is on it.
func (p *Publisher) needRoom() error {
	var s syscall.Statfs_t
	if err := syscall.Statfs(p.cfg.DataDir, &s); err != nil {
		return err
	}
	if s.Bavail < s.Blocks/10 {
		p.log.Error("the disk is almost full")
		return refuse("the publisher's disk is almost full. The operator has to make room")
	}
	return nil
}
