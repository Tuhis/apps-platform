package publisher

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// An app runs in the cloud, which is the platform's own worker, or on a computer
// of its author's (docs/20-home-apps.md). Each app's orders go only to the place
// that the record has for it, and only that place is asked about it. So a computer
// that lies, hangs or is away can do that only to the apps placed there.

// computer is one that a creator connected.
type computer struct {
	id, owner, name string
	key             string    // what its apps' secrets are sealed for
	identity        string    // with which it proves who it is, in base64. Empty for none
	seen            time.Time // when it last answered. Zero for never
	said            claims    // then
	cutOff          bool
}

// claims are what a computer says about itself. It is for its owner to read, and
// nothing is decided by it.
type claims struct {
	Version  string         `json:"version,omitempty"`   // empty if it hasn't said anything yet
	Open     bool           `json:"open,omitempty"`      // its owner turned the firewall rule off for apps
	Problem  string         `json:"problem,omitempty"`   // why it runs no apps
	Each     Limits         `json:"each"`                // of one app
	MemoryMB int64          `json:"memory_mb,omitempty"` // for all of them together
	Waiting  string         `json:"waiting,omitempty"`   // a newer version, as its owner turned updates off
	Failed   string         `json:"failed,omitempty"`    // why the last update wasn't taken
	Opened   map[string]int `json:"opened,omitempty"`    // by app: devices and ports that its owner lets it reach
}

// opens says what an app can reach in the home network, or nothing. who begins
// the sentence.
func (c *computer) opens(app, who string) string {
	switch n := c.said.Opened[app]; {
	case c.said.Open:
		return who + " can reach everything in the home network that the computer " + c.name + " can: its owner turned the firewall rule off there"
	case n > 0:
		return who + " can reach " + numbered(n, "address", "addresses") + " in the home network of the computer " + c.name + ", as its owner allowed there"
	}
	return ""
}

// place is where an app runs.
type place struct {
	*workerClient
	sealer *sealer   // for the secrets of apps there, or nil: see secrets.go
	home   *computer // nil for the cloud
}

// name is for the middle of a sentence.
func (p *place) name() string {
	if p.home == nil {
		return "the app server"
	}
	return "the computer " + p.home.name
}

// awayError is a computer that doesn't answer.
type awayError struct {
	home *computer
	err  error // or nil, if it isn't connected
}

func (e *awayError) Error() string {
	text := "the computer " + e.home.name + " doesn't answer"
	if e.err != nil {
		text += ": " + e.err.Error()
	}
	return text
}

func (e *awayError) Unwrap() error { return e.err }

// told is for whoever wanted something from it.
func (e *awayError) told() error {
	if e.home.cutOff {
		return refuse("the computer %s, where this app runs, was cut off. The app can only be deleted", e.home.name)
	}
	return refuse("the computer %s, where this app runs, doesn't answer. %s. Try again when it is on and connected", e.home.name, e.home.lastSeen())
}

func (c *computer) lastSeen() string {
	if c.seen.IsZero() {
		return "It has never answered"
	}
	return "It last answered at " + c.seen.UTC().Format(timeFormat)
}

var errCutOff = errors.New("the computer was cut off")

// awayFor is how long a deployment waits for a computer that is away.
const awayFor = time.Hour

// answersLately is when a computer counts as there without asking it.
const answersLately = 2 * time.Minute

func (p *Publisher) cloud() *place { return &place{workerClient: p.worker, sealer: p.sealer} }

// homeOf is a computer as a place.
func (p *Publisher) homeOf(c *computer) (*place, error) {
	s, err := newSealer(c.key)
	if err != nil {
		return nil, fmt.Errorf("the key of computer %s is none", c.id)
	}
	client := &workerClient{base: "http://home", home: c}
	if reach := p.cfg.Reach; reach != nil {
		if by := reach(c.id, c.identity); by != nil {
			client.http = &http.Client{Transport: by, CheckRedirect: noRedirect}
		}
	}
	return &place{client, s, c}, nil
}

// placeOf finds where an app runs, also one that was deleted. A computer that is
// cut off has no identity, so nothing reaches it, whatever the relay knows.
func (p *Publisher) placeOf(ctx context.Context, app string) (*place, error) {
	c := &computer{}
	var seen int64
	var said []byte
	err := p.db.QueryRowContext(ctx, `SELECT id, c.owner, c.name, c.key, CASE WHEN c.cut_off IS NULL THEN coalesce(c.identity, '') ELSE '' END, c.seen, c.said, c.cut_off IS NOT NULL FROM apps JOIN computers AS c ON c.id = computer WHERE apps.name = $1`, app).Scan(&c.id, &c.owner, &c.name, &c.key, &c.identity, &seen, &said, &c.cutOff)
	if errors.Is(err, sql.ErrNoRows) {
		return p.cloud(), nil
	} else if err != nil {
		return nil, err
	}
	if seen > 0 {
		c.seen = time.Unix(seen, 0)
	}
	if err := c.remembers(said); err != nil {
		return nil, err
	}
	return p.homeOf(c)
}

// remembers reads what the database has of its words.
func (c *computer) remembers(said []byte) error {
	if said == nil {
		return nil
	}
	return json.Unmarshal(said, &c.said)
}

// at is placeOf for one order. If the place isn't known, the order fails.
func (p *Publisher) at(ctx context.Context, app string) *place {
	pl, err := p.placeOf(ctx, app)
	if err != nil {
		return &place{workerClient: &workerClient{broken: err}}
	}
	return pl
}

// computers are those that may be used. which is a condition of ours.
func (p *Publisher) computers(ctx context.Context, which string, args ...any) ([]*computer, error) {
	return p.allComputers(ctx, "cut_off IS NULL AND "+which, args...)
}

// allComputers has those that were cut off too.
func (p *Publisher) allComputers(ctx context.Context, which string, args ...any) ([]*computer, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, owner, name, key, coalesce(identity, ''), seen, said, cut_off IS NOT NULL FROM computers WHERE `+which+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []*computer
	for rows.Next() {
		c := &computer{}
		var seen int64
		var said []byte
		if err := rows.Scan(&c.id, &c.owner, &c.name, &c.key, &c.identity, &seen, &said, &c.cutOff); err != nil {
			return nil, err
		}
		if err := c.remembers(said); err != nil {
			return nil, err
		}
		if seen > 0 {
			c.seen = time.Unix(seen, 0)
		}
		all = append(all, c)
	}
	return all, rows.Err()
}

// homeState is what a computer says now.
type homeState struct {
	*place
	state *workerState // empty if it is away
	use   *usage
	err   error
}

// homes asks computers, by ID, all at the same time. One that hangs is given up
// after a few seconds, as a person waits for the page. One that was cut off isn't
// asked, and its err says so.
func (p *Publisher) homes(ctx context.Context, ids []string) (map[string]*homeState, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	found, err := p.allComputers(ctx, "id = ANY($1)", ids)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	all := map[string]*homeState{}
	var asking sync.WaitGroup
	for _, c := range found {
		pl, err := p.homeOf(c)
		if err != nil {
			return nil, err
		}
		h := &homeState{place: pl, state: &workerState{}, use: &usage{}}
		all[c.id] = h
		if c.cutOff {
			h.err = errCutOff
			continue
		}
		asking.Go(func() {
			state, err := pl.state(ctx)
			if err != nil {
				h.err = err
				return
			}
			h.state, c.said = state, state.said
			if use, err := pl.usage(ctx); err == nil && use != nil {
				h.use = use
			}
		})
	}
	asking.Wait()
	return all, nil
}

// TendHomes does for each computer, twice a minute, what the leader does for the
// cloud, until ctx ends. They don't wait for each other.
func (p *Publisher) TendHomes(ctx context.Context) {
	var mu sync.Mutex
	busy := map[string]bool{}
	peaks := map[string]map[string]int64{} // of remember, by computer
	var running sync.WaitGroup
	defer running.Wait()
	for {
		all, err := p.computers(ctx, "true")
		if err != nil && ctx.Err() == nil {
			p.log.Warn("looking for computers", "err", err)
		}
		for _, c := range all {
			mu.Lock()
			if busy[c.id] {
				mu.Unlock()
				continue
			}
			busy[c.id] = true
			its := peaks[c.id]
			mu.Unlock()
			running.Go(func() {
				now, err := p.tendHome(ctx, c, its)
				if away := (*awayError)(nil); err != nil && ctx.Err() == nil && !errors.As(err, &away) {
					p.log.Warn("tending a computer", "computer", c.id, "err", err)
				}
				mu.Lock()
				defer mu.Unlock()
				delete(busy, c.id)
				peaks[c.id] = now
			})
		}
		if !pause(ctx, p.tendEvery) {
			return
		}
	}
}

// placed are the apps that the record has on a computer.
func (p *Publisher) placed(ctx context.Context, id string) (map[string]bool, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name FROM apps WHERE computer = $1 AND deleted IS NULL`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]bool{}
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return nil, err
		}
		all[app] = true
	}
	return all, rows.Err()
}

// tendHome brings a computer what it missed: deletions, what is
// stopped, and secrets. It also writes down what its apps use. It returns the
// peaks for the next time.
func (p *Publisher) tendHome(ctx context.Context, c *computer, peaks map[string]int64) (map[string]int64, error) {
	pl, err := p.homeOf(c)
	if err != nil {
		return peaks, err
	}
	w, err := pl.state(ctx)
	if err != nil {
		return peaks, err
	}
	heard, err := json.Marshal(w.said)
	if err != nil {
		return peaks, err
	}
	if _, err := p.db.ExecContext(ctx, `UPDATE computers SET seen = $1, said = $2 WHERE id = $3`, time.Now().Unix(), heard, c.id); err != nil {
		return peaks, err
	}
	failed := p.removeLeftovers(ctx, pl)
	apps, err := p.placed(ctx, c.id)
	if err != nil {
		return peaks, errors.Join(failed, err)
	}
	failed = errors.Join(failed, p.stopAndStart(ctx, pl, w.apps))
	saved, err := p.savedSecrets(ctx, slices.AppendSeq([]string{}, maps.Keys(apps))...)
	if err != nil {
		return peaks, errors.Join(failed, err)
	}
	for app, ours := range saved {
		if there, known := w.apps[app]; known && there.wants(ours) {
			if err := p.catchUp(ctx, app, false); err != nil && !errors.Is(err, errLocked) {
				failed = errors.Join(failed, fmt.Errorf("%s: %w", app, err))
			}
		}
	}
	use, err := pl.usage(ctx)
	if err != nil || use == nil {
		return peaks, errors.Join(failed, err)
	}
	maps.DeleteFunc(use.Apps, func(app string, _ *AppUse) bool { _, ok := apps[app]; return !ok })
	now, err := p.remember(ctx, use, peaks)
	return now, errors.Join(failed, err)
}

// removeLeftovers deletes from a computer the apps that were deleted here. The
// database notes them by itself: see the migration.
func (p *Publisher) removeLeftovers(ctx context.Context, pl *place) error {
	rows, err := p.db.QueryContext(ctx, `SELECT app FROM computer_leftovers WHERE computer = $1 ORDER BY app`, pl.home.id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var app string
		if err := rows.Scan(&app); err != nil {
			return err
		}
		all = append(all, app)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failed error
	for _, app := range all {
		failed = errors.Join(failed, p.removeLeftover(ctx, pl, app))
	}
	return failed
}

func (p *Publisher) removeLeftover(ctx context.Context, pl *place, app string) error {
	unlock, err := p.tryLock(ctx, "app "+app)
	if errors.Is(err, errLocked) {
		return nil // next time
	} else if err != nil {
		return err
	}
	defer unlock()
	return p.removeLeftoverLocked(ctx, pl, app)
}

// removeLeftoverLocked needs the app's lock.
func (p *Publisher) removeLeftoverLocked(ctx context.Context, pl *place, app string) error {
	// Again, now that nothing else changes it: the name may be in use there again.
	var still bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM computer_leftovers WHERE computer = $1 AND app = $2)
		AND NOT EXISTS (SELECT 1 FROM apps WHERE computer = $1 AND name = $2 AND deleted IS NULL)`, pl.home.id, app).Scan(&still); err != nil || !still {
		return err
	}
	if err := pl.delete(ctx, app); err != nil && !isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("deleting %s: %w", app, err)
	}
	_, err := p.db.ExecContext(ctx, `DELETE FROM computer_leftovers WHERE computer = $1 AND app = $2`, pl.home.id, app)
	return err
}

// gaveUp says why a deployment to a computer that doesn't answer is over, or "".
func (p *Publisher) gaveUp(ctx context.Context, app string, version int, err error) string {
	away := (*awayError)(nil)
	if !errors.As(err, &away) {
		return ""
	}
	var since int64
	if err := p.db.QueryRowContext(ctx, `SELECT greatest(created, $3) FROM versions WHERE app = $1 AND version = $2`, app, version, away.home.seen.Unix()).Scan(&since); err != nil ||
		time.Since(time.Unix(since, 0)) < awayFor {
		return ""
	}
	return fmt.Sprintf("the computer %s didn't answer for an hour. Deploy again when it is on and connected", away.home.name)
}

// Where new apps run.

const (
	theCloud    = "cloud" // what an agent calls it. No computer can have the name
	maxHomeApps = 10      // of one user, on all their computers together
)

// defaultOf is the computer among theirs where someone's new apps run, or nil for
// the cloud. lost is the one that it was until it was cut off, or "".
func (p *Publisher) defaultOf(ctx context.Context, u User, theirs []*computer) (c *computer, lost string, err error) {
	var id, name string
	err = p.db.QueryRowContext(ctx, `SELECT computers.id, computers.name FROM users JOIN computers ON computers.id = default_computer WHERE users.id = $1`, u.ID).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	} else if err != nil {
		return nil, "", err
	}
	for _, c := range theirs {
		if c.id == id {
			return c, "", nil
		}
	}
	return nil, name, nil
}

// setDefault takes a computer's ID, or "" for the cloud. Only the console calls
// it: an agent can't change where apps go by themselves.
func (p *Publisher) setDefault(ctx context.Context, u User, id string) error {
	return inTx(ctx, p.db, func(tx *sql.Tx) error { return p.setDefaultIn(ctx, tx, u, id) })
}

func (p *Publisher) setDefaultIn(ctx context.Context, tx *sql.Tx, u User, id string) error {
	if id != "" {
		if err := stillTheirs(ctx, tx, u, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET default_computer = nullif($1, '') WHERE id = $2`, id, u.ID); err != nil {
		return err
	}
	return p.audit(ctx, tx, u, "", computerDefault, cmp.Or(id, theCloud), "")
}

// stillTheirs refuses for a computer that isn't someone's, or was cut off. It can't
// be until the transaction ends.
func stillTheirs(ctx context.Context, tx *sql.Tx, u User, id string) error {
	err := tx.QueryRowContext(ctx, `SELECT id FROM computers WHERE id = $1 AND owner = $2 AND cut_off IS NULL FOR SHARE`, id, u.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return errNoComputer
	}
	return err
}

// newPlace is where a new app will run.
type newPlace struct {
	*place
	byDefault bool // nobody said where
	choice    bool // they have a computer
}

// placeNew finds it. on is what the agent said: a computer's name, "cloud", or
// nothing for the default. Somebody else's computer is as good as none.
func (p *Publisher) placeNew(ctx context.Context, u User, on string) (*newPlace, error) {
	theirs, err := p.computers(ctx, "owner = $1", u.ID)
	if err != nil {
		return nil, err
	}
	n := &newPlace{place: p.cloud(), byDefault: on == "", choice: len(theirs) > 0}
	var c *computer
	switch on {
	case "":
		if c, _, err = p.defaultOf(ctx, u, theirs); err != nil {
			return nil, err
		}
	case theCloud:
	default:
		names := []string{theCloud}
		for _, t := range theirs {
			names = append(names, t.name)
			if t.name == on {
				c = t
			}
		}
		if c == nil {
			return nil, refuse("there is no computer with that name. run_on can be: %s", strings.Join(names, ", "))
		}
	}
	if c != nil {
		n.place, err = p.homeOf(c)
	}
	return n, err
}

// makeRoomFor asks a computer whether a new app can be there. It needs the app's
// lock. The name can be left from a deleted app, if the computer was away then.
func (n *newPlace) makeRoomFor(ctx context.Context, p *Publisher, app string) error {
	if n.home == nil {
		return nil
	}
	if err := p.removeLeftoverLocked(ctx, n.place, app); err != nil {
		return n.cant(err)
	}
	there, err := n.apps(ctx)
	if err != nil {
		return n.cant(err)
	}
	if _, ok := there[app]; ok {
		return refuse("the computer %s has an app called %s that the platform doesn't know. Choose another name", n.home.name, app)
	}
	return nil
}

// cant says it at once, and not when everything is uploaded: an app stays where it
// was created.
func (n *newPlace) cant(err error) error {
	away := (*awayError)(nil)
	if !errors.As(err, &away) {
		return told(err)
	}
	which := ""
	if n.byDefault {
		which = ", where new apps run by default,"
	}
	return errors.Join(refuse(`the computer %s%s doesn't answer, so nothing was created. %s. Tell the person. It works again when the computer is on and connected. Only if they want this app in the cloud instead, say run_on "cloud"`, n.home.name, which, n.home.lastSeen()), err)
}

// String is for the answer to the agent. It is empty for who has no computer.
func (n *newPlace) String() string {
	if !n.choice {
		return ""
	}
	s := " It will run in the cloud"
	if n.home != nil {
		s = " It will run on the person's computer " + n.home.name
	}
	if n.byDefault {
		s += ", the default"
	}
	return s + "."
}
