package publisher

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestStateIsAsPrivateAsThePages(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	e.publish(anna, "todo")
	resp, text := e.open(anna, "GET", "/apps/todo/state", nil)
	if resp.StatusCode != 200 || len(text) != 16 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(resp.StatusCode, resp.Header, text)
	}
	theirs, theirText := e.open(bob, "GET", "/apps/todo/state", nil)
	_, noText := e.open(bob, "GET", "/apps/nope/state", nil)
	if theirs.StatusCode != 400 || strings.ReplaceAll(theirText, "todo", "nope") != noText {
		t.Error("tells whether there is an app", theirs.StatusCode, theirText, noText)
	}
	_, before := e.open(bob, "GET", "/state", nil)
	e.publish(anna, "second")
	if _, after := e.open(bob, "GET", "/state", nil); after != before {
		t.Error("tells of someone else's apps")
	}
}

func TestStateDiffersWhenThePageWould(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	e.worker.enforced = []string{"memory"}
	e.publish(anna, "todo")
	e.publish(anna, "other")
	e.stop() // or its jobs would correct what is written into the record below
	get := func(path string) string {
		t.Helper()
		resp, text := e.open(anna, "GET", path, nil)
		if resp.StatusCode != 200 {
			t.Fatal(path, resp.StatusCode, text)
		}
		return text
	}
	all, todo, other := get("/state"), get("/apps/todo/state"), get("/apps/other/state")
	step := func(what string, differs bool, change func()) {
		t.Helper()
		e.worker.Lock()
		change()
		e.worker.Unlock()
		nowAll, nowTodo := get("/state"), get("/apps/todo/state")
		if (nowAll != all) != differs || (nowTodo != todo) != differs {
			t.Errorf("%s: differs: %v, %v", what, nowAll != all, nowTodo != todo)
		}
		if nowAll != get("/state") || nowTodo != get("/apps/todo/state") {
			t.Errorf("%s: doesn't stay", what)
		}
		// The pages carry the same, so they load again only after the next change.
		if !strings.Contains(get("/"), `data-follow="/state" data-state="`+nowAll+`"`) || !strings.Contains(get("/apps/todo"), `data-follow="/apps/todo/state" data-state="`+nowTodo+`"`) {
			t.Errorf("%s: a page has another state", what)
		}
		if get("/apps/other/state") != other {
			t.Errorf("%s: another app's differs", what)
		}
		all, todo = nowAll, nowTodo
	}
	record := func(q string, a ...any) {
		if _, err := e.p.db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	a := e.worker.apps["todo"]
	step("nothing", false, func() {})
	step("memory in use", false, func() { a.use = args{"memory": 99 << 20, "milli_cpu": 300, "data": 5 << 20} })
	step("a secret", true, func() { a.secrets["KEY"] = "1" })
	step("another secret", true, func() { a.secrets["B"] = "1" })
	step("a secret's value", false, func() { a.secrets["KEY"] = "2" })
	step("a secret gone", true, func() { delete(a.secrets, "KEY") })
	step("crashed", true, func() { a.use = args{"crashed": true} })
	step("started again", true, func() { a.use = nil })
	step("a limit was hit", true, func() {
		record(`INSERT INTO hits (app, time, kind, value) VALUES ('todo', $1, 'memory', 512)`, time.Now().Unix())
	})
	step("stopped by the operator", true, func() { record(`UPDATE apps SET stopped = true WHERE name = 'todo'`) })
	step("released", true, func() { record(`UPDATE apps SET stopped = false WHERE name = 'todo'`) })
	step("a new version", true, func() {
		record(`INSERT INTO versions (app, version, created, state, upload) VALUES ('todo', 2, $1, 'building', 'x')`, time.Now().Unix())
	})
	step("it starts", true, func() {
		record(`UPDATE versions SET state = 'starting' WHERE app = 'todo' AND version = 2`)
	})
	step("it failed", true, func() {
		record(`UPDATE versions SET state = 'failed' WHERE app = 'todo' AND version = 2`)
	})

	e.worker.down = true
	if get("/state") == all || get("/apps/todo/state") == todo {
		t.Error("the same without the app server")
	}
	e.worker.down = false
	e.must(anna, "create_app", args{"name": "third"})
	if get("/state") == all || get("/apps/todo/state") != todo {
		t.Error("an app more")
	}
	e.browse(anna, "POST", "/apps/todo/secrets/NEW", url.Values{"value": {"1"}}, nil)
	if get("/apps/todo/state") == todo {
		t.Error("the same after setting a secret")
	}
}

// What a page carries is what the address answers, and says when to ask often.
// Someone's first app shows up by itself.
func TestTheFirstAppShowsUp(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	_, page := e.open(anna, "GET", "/", nil)
	_, before := e.open(anna, "GET", "/state", nil)
	e.must(anna, "create_app", args{"name": "todo"})
	if _, after := e.open(anna, "GET", "/state", nil); before == "" || !strings.Contains(page, `data-state="`+before+`"`) || after == before {
		t.Fatalf("%q, %q: %s", before, after, page)
	}
}

func TestFollowing(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	e.publish(anna, "todo")
	e.stop() // or its jobs would find out that version 2 isn't on the worker
	for _, busy := range []bool{false, true} {
		if busy {
			e.p.db.Exec(`INSERT INTO versions (app, version, created, state, upload) VALUES ('todo', 2, 1, 'building', 'x')`)
		}
		apps, _, err := e.p.Apps(t.Context(), User{ID: anna.id, Name: anna.name})
		if err != nil {
			t.Fatal(err)
		}
		f, err := e.p.following(t.Context(), "/state", apps)
		if _, text := e.open(anna, "GET", "/state", nil); err != nil || f.State != text || f.Busy != busy || f.Address != "/state" {
			t.Errorf("%v %+v, not %s", err, f, text)
		}
	}
}
