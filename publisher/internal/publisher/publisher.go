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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
	"github.com/Tuhis/apps-platform/publisher/internal/relay"
)

type Config struct {
	Name       string // what agents and their users see this as, for example in Claude Code's /mcp
	PublicURL  string // where the console, /mcp and /uploads/ are
	Issuer     string // the OAuth server that agents sign in to
	Scope      string // what they ask it for
	AppsDomain string // apps are <name>.<AppsDomain>
	DataDir    string // for files, shared by all copies of the publisher

	DatabaseURL string // Postgres

	NtfyURL       string // a topic
	NtfyTokenFile string

	LogsURL string // an OTLP collector for apps' logs, or empty

	AccountClient string // the login's client for changing passkeys and passwords, or empty: then the console has no page for it
	KeysClient    string // the login's client for listing one's passkeys, which the registrar does. Or empty: then the page leads to the login's own list

	Access access.Config // where people's roles are

	SecretsPublicKey string // what apps' secrets are sealed for, or empty: then only the worker keeps them

	// All three are optional. Without the key there are no invite links, and
	// without the registrar no accounts for new people.
	InviteKeyFile                  string
	RegistrarURL, RegistrarKeyFile string

	// Optional, and needs the registrar: somebody new chooses a password at the login,
	// which the registrar vouches to for them (docs/24). These are the login's client
	// for the way there and back, and its name for the registrar. Without them, people
	// get a one-time password.
	JoinClient, JoinProvider string

	// Whether the login tells, through the registrar, whom people are
	// (docs/21-people-from-the-login.md), and whether only those email addresses
	// count that it has checked.
	PeopleFromLogin   bool
	CheckedEmailsOnly bool

	WorkerURL                       string
	WorkerCert, WorkerKey, WorkerCA string // files

	// The relay, which creators' computers connect to: where it takes what we tell it,
	// and the address that computers are given. Without it, nobody can connect one.
	// What is in the last file makes the key that they take orders from.
	RelayURL, RelayKeyFile, RelayAddress, OrdersKeyFile string

	// Reach is the way to a creator's computer, by its ID and its identity, or nil
	// if that isn't connected. New sets it if there is a relay.
	Reach func(computer, identity string) http.RoundTripper
}

// User comes from headers that the proxy sets after checking the login.
type User struct{ ID, Name string }

type Publisher struct {
	cfg    Config
	log    *slog.Logger
	db     *sql.DB
	locks  *sql.DB        // connections that each hold a lock
	inner  *sql.DB        // the same, for locks that are taken under another
	worker *workerClient  // the cloud's: see places.go for the others
	access *access.Client // or nil
	sealer *sealer        // or nil: see secrets.go

	registrar *registrar.Client // or nil
	relay     *relay.Client     // or nil

	mu        sync.Mutex
	receiving map[string]int // uploads to this copy at the same time, by user

	leading  atomic.Bool  // see Lead
	workerUp atomic.Int32 // what the leader last found: -1 unknown, 0 or 1

	corrections map[string]correction // by app, of Measure alone
	peaks       map[string]int64      // the same: the memory_peak of the last report

	logBudgets  map[[2]string]logBudget // by app and service, of CollectLogs alone
	logsAt      atomic.Int64            // when it last got lines from every source, in Unix seconds
	logsDropped atomic.Int64

	// What goes on after the request that began it, until Close.
	closing context.Context
	close   context.CancelFunc
	jobs    sync.WaitGroup

	alarmsAlive atomic.Int64 // when the worker's stream last gave a sign of life
	alarmRetry  time.Duration

	secretsDiffer atomic.Int64      // what SendSecrets last found, -1 for unknown
	adoptSaid     map[string]string // by app, what SendSecrets has warned of

	poll       time.Duration
	tendEvery  time.Duration // see TendHomes
	relayEvery time.Duration // see KeepRelay
	// How often to look for a notification to send. Failures slow it down.
	notifyEvery time.Duration
	wait        time.Duration // how long the deploy tool waits
	leadEvery   time.Duration // both to try to lead, and to check that this still does
	accessEvery time.Duration // to look for changes of who can open an app that wait
	accessWait  time.Duration // for another copy of the same app's access

	askLoginEvery time.Duration
	checking      sync.Mutex   // see check
	goneWaiting   atomic.Int64 // what the leader last found: see pauseGone

	// What the leader last found.
	accessWaiting atomic.Int64
	accessDiffers atomic.Int64 // -1 unknown
}

func New(cfg Config, log *slog.Logger) (*Publisher, error) {
	if cfg.Access.URL == "" || cfg.Access.KeyFile == "" { // nobody could do anything
		return nil, errors.New("OpenFGA isn't configured")
	}
	if cfg.PeopleFromLogin && cfg.RegistrarURL == "" {
		return nil, errors.New("only the registrar can ask the login about people, and it isn't configured")
	}
	if cfg.JoinClient != "" && (cfg.JoinProvider == "" || cfg.RegistrarURL == "") {
		return nil, errors.New("only the registrar can vouch for new people, and it or the login's name for it isn't configured")
	}
	var seals *sealer
	if cfg.SecretsPublicKey != "" {
		var err error
		if seals, err = newSealer(cfg.SecretsPublicKey); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"uploads", "sources"} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, d), 0o700); err != nil {
			return nil, err
		}
	}
	db, locks, inner, err := openDB(cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	p := &Publisher{cfg: cfg, log: log, access: access.New(cfg.Access, log), db: db, locks: locks, inner: inner, worker: newWorkerClient(&cfg), sealer: seals, adoptSaid: map[string]string{},
		receiving: map[string]int{}, corrections: map[string]correction{}, peaks: map[string]int64{}, logBudgets: map[[2]string]logBudget{}, poll: time.Second, tendEvery: 30 * time.Second, relayEvery: 10 * time.Second, notifyEvery: 5 * time.Second, wait: 55 * time.Second, leadEvery: 2 * time.Second, accessEvery: 5 * time.Second, accessWait: 6 * time.Second}
	p.alarmRetry = 5 * time.Second
	p.askLoginEvery = askLoginEvery
	if cfg.RegistrarURL != "" {
		p.registrar = registrar.NewClient(cfg.RegistrarURL, cfg.RegistrarKeyFile)
	}
	if cfg.RelayURL != "" {
		p.relay = relay.NewClient(cfg.RelayURL, cfg.RelayKeyFile, cfg.OrdersKeyFile)
		p.cfg.Reach = p.throughRelay
	}
	p.workerUp.Store(-1)
	p.accessDiffers.Store(-1)
	p.closing, p.close = context.WithCancel(context.Background())
	p.secretsDiffer.Store(-1)
	return p, nil
}

func (p *Publisher) Close() error {
	p.close()
	p.jobs.Wait()
	return errors.Join(p.inner.Close(), p.locks.Close(), p.db.Close())
}

// userError is shown to the caller as it is. Anything else is logged, and the
// caller learns only that it happened.
type userError struct {
	text     string
	people   string // the same for someone in the console, if text names an agent's tool
	nameless string // the same without the names of secrets, if text has some: for the operator's pages (D20)
	output   string // from the worker: untrusted
	marked   string // for agents, after the text: what untrusted returned
	limit    string // which limit it is, if it is one: see noted
	status   int    // of HTTP, 400 if 0
	title    string // of the console's page, if it isn't about a failure
	viewer   bool   // refused for being a viewer
}

func (e *userError) Error() string { return e.text }

func refuse(format string, args ...any) error { return &userError{text: fmt.Sprintf(format, args...)} }

// refuseBoth is for what an agent and a person do about it differently.
func refuseBoth(why, agent, person string) error {
	return &userError{text: why + agent, people: why + person}
}

// told turns what went wrong with the worker into something for the caller.
func told(err error) error {
	var w *workerError
	var away *awayError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &away):
		return errors.Join(away.told(), err)
	case errors.As(err, &w):
		return &userError{text: "the app server refused", output: strings.TrimSpace(w.text + "\n\n" + w.output)}
	}
	return errors.Join(refuse("the app server doesn't answer. Try again in a few minutes"), err)
}

var (
	appRE    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`) // as in the worker
	secretRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)         // as in the worker, which also refuses PORT
	idRE     = regexp.MustCompile(`^[0-9a-f]{32}$`)                 // of newToken
	reserved = map[string]bool{"auth": true, "console": true, "publish": true, "www": true, "api": true, "admin": true, "mail": true, "login": true}
)

const (
	maxApps  = 5  // of one user
	maxNames = 50 // of one user, deleted apps included
)

func (p *Publisher) appURL(app string) string { return "https://" + app + "." + p.cfg.AppsDomain }

// takeSlot limits how many uploads and data downloads run at the same time, of
// one user and of all. Each may be large, and slow. Each copy of the publisher
// counts its own.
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
		return nil, refuseBoth(fmt.Sprintf("version %d of %s is still being deployed. ", n, name), "Follow it with get_deployment", "Try again when that is done")
	}
	return a, nil
}

// Seen notes a user's first visit.
func (p *Publisher) Seen(ctx context.Context, u User) error {
	var name string
	err := p.db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = $1 AND removed IS NULL`, u.ID).Scan(&name)
	if err == nil && name == u.Name {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	message := ""
	if err != nil {
		message = p.firstVisit(ctx, u)
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO users (id, name, first_seen) VALUES ($1, $2, $3)
			ON CONFLICT (id) DO UPDATE SET name = excluded.name, first_seen = excluded.first_seen, removed = NULL WHERE users.removed IS NOT NULL`, u.ID, u.Name, time.Now().Unix())
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 1 {
			return p.audit(ctx, tx, u, "", "user.first_signin", u.Name, message)
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET name = $1 WHERE id = $2`, u.Name, u.ID)
		return err
	})
}

// Called notes someone's first and last name, as the login gives them to the
// console. Agents' logins don't bring them.
func (p *Publisher) Called(ctx context.Context, u User, full string) error {
	_, err := p.db.ExecContext(ctx, `UPDATE users SET full_name = $1 WHERE id = $2 AND full_name <> $1`, full, u.ID)
	return err
}

// CreateApp reserves a name. on is where the app will run, or "" for the default.
func (p *Publisher) CreateApp(ctx context.Context, u User, name, on string) (*newPlace, error) {
	where, err := p.placeNew(ctx, u, on)
	if err == nil {
		err = p.createApp(ctx, u, name, where)
	}
	return where, err
}

func (p *Publisher) createApp(ctx context.Context, u User, name string, where *newPlace) error {
	if !appRE.MatchString(name) {
		return refuse("bad app name: 3 to 40 of a-z, 0-9 and -, starting with a letter and not ending with -")
	}
	taken := refuse("the name %s is taken. Choose another", name)
	if reserved[name] {
		return taken
	}
	// Before the lock: see ownApp.
	var owner string
	if err := p.db.QueryRowContext(ctx, `SELECT owner FROM apps WHERE name = $1`, name).Scan(&owner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	} else if err == nil && owner != u.ID {
		return taken
	}
	unlock, err := p.lock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	// Before any place is asked, which can be away or call it unknown.
	if _, err := ownApp(ctx, p.db, u, name); err == nil {
		return refuse("you already have %s", name)
	}
	// The worker may know an app that the record doesn't, such as one from
	// before a restored backup. It must not end up with a new owner.
	there, err := p.worker.apps(ctx)
	if err != nil {
		return told(err)
	}
	if _, ok := there[name]; ok {
		return taken
	}
	if err := where.makeRoomFor(ctx, p, name); err != nil {
		return err
	}
	// OpenFGA may know the name from before a restored backup, so its access is
	// new only with a higher revision than it has. Under the lock, as a comparison
	// may raise that until the app is in the record.
	unlockAccess, err := p.accessLock(ctx, name)
	if errors.Is(err, errLocked) {
		return refuse("another change to %s is under way. Try again in a minute", name)
	} else if err != nil {
		return err
	}
	defer unlockAccess()
	have, err := p.access.App(ctx, name)
	if err != nil {
		return errors.Join(errCantAsk, err)
	}
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		var owner string
		var deleted bool
		err := tx.QueryRowContext(ctx, `SELECT owner, deleted IS NOT NULL FROM apps WHERE name = $1`, name).Scan(&owner, &deleted)
		known := err == nil
		switch {
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		case known && owner != u.ID:
			return taken
		case known && !deleted:
			return refuse("you already have %s", name)
		}
		computer := ""
		if where.home != nil {
			computer = where.home.id
			if err := stillTheirs(ctx, tx, u, computer); err != nil {
				return err
			}
		}
		var apps, atHome, names int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE deleted IS NULL AND computer IS NULL), count(*) FILTER (WHERE deleted IS NULL AND computer IS NOT NULL), count(*) FROM apps WHERE owner = $1`, u.ID).Scan(&apps, &atHome, &names); err != nil {
			return err
		}
		switch {
		case computer != "" && atHome >= maxHomeApps:
			return overLimit("apps on their own computers", "you have %d apps on your own computers, which is the most one person can have there. Delete one first", atHome)
		case computer == "" && apps >= maxApps && where.choice:
			return overLimit("apps at the same time", "you have %d apps in the cloud, which is the most one person can have there. Delete one first", apps)
		case computer == "" && apps >= maxApps:
			return overLimit("apps at the same time", "you have %d apps, which is the most one person can have. Delete one first", apps)
		}
		if !known && names >= maxNames {
			return overLimit("app names", "you have used %d names, which is the most one person can have. Reuse a deleted app's name", names)
		}
		if err := maxCreated.allow(ctx, tx, u); err != nil {
			return err
		}
		rev, err := p.nextRevision(ctx, tx, name, have)
		if err != nil {
			return err
		}
		if known { // the trigger renews the other revisions
			_, err = tx.ExecContext(ctx, `UPDATE apps SET deleted = NULL, created = $1, everyone = false, access_rev = $2, computer = nullif($4, '') WHERE name = $3`, time.Now().Unix(), rev, name, computer)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO apps (name, owner, created, everyone, access_rev, owner_rev, everyone_rev, computer) VALUES ($1, $2, $3, false, $4, $4, $4, nullif($5, ''))`, name, u.ID, time.Now().Unix(), rev, computer)
		}
		if err != nil {
			return err
		}
		return p.audit(ctx, tx, u, name, "app.created", computer, "")
	})
	if err != nil {
		return p.noted(ctx, u, "", err)
	}
	if _, _, err := p.copyLocked(ctx, name); err != nil {
		p.log.Warn("a new app's access waits", "err", err) // the leader goes on, and deploy waits for it
	}
	if where.home != nil {
		p.tellRelayNow(ctx)
	}
	return nil
}

// crashed is the state of an app that the worker gave up on, in other words
// than that of one that the operator stopped.
const crashed = "stopped after crashing too often"

// The other states that aren't in the worker's words.
const (
	stoppedByOperator = "stopped by the operator"
	authorPaused      = "stopped while its author is paused"
	neverDeployed     = "never deployed"
	neverWorked       = "no version has worked yet"
	notOnWorker       = "not on the app server"
	workerAway        = "unknown: the app server doesn't answer"
)

// Status is an app as list_apps shows it.
type Status struct {
	App
	Computer string    // where it runs, or "" for the cloud: an ID
	home     *computer // that one, or nil
	State    string    // what the worker says
	Latest   *Version
	Versions []int    // those that rollback can use
	Secrets  []string // names
	Use      *AppUse  // nil if the worker didn't say
	Away     bool     // the worker didn't answer, so Versions and Secrets aren't known

	SecretsNote  string // if the app server doesn't have the same
	SecretsError string // why it can't open them: untrusted
	sealed       bool   // the database has them, so Secrets is known also if Away
	unconfirmed  bool   // something was adopted, and the worker may have other values yet
	paused       bool   // its author is
	there        workerApp
}

// Apps also returns what they use together, or nil if the worker didn't say.
func (p *Publisher) Apps(ctx context.Context, u User) ([]Status, *Together, error) {
	all, _, use, _, err := p.statuses(ctx, "owner = $1", u.ID)
	if err != nil {
		return nil, nil, err
	}
	t, err := p.together(ctx, u, all, use)
	return all, t, err
}

// statuses are the apps that a condition of ours picks. It also returns what
// the cloud's worker has, whoever's it is, or why that isn't known, and the use
// there. The computers of these apps are asked too, and no others.
func (p *Publisher) statuses(ctx context.Context, which string, args ...any) (all []Status, there map[string]workerApp, use *usage, workerErr, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name, owner, coalesce(computer, ''), stopped, `+ownerPaused+`, live, last, `+newest+` FROM apps WHERE deleted IS NULL AND `+which+` ORDER BY name`, args...)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer rows.Close()
	var computers []string
	for rows.Next() {
		var s Status
		if err := rows.Scan(&s.Name, &s.Owner, &s.Computer, &s.Stopped, &s.paused, &s.Live, &s.Last, &s.Newest); err != nil {
			return nil, nil, nil, nil, err
		}
		all = append(all, s)
		if s.Computer != "" && !slices.Contains(computers, s.Computer) {
			computers = append(computers, s.Computer)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, nil, nil, err
	}
	homes, err := p.homes(ctx, computers)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	state, workerErr := p.worker.state(ctx)
	if workerErr != nil {
		p.log.Warn("asking the worker for its apps", "err", workerErr)
		state = &workerState{}
	}
	there = state.apps
	var saved map[string]*savedSet
	if p.sealer != nil && len(all) > 0 || len(computers) > 0 {
		names := []string{}
		for _, s := range all {
			if p.sealer != nil || s.Computer != "" {
				names = append(names, s.Name)
			}
		}
		if saved, err = p.savedSecrets(ctx, names...); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	use = &usage{}
	if workerErr == nil && len(all) > 0 {
		use = p.usage(ctx)
	}
	for i := range all {
		s := &all[i]
		// Only where it runs counts. Whatever others say about it is left out.
		state, use, away := state, use, workerErr != nil
		if s.Computer != "" {
			delete(there, s.Name)
			h := homes[s.Computer]
			s.home, state, use, away = h.home, h.state, h.use, h.err != nil
		}
		s.Use, s.Away = use.Apps[s.Name], away
		if s.Newest > 0 {
			if s.Latest, err = getVersion(ctx, p.db, s.Name, s.Newest); err != nil {
				return nil, nil, nil, nil, err
			}
		}
		w, ok := state.apps[s.Name]
		switch {
		case s.Stopped:
			s.State = stoppedByOperator
		case s.paused:
			s.State = authorPaused
		case s.Newest == 0:
			s.State = neverDeployed
		case away:
			s.State = workerAway
		case !ok && s.Live == 0: // it first hears of an app when it gets the first version
			s.State = neverWorked
		case !ok:
			s.State = notOnWorker
		case s.Use != nil && s.Use.Crashed:
			s.State = crashed
		case w.State == "new" && s.Live != 0: // it may have been given secrets already
			s.State = notOnWorker
		case w.State == "new":
			s.State = neverWorked
		default:
			s.State = w.State
		}
		s.there = w
		s.Versions, s.Secrets, s.SecretsError = w.Versions, w.Secrets, w.SecretsError
		if ours := saved[s.Name]; ours != nil {
			if ok {
				s.SecretsNote = state.secretsNote(s.Name, ours)
			}
			s.unconfirmed = ours.unconfirmed
			if s.sealed = ours.Revision > 0; s.sealed {
				s.Secrets = ours.names()
				if state.mustAdopt(s.Name, ours) {
					s.Secrets = slices.Compact(slices.Sorted(slices.Values(append(s.Secrets, w.Secrets...))))
				}
			}
		}
		// They differ only if an answer from the worker got lost.
		if w.Current > 0 && w.Current <= s.Last {
			s.Live = w.Current
		}
	}
	return all, there, use, workerErr, nil
}

func (p *Publisher) Logs(ctx context.Context, u User, app string, lines int) (string, error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return "", err
	}
	if lines <= 0 {
		lines = 100
	}
	s, err := p.at(ctx, app).logs(ctx, app, min(lines, 1000))
	return s, told(err)
}

// Rollback changes the code only. The data stays as it is.
func (p *Publisher) Rollback(ctx context.Context, u User, app string, version int) error {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return err
	}
	unlock, err := p.lock(ctx, app)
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
	// Recorded first: one that fails has restarted the app too.
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := maxRolledBack.allow(ctx, tx, u); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, maxRolledBack.event, fmt.Sprintf("to version %d", version), "")
	}); err != nil {
		return p.noted(ctx, u, app, err)
	}
	if err := p.at(ctx, app).rollback(ctx, app, version); isStatus(err, http.StatusNotFound) {
		return refuseBoth(fmt.Sprintf("the app server no longer has version %d. ", version), fmt.Sprintf("To build it again, call put_files with base_version %d and no files, then deploy", version), "Your agent can build it again from its source, if that is still kept")
	} else if err != nil {
		return told(err)
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET live = $1 WHERE name = $2`, version, app); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, "app.rolled_back", fmt.Sprintf("to version %d", version), "")
	})
}

// StartApp starts an app again that was stopped after crashing. What runs
// already needs no start, and one by the operator isn't the author's to undo.
func (p *Publisher) StartApp(ctx context.Context, u User, app string) error {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return err
	}
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := changeable(ctx, p.db, u, app); err != nil {
		return err
	}
	use, err := p.at(ctx, app).usage(ctx)
	if err != nil {
		return told(err)
	}
	if use == nil || use.Apps[app] == nil || !use.Apps[app].Crashed {
		return refuseBoth(app+" wasn't stopped after crashing, so there is nothing to start. ", "list_apps shows its state", "Its page shows how it is now")
	}
	ctx = context.WithoutCancel(ctx)
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		// Again: the operator needs no lock to stop it.
		if _, err := changeable(ctx, tx, u, app); err != nil {
			return err
		}
		if err := maxStarted.allow(ctx, tx, u); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, maxStarted.event, "", "")
	}); err != nil {
		return p.noted(ctx, u, app, err)
	}
	return told(p.at(ctx, app).start(ctx, app))
}

func (p *Publisher) DeleteApp(ctx context.Context, u User, app string) error {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return err
	}
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := changeable(ctx, p.db, u, app); err != nil {
		return err
	}
	return p.remove(context.WithoutCancel(ctx), u, app, fmt.Sprintf("%s deleted %s", u.Name, app), false)
}

// remove needs the app's lock. The operator gets the message if they were told
// that the app was published, or always.
func (p *Publisher) remove(ctx context.Context, u User, app, message string, always bool) error {
	var recorded bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM apps WHERE name = $1 AND deleted IS NULL)`, app).Scan(&recorded); err != nil {
		return err
	}
	if !recorded {
		// Only the audit log will tell that there was one, so it comes first: an
		// attempt too many in it does no harm.
		if there, err := p.worker.apps(ctx); err != nil {
			return told(err)
		} else if _, ok := there[app]; !ok {
			return refuse("there is no app called %q", app)
		}
		if err := inTx(ctx, p.db, func(tx *sql.Tx) error { return p.audit(ctx, tx, u, app, "app.deleted", "", message) }); err != nil {
			return err
		}
	}
	// Then on the worker: if the record can't be written after that, deleting
	// again works. A computer that is away is told when it is back.
	away := (*awayError)(nil)
	pl := p.at(ctx, app)
	atHome := pl.home != nil
	if err := pl.delete(ctx, app); err != nil && !isStatus(err, http.StatusNotFound) && !errors.As(err, &away) {
		return told(err)
	}
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		var announced bool
		if err := tx.QueryRowContext(ctx, `SELECT announced FROM apps WHERE name = $1`, app).Scan(&announced); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		} else if !announced && !always {
			message = ""
		}
		for _, q := range []string{
			`UPDATE apps SET deleted = unixepoch(), live = 0, announced = false, stopped = false, paused_ran = false, memory_mb = NULL, milli_cpu = NULL, data_mb = NULL WHERE name = $1`,
			`DELETE FROM versions WHERE app = $1`,
			`DELETE FROM uploads WHERE app = $1`,
			`DELETE FROM downloads WHERE app = $1`,
			`DELETE FROM points WHERE app = $1`,
			`DELETE FROM hits WHERE app = $1`,
		} {
			if _, err := tx.ExecContext(ctx, q, app); err != nil {
				return err
			}
		}
		if !recorded {
			return nil
		}
		return p.audit(ctx, tx, u, app, "app.deleted", "", message)
	}); err != nil {
		return err
	}
	if atHome {
		p.tellRelayNow(ctx)
	}
	if _, _, err := p.copyAccess(ctx, app); err != nil {
		p.log.Warn("a deleted app's access waits to be removed", "err", err)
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
	if !validSecretName(name) {
		return "", refuse("bad secret name: capital letters, digits and _, starting with a letter, and not PORT")
	}
	if a.Newest == 0 {
		pl, err := p.placeOf(ctx, app)
		if err != nil {
			return "", err
		}
		if pl.sealer != nil {
			return p.secretLink(app, name), nil
		}
		return "", refuse("deploy %s once first, even if it can't start without the secret. The app server has no place for it before that", app)
	}
	return p.secretLink(app, name), nil
}

func (p *Publisher) secretLink(app, name string) string {
	return p.cfg.PublicURL + "/apps/" + url.PathEscape(app) + "/secrets/" + url.PathEscape(name)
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

// needRoom refuses new files before the disk is full.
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
