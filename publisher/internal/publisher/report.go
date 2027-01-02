package publisher

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Event is an app that hit a limit, or ended. Only its numbers are the
// worker's, and they are checked: the words are all from here.
type Event struct {
	At    int64
	Kind  string
	Value int64
}

// UnmarshalJSON makes an event that nobody knows of one that can't be read, so
// that it costs only itself.
func (e *Event) UnmarshalJSON(b []byte) error {
	type plain Event
	if json.Unmarshal(b, (*plain)(e)) != nil {
		*e = Event{}
	}
	return nil
}

type eventKind struct {
	enforced string // what the worker must say that it enforces
	limit    string // for the operator. Empty if it isn't a limit
	text     string // with %d for the value, if it says anything
	min, max int64  // of the value
	count    bool   // of something that may have gone on for long
	help     string // for the app's author, in the console
}

// As in the table "What happens at a limit" in docs/07-resource-limits.md.
var eventKinds = map[string]eventKind{
	"memory":        {"memory", "memory", "Ran out of memory (%d MB)", 1, maxLimit, false, "Memory runs out mostly when an app keeps a whole file or a growing list in memory. Your agent can look for that."},
	"owner_memory":  {"owner_memory", "memory of all the person's apps", "Your apps together ran out of memory (%d MB), and this one was ended", 1, maxLimit, false, "All your apps share one amount of memory. Let one of them use less, or delete one that you no longer need."},
	"server_memory": {"server_memory", "the server's memory", "The server ran out of memory while this app used more than its promised share", 0, maxLimit, false, "The server was busy, which isn't your app's mistake. It was started again. An app that uses less is ended less often."},
	"pids":          {"pids", "processes", "Too many processes or threads (%d)", 1, maxLimit, false, "Processes run out mostly when an app starts one for each request and they never end."},
	"data":          {"data", "data", "/data is full (%d MB)", 1, maxLimit, false, "/data fills up mostly with uploads, logs or old rows that nothing deletes. The app keeps running, but can't save until something is deleted."},
	"connections":   {"connections", "connections", "Too many open connections (%d)", 1, maxLimit, false, "Connections run out mostly when an app opens one for each request and doesn't close it."},
	"requests":      {"requests", "requests at a time", "Too many requests at a time: %d were turned away", 1, math.MaxInt64, true, "Requests pile up when the app takes long to answer. Its log may say what it waits for."},
	"output":        {"output", "output", "Printed too much: %d lines were left out", 1, math.MaxInt64, true, "An app prints too much mostly when it logs in a loop. What was left out isn't in the log."},
	"exited":        {"", "", "Ended by itself, with exit code %d", 0, 255, false, "When an app ends by itself, its log says why. Ask your agent to read it."},
	"crashes":       {"crashes", "crashes", "Stopped after %d crashes in an hour", 1, 1000, false, "An app that keeps crashing is stopped. Ask your agent to read its log and fix it. If the cause was elsewhere, your agent can just start it again."},
}

func (e Event) Time() time.Time { return time.Unix(e.At, 0) }

func (e Event) String() string {
	text := eventKinds[e.Kind].text
	if strings.Contains(text, "%d") {
		return fmt.Sprintf(text, e.Value)
	}
	return text
}

// checked leaves out events that say nothing or can't be true.
func checked(all []Event, enforced func(string) bool) []Event {
	var good []Event
	for _, e := range all {
		k, known := eventKinds[e.Kind]
		if !known || (k.enforced != "" && !enforced(k.enforced)) || e.At <= 0 || e.Time().After(time.Now().Add(maxSkew)) || e.Value < k.min || e.Value > k.max {
			continue
		}
		if k.count {
			e.Value = min(e.Value, maxCount)
		}
		good = append(good, e)
	}
	slices.SortStableFunc(good, func(a, b Event) int { return int(max(min(a.At-b.At, 1), -1)) })
	return good[max(0, len(good)-maxEvents):]
}

const timeFormat = "2006-01-02 15:04 UTC"

func inMB(bytes int64) string {
	mb := float64(bytes) / (1 << 20)
	if mb < 9.95 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", mb), ".0")
	}
	return fmt.Sprintf("%.0f", mb)
}

// ofLimit says how much is used, and of how much if there is a limit.
func ofLimit(bytes, limitMB int64) string {
	if limitMB == 0 {
		return inMB(bytes) + " MB"
	}
	return fmt.Sprintf("%s of %d MB", inMB(bytes), limitMB)
}

func nearly(bytes, limitMB int64) bool { return limitMB > 0 && bytes >= limitMB<<20/10*8 }

func cores(milli int64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(milli)/1000), "0"), ".")
	if s == "1" {
		return "1 core"
	}
	return s + " cores"
}

// lines are for list_apps.
func (a *AppUse) lines() string {
	if a == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  memory: %s, at most %s MB in the last hour\n", ofLimit(a.Memory, a.Limits.MemoryMB), inMB(a.MemoryPeak))
	if a.Limits.MilliCPU > 0 {
		fmt.Fprintf(&b, "  CPU limit: %s", cores(a.Limits.MilliCPU))
		if held := math.Round(100 * a.HeldBack); held > 0 {
			fmt.Fprintf(&b, ", held back in %.0f %% of the last hour", held)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "  data: %s", ofLimit(a.Data, a.Limits.DataMB))
	if nearly(a.Data, a.Limits.DataMB) {
		b.WriteString(", almost full: writing fails when it is")
	}
	b.WriteString("\n")
	return b.String()
}

// Together is what one person's apps use, and may use if that is limited.
type Together struct {
	Memory, Disk int64
	Limits       OwnerLimits
	Why          string // nobody knows, in the worker's words: untrusted
}

func (t *Together) String() string {
	if t == nil {
		return ""
	}
	if t.Why != "" {
		return "What the apps use isn't known right now." + untrusted("The app server says", t.Why)
	}
	disk := fmt.Sprintf("%s MB", inMB(t.Disk))
	if t.Limits.DiskMB > 0 {
		disk = ofLimit(t.Disk, t.Limits.DiskMB)
	}
	if nearly(t.Disk, t.Limits.DiskMB) {
		disk += ", almost full: deployments are refused when it is"
	}
	return fmt.Sprintf("All apps together: %s of memory, %s of disk space (data, copies of it and images)\n", ofLimit(t.Memory, t.Limits.MemoryMB), disk)
}

// together adds up the apps that the record says are u's. Only what isn't an
// app any more, such as deleted data, comes from the worker's own sum.
func (p *Publisher) together(ctx context.Context, u User, apps []Status, use *usage) (*Together, error) {
	if use.Why != "" {
		return &Together{Why: use.Why}, nil
	}
	var t *Together
	for _, s := range apps {
		if s.Use != nil && s.Computer == "" { // what runs at home shares nothing with the rest
			if t == nil {
				t = &Together{}
			}
			t.Memory += s.Use.Memory
			t.Disk += s.Use.Disk
		}
	}
	if t == nil {
		return nil, nil
	}
	var number int64
	if err := p.db.QueryRowContext(ctx, `SELECT number FROM users WHERE id = $1`, u.ID).Scan(&number); err != nil {
		return nil, err
	}
	if o := use.Owners[number]; o != nil {
		t.Limits, t.Disk = o.Limits, max(t.Disk, o.Disk)
	}
	return t, nil
}

// seenWithin is how long after an event the worker may see it, which is the time
// that it reports: it looks every 15 seconds.
const seenWithin = 30

// hits says what happened to the running version, for the start of get_logs.
func (p *Publisher) hits(ctx context.Context, app string) string {
	var live int
	var from int64
	// A rollback is recorded when it is done, so its start is what counts. One
	// that was refused has changed nothing.
	err := p.db.QueryRowContext(ctx, `SELECT live, greatest(created, (SELECT max(created) FROM versions WHERE app = name AND version = live),
		(SELECT max(time) FROM audit WHERE app = name AND event = 'rollback.started' AND id < (SELECT max(id) FROM audit WHERE app = name AND event = 'app.rolled_back')))
		FROM apps WHERE name = $1`, app).Scan(&live, &from)
	return p.between(ctx, app, app+" was last deployed or rolled back", "", from, math.MaxInt64, err)
}

// hitsOf is the same for one deployment, for get_deployment: until it failed,
// or the next one began.
func (p *Publisher) hitsOf(ctx context.Context, app string, v *Version) string {
	if !v.done() {
		return "" // the version before it still runs
	}
	to, what := int64(math.MaxInt64), fmt.Sprintf("version %d", v.Version)
	err := p.db.QueryRowContext(ctx, `SELECT coalesce(
		(SELECT max(time) + $5 FROM audit WHERE app = $1 AND event = 'deploy.failed' AND detail = $3),
		least((SELECT min(created) FROM versions WHERE app = $1 AND version > $2),
			(SELECT max(time) FROM audit WHERE app = $1 AND event = 'rollback.started' AND id < (SELECT min(id) FROM audit WHERE app = $1 AND event = 'app.rolled_back' AND time > $4))),
		$6)`, app, v.Version, what, v.Created.Unix(), seenWithin, to).Scan(&to)
	return p.between(ctx, app, "this deployment began", what, v.Created.Unix(), to, err)
}

// between tells of the events from one time to another. What the worker saw just
// after a deployment failed belongs to that one, and not to the version that
// runs again. deployment is the one that is asked about, if it is one.
func (p *Publisher) between(ctx context.Context, app, since, deployment string, from, to int64, err error) string {
	var failed []int64
	if err == nil {
		failed, err = p.failures(ctx, app, deployment, from)
	}
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			p.log.Error("looking up a deployment's time", "app", app, "err", err)
		}
		return ""
	}
	// The caller may have waited for long already, and can do without it.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	a := p.usage(ctx).Apps[app]
	if a == nil {
		return ""
	}
	var b strings.Builder
	for _, e := range a.Events {
		late := slices.ContainsFunc(failed, func(t int64) bool { return e.At > t && e.At <= t+seenWithin })
		if e.At >= from && e.At <= to && !late {
			fmt.Fprintf(&b, "- %s: %s\n", e.Time().UTC().Format(timeFormat), e)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("What the server saw since %s, at %s:\n%s\n", since, time.Unix(from, 0).UTC().Format(timeFormat), b.String())
}

// failures are when an app's deployments failed, except for one of them.
func (p *Publisher) failures(ctx context.Context, app, except string, from int64) (all []int64, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT time FROM audit WHERE app = $1 AND event = 'deploy.failed' AND detail != $2 AND time >= $3`, app, except, from-seenWithin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t int64
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	return all, rows.Err()
}
