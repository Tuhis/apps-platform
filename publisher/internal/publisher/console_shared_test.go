package publisher

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

var tileRE = regexp.MustCompile(`(?s)<div class="tile( gray)?">.*?<bdi class="name">([^<]*)</bdi></b>(?:<span class="by">by <bdi class="name">([^<]*)</bdi>)?`)

// others are the apps of others on someone's page, as "app by author".
func (e *env) others(who as) (all []string, page string) {
	e.t.Helper()
	status, page := e.browse(who, "GET", "/", nil, nil)
	if status != 200 {
		e.t.Fatal(who.name, status, page)
	}
	for _, m := range tileRE.FindAllStringSubmatch(page, -1) {
		if m[3] == "" { // their own
			continue
		}
		all = append(all, m[2]+" by "+m[3])
		if link := strings.Count(page, `href="https://`+m[2]+`.apps.example.com"`); (m[1] == "") != (link == 2) || m[1] != "" && link != 0 {
			e.t.Errorf("%s: gray: %q, %d links", m[2], m[1], link)
		}
	}
	return all, page
}

func (e *env) wantOthers(who as, want ...string) string {
	e.t.Helper()
	got, page := e.others(who)
	if !slices.Equal(got, want) {
		e.t.Errorf("%s finds %q, not %q", who.name, got, want)
	}
	return page
}

func (e *env) stateOf(who as) string {
	e.t.Helper()
	resp, text := e.open(who, "GET", "/state", nil)
	if resp.StatusCode != 200 {
		e.t.Fatal(who.name, resp.StatusCode, text)
	}
	return text
}

func TestSharedWithYou(t *testing.T) {
	e, _ := shared(t) // annas todo has the guest bob
	e.browse(carl, "GET", "/", nil, nil)
	e.publish(erin, "poll")
	e.publish(erin, "hers")
	e.share("poll/everyone")

	has(t, e.wantOthers(bob, "poll by erin", "todo by anna"), "Two apps are shared with you.", "-Shared with you</h2>", "-hers", "To publish your own")
	has(t, e.wantOthers(carl, "poll by erin"), "One app is shared with you.", "-todo", "-hers")
	has(t, e.wantOthers(anna, "poll by erin"), "todo", " is running.", "Shared with you</h2>", `href="/apps/todo"`, "-hers", `-href="/apps/poll"`, "-To publish your own")
	has(t, e.wantOthers(erin), "Both apps are running.", "-Shared with you", "-todo")
	// Someone without a role is refused, also an operator.
	for range 2 {
		status, page := e.browse(dave, "GET", "/", nil, nil)
		if status != 403 {
			t.Error(status)
		}
		has(t, page, "-poll", "-todo")
		e.admin("POST", "/operator/id-dave/on")
	}

	// Before their first app, a creator gets both.
	e.role(carl, access.Creator)
	page := e.wantOthers(carl, "poll by erin")
	has(t, page, theSteps, "Connect your agent,", "Shared with you</h2>")
	if strings.Index(page, "Shared with you") > strings.Index(page, "claude plugin") {
		t.Error("the steps come first")
	}
	if _, connect := e.browse(carl, "GET", "/connect", nil, nil); strings.Contains(connect, "poll") || !strings.Contains(connect, theSteps) {
		t.Error(connect)
	}
	// And a former one.
	e.role(anna, access.Viewer)
	has(t, e.wantOthers(anna, "poll by erin"), `href="/apps/todo"`, "You can’t change these any more", "Shared with you</h2>", "To publish your own")
}

// The list has what the access check allows, for everyone and every app.
func TestTheListIsWhatOpens(t *testing.T) {
	e, _ := shared(t)
	e.publish(erin, "poll")
	e.share("poll/everyone")
	e.publish(erin, "hers")
	e.share("hers/add/id-bob")
	e.role(bob, access.Creator)
	e.publish(bob, "bobs")
	e.share("bobs/add/id-anna")
	for _, u := range []as{anna, bob, carl, erin} {
		got, _ := e.others(u)
		for app, author := range map[string]as{"todo": anna, "poll": erin, "hers": erin, "bobs": bob} {
			_, ok, err := e.p.access.MayOpen(t.Context(), u.id, app)
			if err != nil {
				t.Fatal(err)
			}
			if listed := slices.Contains(got, app+" by "+author.name); listed != (ok && author != u) {
				t.Errorf("%s, %s: listed %v, opens %v", u.name, app, listed, ok)
			}
		}
	}
}

func TestSharedFollowsWhatIsInForce(t *testing.T) {
	e, s := shared(t)
	states := map[string]bool{}
	step := func(what string, want ...string) {
		t.Helper()
		page := e.wantOthers(carl, want...)
		now := e.stateOf(carl)
		if !strings.Contains(page, `data-follow="/state" data-state="`+now+`"`) {
			t.Errorf("%s: the page has another state", what)
		}
		if now != e.stateOf(carl) {
			t.Errorf("%s: doesn't stay", what)
		}
		states[now] = true
	}
	step("nothing")
	nothing := e.stateOf(carl)
	e.share("todo/add/id-carl")
	step("a guest", "todo by anna")
	e.share("todo/remove/id-carl")
	step("removed")
	if e.stateOf(carl) != nothing {
		t.Error("tells of an app that isn't shared any more")
	}
	e.share("todo/everyone")
	step("open", "todo by anna")
	e.share("todo/invited")
	step("closed")

	e.stop() // or the leader would copy what waits
	noWrites(s)
	u := User{ID: anna.id, Name: anna.name}
	if inForce, err := e.p.Share(t.Context(), u, "todo", false, carl.id, byConsole); inForce || err != nil {
		t.Fatal(inForce, err)
	}
	step("shared and not in force")
	writes(s)
	if err := e.p.inForce(t.Context(), "todo"); err != nil {
		t.Fatal(err)
	}
	step("in force", "todo by anna")
	noWrites(s)
	if inForce, err := e.p.Restrict(t.Context(), u, "todo", false, carl.id, byConsole); inForce || err != nil {
		t.Fatal(inForce, err)
	}
	if _, ok, _ := e.p.access.MayOpen(t.Context(), carl.id, "todo"); !ok {
		t.Error("it is in force after all")
	}
	step("removed and not in force")
	writes(s)
	if err := e.p.inForce(t.Context(), "todo"); err != nil {
		t.Fatal(err)
	}
	// As after a restore: the record has a guest that OpenFGA was told to remove.
	e.exec(`INSERT INTO guests (app, user_id, rev, added) VALUES ('todo', 'id-carl', 1, 1)`)
	step("back from a backup")

	if len(states) != 2 {
		t.Errorf("%d states for two lists", len(states))
	}
	// Someone else's app that isn't shared changes nothing.
	e.exec(`DELETE FROM guests WHERE user_id = 'id-carl'`)
	e.exec(`UPDATE apps SET stopped = true WHERE name = 'todo'`)
	if e.stateOf(carl) != nothing {
		t.Error("tells of someone else's app")
	}
	e.exec(`UPDATE apps SET deleted = 1 WHERE name = 'todo'`)
	e.wantOthers(bob)
}

func TestSharedThatDoesNotRun(t *testing.T) {
	e, _ := shared(t)
	e.must(anna, "create_app", args{"name": "empty"})
	e.share("empty/add/bob")
	has(t, e.wantOthers(bob, "todo by anna"), "-empty")

	const down = "Not running right now"
	last := e.stateOf(bob)
	step := func(what string, isDown bool, change func()) {
		t.Helper()
		change()
		page := e.wantOthers(bob, "todo by anna")
		if strings.Contains(page, down) != isDown {
			t.Errorf("%s: down: %v", what, !isDown)
		}
		has(t, page, "One app is shared with you.", "-operator has", "-by the operator", "-crash", "-Stopped", "-app server")
		now := e.stateOf(bob)
		if now == last {
			t.Errorf("%s: /state is the same", what)
		}
		last = now
	}
	step("the operator stops it", true, func() { e.admin("POST", "/stop/todo") })
	step("released", false, func() { e.admin("POST", "/release/todo") })
	step("crashed", true, func() { e.app("todo", func(a *fakeApp) { a.stopped, a.use = true, args{"crashed": true} }) })
	step("started", false, func() { e.app("todo", func(a *fakeApp) { a.stopped, a.use = false, nil }) })
	step("lost", true, func() {
		e.worker.Lock()
		delete(e.worker.apps, "todo")
		e.worker.Unlock()
	})

	// Nobody knows, and it may well open.
	e.worker.Lock()
	e.worker.down = true
	e.worker.Unlock()
	const away = "The app server doesn’t answer right now."
	has(t, e.wantOthers(bob, "todo by anna"), away, "The apps may be away too.", "-"+down)
	if e.stateOf(bob) == last {
		t.Error("the same state without the app server")
	}
	e.role(bob, access.Creator)
	has(t, e.wantOthers(bob, "todo by anna"), away, theSteps, "-"+down)
}

func TestSharedWithoutAnAnswer(t *testing.T) {
	e, s := shared(t)
	e.publish(erin, "poll")
	e.share("poll/everyone")
	before := e.stateOf(bob)
	path := "/batch-check"
	s.DropPath.Store(&path)
	s.Drop.Store(1 << 30)
	const cant = "Which apps you can open can’t be told right now."
	page := e.wantOthers(bob)
	has(t, page, cant, "Try again in a few minutes.", "-Nothing is shared", "-todo", "-poll", "-"+before)
	has(t, e.wantOthers(anna), "todo", " is running.", "Shared with you</h2>", cant, "-poll")
	e.role(carl, access.Creator)
	has(t, e.wantOthers(carl), theSteps, cant, "-poll")
	// A page that has a list keeps it.
	if resp, _ := e.open(bob, "GET", "/state", nil); resp.StatusCode != 503 {
		t.Error(resp.StatusCode)
	}
	if resp, _ := e.open(anna, "GET", "/apps/todo/state", nil); resp.StatusCode != 200 {
		t.Error("an app's own page doesn't need it", resp.StatusCode)
	}
	s.Drop.Store(0)
	if after := e.stateOf(bob); after != before {
		t.Error("another state for the same list")
	}
	s.Fail("stopped")
	if status, page := e.browse(bob, "GET", "/", nil, nil); status != 503 || strings.Contains(page, "todo") {
		t.Error(status, page)
	}
}
