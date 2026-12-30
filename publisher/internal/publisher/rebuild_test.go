package publisher

import (
	"fmt"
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
paused: skipped, as you stopped it. After a release, run this again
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
paused: skipped, as you stopped it. After a release, run this again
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
