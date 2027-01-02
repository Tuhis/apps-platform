package publisher

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Limits are those of one app. 0 stands for the worker's default.
type Limits struct {
	MemoryMB int64 `json:"memory_mb"`
	MilliCPU int64 `json:"milli_cpu"`
	DataMB   int64 `json:"data_mb"`
}

// OwnerLimits are for all apps of one person together.
type OwnerLimits struct {
	MemoryMB int64 `json:"memory_mb"`
	DiskMB   int64 `json:"disk_mb"`
}

// orders is what the worker is told about an app, besides its source. It has to
// know which apps belong together, but not to whom, so the owner is a number.
type orders struct {
	Owner       int64       `json:"owner"`
	Limits      Limits      `json:"limits"`
	OwnerLimits OwnerLimits `json:"owner_limits"`
}

// query is for a deploy. A default is left out.
func (o orders) query() string {
	q := url.Values{}
	for k, v := range map[string]int64{"owner": o.Owner, "memory_mb": o.Limits.MemoryMB, "milli_cpu": o.Limits.MilliCPU, "data_mb": o.Limits.DataMB,
		"owner_memory_mb": o.OwnerLimits.MemoryMB, "owner_disk_mb": o.OwnerLimits.DiskMB} {
		if v != 0 {
			q.Set(k, strconv.FormatInt(v, 10))
		}
	}
	return "?" + q.Encode()
}

// orders reads what the record says about one app, or about all in the cloud if app is
// "". An app at home gets none: its computer has its own limits.
func (p *Publisher) orders(ctx context.Context, app string) (map[string]orders, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT apps.name, computer IS NOT NULL, users.number, coalesce(apps.memory_mb, 0), coalesce(milli_cpu, 0), coalesce(data_mb, 0),
			coalesce(users.memory_mb, 0), coalesce(disk_mb, 0) FROM apps JOIN users ON users.id = owner
		WHERE deleted IS NULL AND ($1 = '' AND computer IS NULL OR $1 = apps.name)`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]orders{}
	for rows.Next() {
		var name string
		var o orders
		var atHome bool
		if err := rows.Scan(&name, &atHome, &o.Owner, &o.Limits.MemoryMB, &o.Limits.MilliCPU, &o.Limits.DataMB, &o.OwnerLimits.MemoryMB, &o.OwnerLimits.DiskMB); err != nil {
			return nil, err
		}
		if atHome {
			o = orders{}
		}
		all[name] = o
	}
	return all, rows.Err()
}

// usage is the worker's report, without what can't be true. Limits that it
// doesn't enforce are 0, so that nobody shows them.
type usage struct {
	At     time.Time
	Apps   map[string]*AppUse
	Owners map[int64]*OwnerUse // by the numbers that the worker was told
	Why    string              // there is no report, in the worker's words: untrusted
}

// AppUse is what one app uses, in bytes and thousandths of a core.
type AppUse struct {
	Name        string
	Owner       int64  // what the worker was told. Whose the app is, only the record says
	Limits, Set Limits // in force, and as told
	Memory      int64
	MemoryPeak  int64   `json:"memory_peak"` // of the last hour
	MilliCPU    int64   `json:"milli_cpu"`
	HeldBack    float64 `json:"held_back"` // shares of the last hour
	IOWait      float64 `json:"io_wait"`
	Data        int64
	Disk        int64
	Crashed     bool
	Events      []Event // the newest last
}

type OwnerUse struct {
	Owner        int64
	Limits, Set  OwnerLimits
	Memory, Disk int64
}

const (
	maxLimit  = 1 << 20 // of what a limit can be, in its own unit: a terabyte, a thousand cores
	maxBytes  = 1 << 44
	maxEvents = 20
	maxCount  = 1_000_000
	// How far the VM's clock may be off.
	maxSkew = 5 * time.Minute
)

func within(max int64, numbers ...int64) bool {
	for _, n := range numbers {
		if n < 0 || n > max {
			return false
		}
	}
	return true
}

func (l Limits) possible() bool      { return within(maxLimit, l.MemoryMB, l.MilliCPU, l.DataMB) }
func (l OwnerLimits) possible() bool { return within(maxLimit, l.MemoryMB, l.DiskMB) }

func (a *AppUse) possible() bool {
	return appRE.MatchString(a.Name) && a.Limits.possible() && a.Set.possible() && within(maxLimit, a.MilliCPU) &&
		within(maxBytes, a.Memory, a.MemoryPeak, a.Data, a.Disk) && a.HeldBack >= 0 && a.HeldBack <= 1 && a.IOWait >= 0 && a.IOWait <= 1
}

// usage asks for the report. It is nil if the worker is too old to have one.
func (c *workerClient) usage(ctx context.Context) (*usage, error) {
	// Taken apart in steps, so that one bad entry costs only itself.
	var a struct {
		At       int64
		Enforced []string
		Apps     []json.RawMessage
		Owners   []json.RawMessage
	}
	if err := c.call(ctx, 10*time.Second, http.MethodGet, "/v1/usage", nil, &a); isStatus(err, http.StatusNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	u := &usage{At: time.Unix(a.At, 0), Apps: map[string]*AppUse{}, Owners: map[int64]*OwnerUse{}}
	if time.Since(u.At).Abs() > maxSkew {
		return nil, errors.New("the worker's report has a time that can't be right")
	}
	enforced := func(what string) bool { return slices.Contains(a.Enforced, what) }
	for _, b := range a.Apps {
		app := &AppUse{}
		if json.Unmarshal(b, app) != nil || !app.possible() || u.Apps[app.Name] != nil {
			continue
		}
		app.Events = checked(app.Events, enforced)
		if !enforced("memory") {
			app.Limits.MemoryMB = 0
		}
		if !enforced("cpu") {
			app.Limits.MilliCPU, app.HeldBack = 0, 0
		}
		if !enforced("data") {
			app.Limits.DataMB = 0
		}
		u.Apps[app.Name] = app
	}
	for _, b := range a.Owners {
		o := &OwnerUse{}
		if json.Unmarshal(b, o) != nil || o.Owner <= 0 || !o.Limits.possible() || !o.Set.possible() || !within(maxBytes, o.Memory, o.Disk) || u.Owners[o.Owner] != nil {
			continue
		}
		if !enforced("owner_memory") {
			o.Limits.MemoryMB = 0
		}
		if !enforced("disk") {
			o.Limits.DiskMB = 0
		}
		u.Owners[o.Owner] = o
	}
	return u, nil
}

// usage is for answers that can do without it.
func (p *Publisher) usage(ctx context.Context) *usage {
	u, err := p.worker.usage(ctx)
	if err != nil {
		p.log.Warn("asking the worker for the use", "err", err)
	}
	if refused := (*workerError)(nil); errors.As(err, &refused) {
		return &usage{Why: refused.text}
	}
	if u == nil {
		return &usage{}
	}
	return u
}

func (c *workerClient) setLimits(ctx context.Context, app string, o orders) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return c.do(ctx, changeTimeout, http.MethodPut, appPath(app)+"/limits", bytes.NewReader(b), nil)
}

// Measure writes down what apps use once a minute, and compares what they may
// use with the record, until ctx ends.
func (p *Publisher) Measure(ctx context.Context) {
	for {
		if err := p.measure(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("measuring", "err", err)
		}
		if !pause(ctx, time.Minute) {
			return
		}
	}
}

func (p *Publisher) measure(ctx context.Context) error {
	use, err := p.worker.usage(ctx)
	if use == nil || err != nil {
		return err
	}
	record, err := p.orders(ctx, "")
	if err != nil {
		return err
	}
	// Whatever else the worker names isn't an app.
	maps.DeleteFunc(use.Apps, func(app string, _ *AppUse) bool { _, ok := record[app]; return !ok })
	maps.DeleteFunc(p.corrections, func(app string, _ correction) bool { _, ok := record[app]; return !ok })
	p.peaks, err = p.remember(ctx, use, p.peaks)
	return errors.Join(err, p.noteLimits(ctx, use), p.correct(ctx, use, record))
}

// maxCorrections is for one round, as each may restart an app.
const maxCorrections = 5

// correction is when to tell the worker again about an app, if it still says
// something else than the record.
type correction struct {
	next time.Time
	wait time.Duration
}

// correct tells the worker what it has wrong about apps' owners and limits.
func (p *Publisher) correct(ctx context.Context, use *usage, record map[string]orders) error {
	var told error
	sent := 0
	owners := map[int64]bool{} // whose limits this round has sent
	for _, app := range slices.Sorted(maps.Keys(use.Apps)) {
		wrong := func(o orders) bool {
			a := use.Apps[app]
			var set OwnerLimits
			if w := use.Owners[o.Owner]; w != nil {
				set = w.Set
			}
			return a.Owner != o.Owner || a.Set != o.Limits || (set != o.OwnerLimits && !owners[o.Owner])
		}
		if !wrong(record[app]) {
			delete(p.corrections, app)
			continue
		}
		if sent == maxCorrections || time.Now().Before(p.corrections[app].next) {
			continue
		}
		unlock, err := p.lock(ctx, app)
		if err != nil {
			continue // the change under way goes first
		}
		err = func() error {
			defer unlock()
			// Again, now that nothing else changes it. A deployment brings its
			// own orders.
			now, err := p.orders(ctx, app)
			if err != nil {
				return err
			}
			o, ok := now[app]
			if n, err := unfinished(ctx, p.db, app); err != nil || n != 0 || !ok || !wrong(o) {
				return err
			}
			sent++
			wait := min(max(2*p.corrections[app].wait, time.Minute), time.Hour)
			p.corrections[app] = correction{time.Now().Add(wait), wait}
			if err := p.worker.setLimits(ctx, app, o); err != nil {
				return fmt.Errorf("limits of %s: %w", app, err)
			}
			owners[o.Owner] = true
			p.log.Info("told the worker an app's owner and limits", "app", app)
			return nil
		}()
		told = errors.Join(told, err)
		if refused := (*workerError)(nil); err != nil && !errors.As(err, &refused) {
			break // it wouldn't answer for the next one either
		}
	}
	return told
}

// noteLimits tells the operator once in 24 hours that an app hits its limits.
func (p *Publisher) noteLimits(ctx context.Context, use *usage) error {
	rows, err := p.db.QueryContext(ctx, `SELECT apps.name, created, users.id, users.name FROM apps JOIN users ON users.id = owner WHERE deleted IS NULL ORDER BY apps.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type hit struct {
		app  string
		u    User
		what []string
		last time.Time
	}
	var hits []hit
	for rows.Next() {
		var h hit
		var created int64
		if err := rows.Scan(&h.app, &created, &h.u.ID, &h.u.Name); err != nil {
			return err
		}
		if a := use.Apps[h.app]; a != nil {
			for _, e := range a.Events {
				// An older one is no news, such as after an outage here.
				if e.At < created || time.Since(e.Time()) > time.Hour || eventKinds[e.Kind].limit == "" {
					continue
				}
				if what := eventKinds[e.Kind].limit; !slices.Contains(h.what, what) {
					h.what = append(h.what, what)
				}
				h.last = e.Time()
			}
		}
		if h.what != nil {
			hits = append(hits, h)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, h := range hits {
		if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
			var told int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(time), 0) FROM audit WHERE app = $1 AND event = 'app.limited'`, h.app).Scan(&told); err != nil {
				return err
			}
			if told >= h.last.Unix() || time.Since(time.Unix(told, 0)) < 24*time.Hour {
				return nil
			}
			what := strings.Join(h.what, ", ")
			return p.audit(ctx, tx, h.u, h.app, "app.limited", what, h.app+" hits its limits: "+what)
		}); err != nil {
			return err
		}
	}
	return nil
}
