package publisher

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// looks at an app's page like its creator.
func (e *env) page(path string) string {
	e.t.Helper()
	status, text := e.browse(anna, "GET", path, nil, nil)
	if status != 200 {
		e.t.Fatal(path, status, text)
	}
	// The only script is ours, and only on the new page.
	rest := text
	if e.p.cfg.NewConsole != "" {
		rest = strings.Replace(text, `<script type="module" src="`+console.Asset("console.js")+`"></script>`, "", 1)
	}
	if strings.Contains(rest, "<script") || strings.Contains(text, "style=") || strings.Contains(text, "ZgotmplZ") {
		e.t.Fatal("the policy forbids this, or the template refused it: ", text)
	}
	return text
}

// points adds a point for each ten minutes from one time ago until another.
func (e *env) points(app string, from, to time.Duration, memory int64) {
	e.t.Helper()
	if _, err := e.p.db.Exec(`INSERT INTO points SELECT $1, t / 600 * 600, t, 1, $4, $4, $4, 10, 10, 10, 1048576, 1048576, 1048576, 512, 1000, 1024
		FROM generate_series(unixepoch() - $2::bigint, unixepoch() - $3::bigint - 1, 600) AS t`, app, int64(from.Seconds()), int64(to.Seconds()), memory); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(query string, args ...any) (n int) {
	e.t.Helper()
	if err := e.p.db.QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// olderApps lets the apps have a history.
func (e *env) olderApps() {
	e.t.Helper()
	if _, err := e.p.db.Exec(`UPDATE apps SET created = created - 40 * 86400`); err != nil {
		e.t.Fatal(err)
	}
}

func TestAnAppAtItsLimitInTheConsole(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	if text := e.page("/apps/todo"); !strings.Contains(text, "Nothing measured yet") || strings.Contains(text, "<figure") {
		t.Fatal(text)
	}
	e.worker.enforced = today
	e.olderApps()
	e.measured()
	quiet := e.page("/apps/todo") + e.page("/")
	if strings.Contains(quiet, "Limits and crashes") || strings.Contains(quiet, "Hit a limit") || strings.Contains(quiet, `class="mark" cx="0`) || strings.Contains(quiet, "close to") {
		t.Fatal(quiet)
	}
	e.points("todo", 5*time.Hour, 20*time.Minute, 100<<20)
	at := time.Now().Add(-2 * time.Hour).Unix()
	e.app("todo", func(a *fakeApp) {
		a.use = args{"memory": 430 << 20, "data": 1024 << 20, "events": []Event{{at, "memory", 512}, {at + 1, "memory", 512}}}
	})
	e.worker.report = "" // the truth, a moment later
	e.p.db.Exec(`UPDATE points SET read = read - 60`)
	e.measured()
	text := e.page("/apps/todo")
	when := time.Unix(at, 0).UTC().Format(timeFormat)
	for _, want := range []string{
		"Memory <b>430 of 512 MB</b>", "83 %", "close to the limit", `class="bar high"`, "Data <b>1024 of 1024 MB</b>", "at the limit", `class="bar full"`, "CPU <b>0.01 of 1 core</b>",
		when + "</span> Ran out of memory (512 MB)", ": Ran out of memory (512 MB), and 1 more around then</title>", "the operator can allow it",
		"Highest 512 MB, on", "The limit is 512 MB. The app hit it", "less than a minute old", "<table>", `<th scope="row">`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
	// The line reaches the limit at the event's time, and the mark is there.
	point := at / 600 * 600
	s := newSpan("", time.Now())
	limit := find(t, `class="limit" d="M0 ([0-9.]+)H1000"`, text)
	if !strings.Contains(text, fmt.Sprintf("L%.1f %s", 1000*s.x(point+300), limit)) {
		t.Errorf("the line doesn't reach %s: %s", limit, find(t, `class="highest" d="([^"]+)"`, text))
	}
	if !strings.Contains(text, fmt.Sprintf(`class="mark" cx="%s"`, percent(100*s.x(at+1)))) {
		t.Error("no mark at the time")
	}
	if text := e.page("/"); !strings.Contains(text, "Hit a limit in the last day: memory<") || !strings.Contains(text, "430 of 512 MB") || !strings.Contains(text, "All your apps together") {
		t.Error(text)
	}
	if t.Failed() {
		t.Log(text)
	}
}

func TestOthersSeeNoUse(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced = today
	e.measured()
	for _, query := range []string{"", "?days=1", "?days=30"} {
		status, theirs := e.browse(bob, "GET", "/apps/todo"+query, nil, nil)
		_, none := e.browse(bob, "GET", "/apps/nope"+query, nil, nil)
		if status != 400 || strings.ReplaceAll(theirs, "todo", "nope") != none {
			t.Errorf("%q tells the difference: %s", query, theirs)
		}
		if text := e.page("/apps/todo" + query); !strings.Contains(text, "<figure") {
			t.Error(text)
		}
	}
	// Whatever the worker says about whose it is.
	e.app("todo", func(a *fakeApp) { a.Owner = e.number(bob) })
	if _, text := e.browse(bob, "GET", "/", nil, nil); strings.Contains(text, "todo") || strings.Contains(text, "MB") {
		t.Error(text)
	}
}

func TestAGapIsAGap(t *testing.T) {
	first, second, _ := two(t)
	first.publish(anna, "todo")
	first.olderApps()
	first.points("todo", 10*time.Hour, 6*time.Hour, 200<<20)
	first.points("todo", 3*time.Hour, 0, 100<<20)
	for _, days := range []string{"1", "30"} {
		text := first.page("/apps/todo?days=" + days)
		// Nothing goes down to the zero line either.
		line := find(t, `class="highest" d="([^"]+)"`, text)
		breaks := map[string]int{"1": 2, "30": 1}[days] // 3 hours don't show among points of 4
		if n := strings.Count(line, "M"); n < breaks || n > 2 || strings.Contains(line, " 1000.0") {
			t.Errorf("%s days: %s", days, line)
		}
		if days == "1" && (!strings.Contains(text, "nothing was measured: 3 hours in all") && !strings.Contains(text, "nothing was measured: 2 hours in all")) {
			t.Error(text)
		}
	}
	// Both write the same report, then the other one leads.
	first.p.db.Exec(`DELETE FROM points`)
	first.worker.enforced = today
	now := time.Now().Unix()
	report := func(at, memory, peak int64) {
		first.worker.Lock()
		defer first.worker.Unlock()
		first.worker.report = fmt.Sprintf(`{"at":%d,"enforced":["memory"],"apps":[{"name":"todo","owner":1,"limits":{"memory_mb":512},"set":{},"memory":%d,"memory_peak":%d,"milli_cpu":%d,"data":1}]}`, at, memory, peak, memory)
	}
	start := max(now-60, now/600*600) // in one ten minutes
	report(start, 100, 900)
	first.measured()
	second.measured()
	first.measured()
	report(start+20, 300, 900)
	second.measured()
	first.measured()
	report(start+40, 200, 1000) // a peak that no look saw
	second.measured()
	points, err := first.p.history(t.Context(), "todo", 0, 600)
	if err != nil || len(points) != 1 || points[0].Memory != (measured{1000, 200, 512}) || points[0].CPU != (measured{300, 200, 0}) {
		t.Fatal(points, err)
	}
	if n := first.count(`SELECT samples FROM points`); n != 3 {
		t.Fatal(n, "samples")
	}
}

func TestOnlyEnforcedLimitsAreShown(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced = []string{"memory"}
	e.app("todo", func(a *fakeApp) { a.use = args{"events": []Event{{time.Now().Unix(), "data", 1024}}} })
	e.measured()
	text := e.page("/apps/todo") + e.page("/")
	if !strings.Contains(text, "Memory <b>31 of 512 MB</b>") || !strings.Contains(text, "Data <b>1.5 MB</b>") || !strings.Contains(text, "CPU <b>0.01 cores</b>") ||
		strings.Contains(text, "1024") || strings.Contains(text, "of 1 core") || strings.Contains(text, "2048") || strings.Contains(text, "30720") || strings.Count(text, "The limit is") != 1 {
		t.Fatal(text)
	}
	e.worker.enforced = append(today, "owner_memory", "disk")
	if text := e.page("/"); !strings.Contains(text, "31 of 2048 MB") || !strings.Contains(text, "700 of 30720 MB") || !strings.Contains(text, "Deleted apps") {
		t.Fatal(text)
	}
}

func TestTheHistoryEnds(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	e.olderApps()
	for _, app := range []string{"todo", "poll"} {
		e.points(app, 31*24*time.Hour, 0, 1<<20)
	}
	e.p.db.Exec(`INSERT INTO hits SELECT 'todo', unixepoch() - 86400 * n, 'memory', 512 FROM generate_series(1, 40) AS n`)
	e.p.db.Exec(`INSERT INTO hits SELECT 'poll', unixepoch() - n, 'data', 512 FROM generate_series(1, 1100) AS n`)
	if err := e.p.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{"todo", "poll"} {
		if n := e.count(`SELECT count(*) FROM points WHERE app = $1`, app); n < 4319 || n > 4321 {
			t.Error(app, n, "points")
		}
	}
	if n := e.count(`SELECT count(*) FROM hits WHERE app = 'todo'`); n != 29 && n != 30 {
		t.Error(n, "events")
	}
	if n := e.count(`SELECT count(*) FROM hits WHERE app = 'poll'`); n != keepHits {
		t.Error(n, "events")
	}
	e.must(anna, "delete_app", args{"app": "todo"})
	if n := e.count(`SELECT (SELECT count(*) FROM points WHERE app = 'todo') + (SELECT count(*) FROM hits WHERE app = 'todo')`); n != 0 {
		t.Error(n, "left of a deleted app")
	}
	if n := e.count(`SELECT count(*) FROM points`); n < 4319 {
		t.Error("the other app's went too")
	}
	// The worker may still have it for a moment, and a release from before the
	// history leaves it.
	e.worker.enforced = today
	e.worker.apps["todo"] = &fakeApp{}
	e.p.measure(t.Context())
	if n := e.count(`SELECT count(*) FROM points WHERE app = 'todo'`); n != 0 {
		t.Error("a deleted app is measured")
	}
	e.p.db.Exec(`UPDATE apps SET deleted = unixepoch() WHERE name = 'poll'`)
	if err := e.p.tidy(t.Context()); err != nil || e.count(`SELECT count(*) FROM points`) != 0 {
		t.Error("left by the release before", err)
	}
}

func TestTheWorkerCantWriteOnThePage(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.publish(bob, "bobs")
	e.worker.enforced = today
	now := time.Now().Unix()
	e.worker.report = fmt.Sprintf(`{"at":%d,"enforced":["memory","<b>evil</b>"],"apps":[
		{"name":"todo","owner":1,"limits":{"memory_mb":512},"set":{},"memory":7340032,"text":"<b>evil</b>","events":[{"at":%[1]d,"kind":"<b>evil</b>","value":1},{"at":%[1]d,"kind":"memory","value":"<b>evil</b>"}]},
		{"name":"todo<b>evil</b>","owner":1},{"name":"stray","owner":1,"memory":1}]}`, now)
	if err := e.p.measure(t.Context()); err != nil {
		t.Fatal(err)
	}
	text := e.page("/") + e.page("/apps/todo") + e.page("/apps/todo?days=<b>evil</b>")
	if strings.Contains(text, "evil") || strings.Contains(text, "stray") || !strings.Contains(text, "7 of 512 MB") {
		t.Fatal(text)
	}
}

func TestOldNumbersSaySo(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.olderApps()
	e.points("todo", 8*time.Hour, 3*time.Hour, 100<<20)
	e.worker.down = true
	if text := e.page("/apps/todo"); !strings.Contains(text, "100 of 512 MB") || !regexp.MustCompile(`numbers are [23] hours old`).MatchString(text) {
		t.Error(text)
	}
	if text := e.page("/"); !regexp.MustCompile(`Measured [23] hours ago`).MatchString(text) || strings.Contains(text, "together") {
		t.Error(text)
	}
}

func TestAChangedLimitIsAStep(t *testing.T) {
	s := newSpan("1", time.Now())
	var points []point
	for i, limit := range []int64{512, 512, 1024, 1024} {
		points = append(points, point{Time: s.from + int64(i)*s.step, Memory: measured{Highest: 1 << 20, Limit: limit << 20}})
	}
	c := s.draw("memory", "Memory", points, func(o point) measured { return o.Memory }, showBytes, nil, nil)
	if !regexp.MustCompile(`^M0 [0-9.]+H13\.9V[0-9.]+H1000$`).MatchString(c.Limit) || c.Levels[0].Text != "1024 MB" {
		t.Error(c.Limit, c.Levels)
	}
}

func TestLevelsKeepApart(t *testing.T) {
	s := newSpan("1", time.Now())
	for limit, want := range map[int64]int{0: 3, 512: 3, 100: 2, 20: 1} { // of 512 MB used
		c := s.draw("memory", "Memory", []point{{Time: s.from, Memory: measured{Highest: 512 << 20, Limit: limit << 20}}}, func(o point) measured { return o.Memory }, showBytes, nil, nil)
		if len(c.Levels) != want {
			t.Errorf("a limit of %d MB: %v", limit, c.Levels)
		}
		if limit > 0 && c.Levels[0].Text != fmt.Sprint(limit, " MB") {
			t.Error("the limit has no label", c.Levels)
		}
	}
}

func TestThePageSaysWhyThereIsNoUse(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced, e.worker.blind = today, true
	for _, path := range []string{"/", "/apps/todo"} {
		if text := e.page(path); !strings.Contains(text, "right now. The app server says: the worker hasn&#39;t looked yet") {
			t.Error(path, text)
		}
	}
	e.olderApps()
	e.points("todo", 8*time.Hour, 3*time.Hour, 100<<20)
	if text := e.page("/apps/todo"); !strings.Contains(text, "hours old") || !strings.Contains(text, "The app server says: the worker hasn&#39;t looked yet") {
		t.Error(text)
	}
	e.worker.blind = false
	if text := e.page("/") + e.page("/apps/todo"); strings.Contains(text, "looked") || !strings.Contains(text, "31 of 512 MB") {
		t.Error(text)
	}
}

func TestOnlyGapsAreMissing(t *testing.T) {
	s := newSpan("1", time.Now())
	var all []point
	for i := range s.count {
		all = append(all, point{Time: s.from + i*s.step})
	}
	for _, points := range [][]point{nil, all, all[:143], all[100:], all[143:]} { // the newest may be yet to come
		if got := s.missing(points); got != "" {
			t.Errorf("%d points: %s", len(points), got)
		}
	}
	for _, points := range [][]point{append(all[:20:20], all[26:]...), all[:137]} {
		if got := s.missing(points); !strings.Contains(got, ": 60 minutes in all") {
			t.Errorf("%d points: %q", len(points), got)
		}
	}
}

// The worker isn't trusted, and everybody's changes go through one lock.
func TestInventedAppsAreIgnored(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.publish(anna, "old")
	e.worker.enforced = today
	e.measured()
	e.must(anna, "delete_app", args{"app": "old"})
	var apps strings.Builder
	for i := range 50_000 {
		fmt.Fprintf(&apps, `,{"name":"z%d","owner":1}`, i)
	}
	e.worker.Lock()
	e.worker.report = fmt.Sprintf(`{"at":%d,"enforced":["memory"],"apps":[{"name":"todo","memory":7340032},{"name":"old"}%s]}`, time.Now().Unix()+1, apps.String())
	e.worker.Unlock()
	done := make(chan error, 1)
	go func() { done <- e.p.measure(t.Context()) }()
	for i := range 3 {
		name := fmt.Sprint("bobs", i)
		e.must(bob, "create_app", args{"name": name})
		e.must(bob, "delete_app", args{"app": name})
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(e.p.peaks) != 1 || len(e.p.corrections) > 1 {
		t.Fatal(len(e.p.peaks), "peaks", len(e.p.corrections), "corrections")
	}
	if n := e.count(`SELECT count(DISTINCT app) FROM points`); n != 1 {
		t.Fatal(n, "apps with points")
	}
	if text := e.page("/apps/todo"); !strings.Contains(text, "7 of 512 MB") && !strings.Contains(text, "Memory <b>7 MB") {
		t.Fatal(text)
	}
	// Nor does an app count that the worker no longer has.
	e.worker.Lock()
	e.worker.report = fmt.Sprintf(`{"at":%d,"enforced":[],"apps":[]}`, time.Now().Unix())
	e.worker.Unlock()
	if e.measured(); len(e.p.peaks) != 0 {
		t.Fatal(e.p.peaks)
	}
}

// The next round tries again.
func TestTheHistoryDoesntWaitForLong(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced = today
	tx, err := e.p.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('transaction', 0))`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := e.p.measure(ctx); err == nil || ctx.Err() != nil || len(e.p.peaks) != 0 {
		t.Fatal(err, ctx.Err(), e.p.peaks)
	}
	tx.Rollback()
	if e.measured(); e.count(`SELECT count(*) FROM points`) != 1 || len(e.p.peaks) != 1 {
		t.Fatal("not made up for")
	}
}

func TestEventsOfOneSecond(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced = today
	e.olderApps()
	now := time.Now().Unix()
	e.app("todo", func(a *fakeApp) {
		a.use = args{"events": []Event{{now, "memory", 300}, {now, "memory", 400}, {now, "pids", 256}, {now, "memory", 200}}}
	})
	e.measured()
	e.measured()
	if n, value := e.count(`SELECT count(*) FROM hits`), e.count(`SELECT value FROM hits WHERE kind = 'memory'`); n != 2 || value != 400 {
		t.Fatal(n, "events", value)
	}
	if n := e.count(`SELECT memory_max >> 20 FROM points`); n != 400 {
		t.Fatal(n, "MB")
	}
}
