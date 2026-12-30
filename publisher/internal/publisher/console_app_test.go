package publisher

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

func setupNew(t *testing.T) *env {
	t.Helper()
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	return e
}

func (e *env) has(text string, want ...string) {
	e.t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			e.t.Errorf("no %q in %s", w, text)
		}
	}
}

func (e *env) hasNot(text string, never ...string) {
	e.t.Helper()
	for _, w := range never {
		if strings.Contains(text, w) {
			e.t.Errorf("%q in %s", w, text)
		}
	}
}

// RL8's criteria (docs/07-resource-limits.md) on the new page.

func TestNewPageOfAnAppAtItsLimit(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	text := e.page("/apps/todo")
	e.has(text, newPage, "Nothing measured yet", "Running, version 1", `href="https://todo.apps.example.com"`, "None. When the app needs one")
	e.hasNot(text, "<figure", "What happened", `class="say`)
	e.worker.enforced = today
	e.olderApps()
	e.measured()
	e.hasNot(e.page("/apps/todo"), "What happened", `class="mark"`, "Close to", `class="say`)

	e.points("todo", 5*time.Hour, 20*time.Minute, 100<<20)
	at := time.Now().Add(-2 * time.Hour).Unix()
	e.app("todo", func(a *fakeApp) {
		a.use = args{"memory": 430 << 20, "data": 1024 << 20, "held_back": 0.25, "io_wait": 0.1, "events": []Event{{at, "memory", 512}, {at + 1, "memory", 512}}}
	})
	e.p.db.Exec(`UPDATE points SET read = read - 60`)
	e.measured()
	text = e.page("/apps/todo")
	e.has(text, "<b>430</b> <small>of 512 MB</small>", `class="bar high"`, "<em>Close to the limit</em>", "<b>1024</b> <small>of 1024 MB</small>", `class="bar full"`, "<em>At the limit</em>",
		"<b>0.01</b> <small>of 1 core</small>", "<b>25\u00a0%</b> <small>of the last hour</small>", "waited for the disk in 10 %",
		"It ran out of memory in the last day", "Your agent can look for that", "the operator can allow it",
		`Ran out of memory (512 MB)<small><time datetime="`+time.Unix(at, 0).UTC().Format(time.RFC3339), ": Ran out of memory (512 MB), and 1 more around then</title>", "Limit was hit",
		"Highest 512 MB, on", "The limit is 512 MB. The app hit it", "less than a minute old", "<table>", `<th scope="row">`)
	if n := strings.Count(text, "Your agent can look for that"); n != 1 {
		t.Error(n, "times the same advice")
	}
	// The line reaches the limit at the event's time, and the mark is there.
	s := newSpan("", time.Now())
	limit := find(t, `class="limit" d="M0 ([0-9.]+)H1000"`, text)
	e.has(text, fmt.Sprintf("L%.1f %s", 1000*s.x(at/600*600+300), limit), fmt.Sprintf(`class="mark" cx="%s"`, percent(100*s.x(at+1))))
	// Each point can be read, by the mouse and later by the script.
	if points, plots := strings.Count(text, `<rect class="point"`), strings.Count(text, "<svg class=\"plot\" data-chart"); plots != 3 || points < 60 || points != strings.Count(text, ": highest ") {
		t.Error(plots, "charts", points, "points")
	}
	e.has(e.page("/apps/todo?days=30"), `<a href="?days=30#over-time" aria-current="true">`, "430</b>")
}

func TestNewPageShowsOthersNoUse(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	e.worker.enforced = today
	e.measured()
	for _, query := range []string{"", "?days=1", "?days=30"} {
		status, theirs := e.browse(bob, "GET", "/apps/todo"+query, nil, nil)
		_, none := e.browse(bob, "GET", "/apps/nope"+query, nil, nil)
		if status != 400 || strings.ReplaceAll(theirs, "todo", "nope") != none {
			t.Errorf("%q tells the difference: %s", query, theirs)
		}
		e.has(e.page("/apps/todo"+query), "<figure")
	}
}

func TestNewPageKeepsGaps(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	e.olderApps()
	e.points("todo", 10*time.Hour, 6*time.Hour, 200<<20)
	e.points("todo", 3*time.Hour, 0, 100<<20)
	text := e.page("/apps/todo")
	line, area := find(t, `class="highest" d="([^"]+)"`, text), find(t, `class="area" d="([^"]+)"`, text)
	if strings.Count(line, "M") != 2 || strings.Contains(line, " 1000.0") || strings.Count(area, "M") != 2 || strings.Count(area, "Z") != 2 {
		t.Error(line, area)
	}
	if !regexp.MustCompile(`nothing was measured: [23] hours in all`).MatchString(text) {
		t.Error(text)
	}
	// A point alone, and none.
	for line, want := range map[string]string{"": "", "M5.0 7.0h0": "M5.0 7.0h0L5.0 1000L5.0 1000Z", "M1.0 2.0h0L3.0 4.0M8.0 9.0h0": "M1.0 2.0h0L3.0 4.0L3.0 1000L1.0 1000ZM8.0 9.0h0L8.0 1000L8.0 1000Z"} {
		if got := below(line); got != want {
			t.Errorf("%q: %q", line, got)
		}
	}
}

func TestNewPageShowsOnlyEnforcedLimits(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	e.worker.enforced = []string{"memory"}
	e.app("todo", func(a *fakeApp) { a.use = args{"events": []Event{{time.Now().Unix(), "data", 1024}}} })
	e.measured()
	text := e.page("/apps/todo")
	e.has(text, "<b>31</b> <small>of 512 MB</small>", "<b>1.5</b> <small>MB</small>", "<b>0.01</b> <small>cores</small>")
	e.hasNot(text, "1024", "of 1 core", "Held back", "/data is full")
	if n := strings.Count(text, "The limit is"); n != 1 {
		t.Error(n, "limits")
	}
}

func TestTheWorkerCantWriteOnTheNewPage(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	e.worker.report = fmt.Sprintf(`{"at":%d,"enforced":["memory","<b>evil</b>"],"apps":[
		{"name":"todo","owner":1,"limits":{"memory_mb":512},"set":{},"memory":7340032,"text":"<b>evil</b>","events":[{"at":%[1]d,"kind":"<b>evil</b>","value":1},{"at":%[1]d,"kind":"memory","value":"<b>evil</b>"}]},
		{"name":"stray","owner":1,"memory":1}]}`, time.Now().Unix())
	e.worker.enforced = today
	if err := e.p.measure(t.Context()); err != nil {
		t.Fatal(err)
	}
	text := e.page("/apps/todo") + e.page("/apps/todo?days=<b>evil</b>")
	e.has(text, "<b>7</b> <small>of 512 MB</small>")
	e.hasNot(text, "evil", "stray")
	// What went wrong with a version is someone else's words.
	e.p.db.Exec(`UPDATE versions SET state = 'failed', error = '<b>evil</b>'`)
	e.has(e.page("/apps/todo"), "What went wrong</figcaption><blockquote><bdi>&lt;b&gt;evil&lt;/b&gt;")
}

func TestNewPageWithTheAppServerAway(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	e.olderApps()
	e.points("todo", 8*time.Hour, 3*time.Hour, 100<<20)
	e.worker.enforced, e.worker.blind = today, true
	text := e.page("/apps/todo")
	e.has(text, "<figcaption>The app server says</figcaption>", "the worker hasn&#39;t looked yet", "hours old", "Running, version 1")
	e.worker.blind, e.worker.down = false, true
	text = e.page("/apps/todo")
	e.has(text, "<b>100</b> <small>of 512 MB</small>", "The app server doesn’t answer right now.", "Not known, version 1", "Not known while the app server doesn’t answer.", "<figure")
	e.hasNot(text, "Open app", "Held back", ", running")
	if !regexp.MustCompile(`numbers are [23] hours old`).MatchString(text) {
		t.Error(text)
	}
}

func TestNewPageBeforeAnythingWorks(t *testing.T) {
	e := setupNew(t)
	e.must(anna, "create_app", args{"name": "todo"})
	text := e.page("/apps/todo")
	e.has(text, "Nothing published yet", "None yet. Your agent makes the first one.", "Nothing measured yet", "The app keeps nothing yet")
	e.hasNot(text, "Open app", `/data"`)

	e.p.wait = 50 * time.Millisecond
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "slow")})
	e.waitFor("the build", func() bool { return strings.Contains(e.page("/apps/todo"), "Building version 1<") })
	text = e.page("/apps/todo")
	e.has(text, "Version 1, being built", "/apps/todo/versions/1/source")
	e.hasNot(text, "Open app", `class="say`)
	e.worker.Lock()
	e.worker.release = true
	e.worker.Unlock()
	e.waitFor("the app", func() bool { return strings.Contains(e.page("/apps/todo"), "Running, version 1<") })

	e.worker.Lock()
	e.worker.release = false
	e.worker.Unlock()
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "slow")})
	e.waitFor("the second build", func() bool {
		return strings.Contains(e.page("/apps/todo"), "Building version 2. Version 1 still runs")
	})
	e.has(e.page("/apps/todo"), "Open app", "Version 1, running")
}

func TestNewPageOfAStoppedApp(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	e.browse(anna, "POST", "/apps/todo/secrets/KEY", map[string][]string{"value": {"1"}}, nil)
	links := []string{`href="/apps/todo/secrets/KEY"`, `href="/apps/todo/secrets/KEY/remove"`}
	e.has(e.page("/apps/todo"), links...)
	e.hasNot(e.page("/apps/todo?done=KEY+is+set."), "KEY is set.")
	e.has(e.page("/apps/todo"), "Only you.", `href="/apps/todo/sharing"`)
	e.posted(anna, "todo", "change", "everyone")
	e.has(e.page("/apps/todo"), "Everyone who has access here.")

	e.worker.enforced = append(today, "crashes")
	e.app("todo", func(a *fakeApp) {
		a.stopped, a.use = true, args{"crashed": true, "events": []Event{{time.Now().Unix(), "crashes", 10}}}
	})
	e.measured()
	text := e.page("/apps/todo")
	e.has(text, "Stopped after crashes, version 1", "It crashed too often, so it was stopped.", "Version 1, stopped")
	e.has(text, `action="/apps/todo/start"`, "Stopped after 10 crashes in an hour")
	e.hasNot(text, "Open app", "your agent can just start it again")

	e.admin("POST", "/stop/todo")
	text = e.page("/apps/todo")
	e.has(text, "It was stopped by the operator.", "Stopped by the operator, version 1", ">KEY<", `href="/apps/todo/data"`)
	e.hasNot(text, append(links, "Open app", "crashed too often", "/start")...)
}

func TestNewPageOfAFormerCreator(t *testing.T) {
	e, _ := enforced(t)
	e.p.cfg.NewConsole = "everyone"
	e.role(bob, access.Creator)
	e.worker.enforced = today
	e.publish(bob, "bobs")
	e.browse(bob, "POST", "/apps/bobs/secrets/KEY", map[string][]string{"value": {"1"}}, nil)
	e.olderApps()
	e.app("bobs", func(a *fakeApp) {
		a.data, a.use = []byte("data"), args{"events": []Event{{time.Now().Unix(), "memory", 512}}}
	})
	e.measured()
	e.role(bob, access.Viewer)
	_, text := e.browse(bob, "GET", "/apps/bobs", nil, nil)
	e.has(text, "You can’t change this app any more", "<b>31</b> <small>of 512 MB</small>", "It ran out of memory", "<figure", `href="/apps/bobs/data"`, `href="/apps/bobs/versions/1/source"`)
	e.hasNot(text, "<form", "/secrets/", "KEY", "/remove", "go-back", "/delete", "/start", "Your agent can look for that", "the operator can allow it", `href="/connect"`)
	for _, path := range []string{"/apps/bobs/data", "/apps/bobs/versions/1/source"} {
		if status, _ := e.browse(bob, "GET", path, nil, nil); status != 200 {
			t.Error(path, status)
		}
	}
	// An app's page can't set the download off. The same from here works, as above.
	for _, from := range []string{"same-site", "cross-site"} {
		if status, _ := e.browse(bob, "GET", "/apps/bobs/data", nil, map[string]string{"Sec-Fetch-Site": from}); status != 400 {
			t.Error(from, status)
		}
	}
	if n := len(e.audited(maxDownloaded.event)); n != 1 {
		t.Error(n, "downloads")
	}
}
