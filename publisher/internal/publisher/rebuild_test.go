package publisher

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestRebuildAll(t *testing.T) {
	e := setup(t)
	for _, app := range []string{"broken", "never", "paused", "todo"} {
		e.must(anna, "create_app", args{"name": app})
	}
	deploy := func(app, index string) {
		e.must(anna, "deploy", args{"app": app, "upload_id": e.upload(anna, app, "Dockerfile", "FROM scratch", "index.html", index)})
	}
	deploy("todo", "one")
	deploy("todo", "two")
	e.must(anna, "rollback", args{"app": "todo", "version": 1})
	value := "x"
	for _, name := range []string{"KEY", "OLD"} {
		if err := e.p.SetSecret(t.Context(), User{ID: anna.id, Name: anna.name}, "todo", name, &value); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.p.SetSecret(t.Context(), User{ID: anna.id, Name: anna.name}, "todo", "OLD", nil); err != nil {
		t.Fatal(err)
	}
	deploy("paused", "")
	deploy("broken", "")
	e.admin("POST", "/stop/paused")
	sent := e.events("")

	e.worker.down = true
	if got := e.admin("POST", "/rebuild-all"); !strings.Contains(got, "doesn't answer") {
		t.Fatal(got)
	}
	e.worker.down = false
	clear(e.worker.apps) // a new disk
	// An attempt that failed has used up a number there.
	e.worker.apps["broken"] = &fakeApp{last: 1, states: map[int]string{1: "failed"}, files: map[int]map[string]string{}}
	e.worker.refuse = 507
	want := `broken: version 2 failed: no thanks
paused: skipped, as it is stopped, by you or while its author is paused. Run this again when it isn't
todo: live again, as version 3
todo: its author must set these secrets again: KEY
done`
	if got := e.admin("POST", "/rebuild-all"); got != want {
		t.Fatal(got)
	}
	if got := fmt.Sprint(e.worker.apps["todo"].files[3]); got != "map[Dockerfile:FROM scratch index.html:one]" {
		t.Fatal(got)
	}
	want = `broken: live again, as version 3
paused: skipped, as it is stopped, by you or while its author is paused. Run this again when it isn't
todo: still there
todo: its author must set these secrets again: KEY
done`
	if got := e.admin("POST", "/rebuild-all"); got != want {
		t.Fatal(got)
	}
	if err := e.p.SetSecret(t.Context(), User{ID: anna.id, Name: anna.name}, "todo", "KEY", &value); err != nil {
		t.Fatal(err)
	}
	if got := e.admin("POST", "/rebuild-all"); strings.Contains(got, "KEY") {
		t.Fatal(got)
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "live version: 3") {
		t.Fatal(text)
	}
	if got := e.events(""); got != sent {
		t.Fatalf("notifications: %q", got)
	}
}

// rebuilt is what the page says about the last run.
func (e *env) rebuilt(p *Publisher) string {
	e.t.Helper()
	s, err := p.lastRebuild(e.t.Context())
	if err != nil || s == nil {
		e.t.Fatal(s, err)
	}
	page := rebuildPage(s)
	text := page.Heading
	for _, a := range page.Apps {
		text += "\n" + a.Name + ": " + a.State.Text
		if a.Lost > 0 {
			text += fmt.Sprintf(", %d lost", a.Lost)
		}
	}
	return text
}

func TestARebuildIsStored(t *testing.T) {
	e := setup(t)
	me := anna.user()
	for _, app := range []string{"broken", "busy", "gone", "paused", "stays"} {
		e.publish([]as{anna, bob}[len(app)%2], app)
	}
	value := "x"
	for app, who := range map[string]as{"gone": anna, "stays": bob} {
		for _, name := range []string{"KEY", "OTHER"} {
			if err := e.p.SetSecret(t.Context(), who.user(), app, name, &value); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.admin("POST", "/stop/paused")
	e.worker.Lock()
	for name, a := range e.worker.apps {
		if name == "stays" {
			delete(a.secrets, "KEY")
		} else {
			delete(e.worker.apps, name)
		}
	}
	e.worker.refuse = 507 // for broken, the first
	e.worker.Unlock()
	unlock, err := e.p.lock(t.Context(), "busy")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if last, err := e.p.lastRebuild(t.Context()); last != nil || err != nil {
		t.Fatal(last, err)
	}
	run, err := e.p.startRebuild(t.Context(), me)
	if err != nil {
		t.Fatal(err)
	}
	<-run.do(func(string, ...any) {}) // nobody listens
	want := `The last rebuild
broken: Version 2 didn’t work
busy: Failed before it got a version
gone: Live again, as version 2, 2 lost
paused: Skipped, as an operator stopped it
stays: Still there, 1 lost`
	if got := e.rebuilt(e.p); got != want {
		t.Fatal(got)
	}
	s, _ := e.p.lastRebuild(t.Context())
	if page := rebuildPage(s); page.By != "anna" || page.Ended.IsZero() || page.Apps[1].Why != "Another change to busy is under way. Try again in a minute." {
		t.Fatalf("%+v", page)
	}
	if got := e.audited("rebuild.deployed"); len(got) != 2 || !strings.HasPrefix(got[0], "id-anna: version 2") {
		t.Fatal(got)
	}
	// It isn't one of the deployments that anna may make.
	if got := e.audited("deploy.started"); len(got) != 5 {
		t.Fatal(got)
	}
	e.admin("POST", "/delete/gone")
	if got := e.rebuilt(e.p); !strings.Contains(got, "gone: Got version 2, and was deleted since") {
		t.Fatal(got)
	}
	// The command's run is stored too.
	e.admin("POST", "/rebuild-all")
	if s, _ := e.p.lastRebuild(t.Context()); s.by.ID != operator.ID || s.ended.IsZero() || rebuildPage(s).By != "" {
		t.Fatalf("%+v", s)
	}
}

// The publisher stops in the middle, once before an app has its version and
// once after. The other copy tells, and starts it again.
func TestARebuildThatWasCutShort(t *testing.T) {
	first, e, _ := two(t)
	for _, app := range []string{"a-one", "b-two", "c-three"} {
		first.publish(anna, app)
	}
	e.worker.Lock()
	clear(e.worker.apps)
	e.worker.byTurns = true // it doesn't get far with the first
	e.worker.Unlock()

	run, err := e.p.startRebuild(t.Context(), anna.user())
	if err != nil {
		t.Fatal(err)
	}
	done := run.do(func(string, ...any) {})
	e.waitFor("the first app's version", func() bool { return strings.Contains(e.rebuilt(first.p), "Version 2 is on its way") })
	if got := first.rebuilt(first.p); got != "A rebuild is under way\na-one: Version 2 is on its way\nb-two: Waits for its turn\nc-three: Waits for its turn" {
		t.Fatal(got)
	}
	// There is one at a time, whoever starts it.
	if got := first.admin("POST", "/rebuild-all"); !strings.Contains(got, "a rebuild is under way") {
		t.Fatal(got)
	}
	if _, err := first.p.startRebuild(t.Context(), bob.user()); err == nil {
		t.Fatal("two at a time")
	}
	if err := e.p.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	if got := first.rebuilt(first.p); got != "The last rebuild was cut short\na-one: Version 2 is on its way\nb-two: Not reached\nc-three: Not reached" {
		t.Fatal(got)
	}
	// The version is seen through all the same.
	first.waitFor("the app server to have it", func() bool { return slices.Equal(first.line(), []string{"a-one 2"}) })
	e.worker.Lock()
	e.worker.byTurns, e.worker.apps["a-one"].states[2], e.worker.apps["a-one"].current = false, "live", 2
	e.worker.Unlock()
	e.waitFor("the version", func() bool {
		return first.rebuilt(first.p) == "The last rebuild was cut short\na-one: Live again, as version 2\nb-two: Not reached\nc-three: Not reached"
	})

	// Again, and now it ends before b-two has a version: its record has to wait.
	third, _, _ := first.another()
	run, err = third.startRebuild(t.Context(), anna.user())
	if err != nil {
		t.Fatal(err)
	}
	tx, err := first.p.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('transaction', 0))`); err != nil {
		t.Fatal(err)
	}
	done = run.do(func(string, ...any) {})
	first.waitFor("b-two's turn", func() bool { return strings.Contains(first.rebuilt(first.p), "b-two: Its turn now") })
	third.Close()
	<-done
	tx.Rollback()
	if got := first.rebuilt(first.p); got != "The last rebuild was cut short\na-one: Still there\nb-two: Interrupted\nc-three: Not reached" {
		t.Fatal(got)
	}
	if got := first.admin("POST", "/rebuild-all"); got != "a-one: still there\nb-two: live again, as version 2\nc-three: live again, as version 2\ndone" {
		t.Fatal(got)
	}
	if got := first.rebuilt(first.p); got != "The last rebuild\na-one: Still there\nb-two: Live again, as version 2\nc-three: Live again, as version 2" {
		t.Fatal(got)
	}
}

// From the page it goes on when the browser is closed.
func TestARebuildGoesOnWithoutTheBrowser(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	e.worker.Lock()
	clear(e.worker.apps)
	e.worker.byTurns = true
	e.worker.Unlock()
	status, to, _ := e.send(olga, "/operator/repairs/rebuild", nil, nil) // answered at once, and the connection is over
	if status != 303 || to != "/operator/repairs" {
		t.Fatal(status, to)
	}
	e.see(to, "A rebuild is under way", "todo Waits for its turn")
	if status, _, text := e.send(olga, "/operator/repairs/rebuild", nil, nil); status != 400 || !strings.Contains(text, "under way already") {
		t.Fatal(status, text)
	}
	for _, app := range []string{"poll", "todo"} {
		e.waitFor(app, func() bool {
			e.worker.Lock()
			defer e.worker.Unlock()
			a := e.worker.apps[app]
			if a == nil || a.states[2] == "" {
				return false
			}
			a.states[2], a.current = "live", 2
			return true
		})
	}
	e.waitFor("the end", func() bool { s, err := e.p.lastRebuild(t.Context()); return err == nil && !s.ended.IsZero() })
	e.see(to, "poll Live again, as version 2", "todo Live again, as version 2", "Started by olga")
}
