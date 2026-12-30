package publisher

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// built ends the build that the worker is at, and returns which it was.
func (e *env) built(state string) string {
	e.t.Helper()
	e.worker.Lock()
	defer e.worker.Unlock()
	if len(e.worker.line) == 0 {
		e.t.Fatal("the worker has nothing to build")
	}
	first := e.worker.line[0]
	e.worker.line = e.worker.line[1:]
	var app string
	var version int
	fmt.Sscan(first, &app, &version)
	a := e.worker.apps[app]
	if a.states[version] = state; state == "live" {
		a.current = version
	}
	return first
}

func (e *env) line() []string {
	e.worker.Lock()
	defer e.worker.Unlock()
	return slices.Clone(e.worker.line)
}

func (e *env) waitForLine(want ...string) {
	e.t.Helper()
	e.waitFor(fmt.Sprint("the worker to have ", want), func() bool { return slices.Equal(e.line(), want) })
	time.Sleep(10 * e.p.poll)
	if got := e.line(); !slices.Equal(got, want) {
		e.t.Fatal(got)
	}
}

func (e *env) ask(who as, app string) {
	e.t.Helper()
	if _, err := e.p.Deploy(e.t.Context(), User{who.id, who.name}, app, e.upload(who, app, "Dockerfile", "FROM scratch")); err != nil {
		e.t.Fatal(err)
	}
}

func TestAuthorsTakeTurns(t *testing.T) {
	e, _ := setupRoles(t)
	e.p.wait = 0
	carl := as{"id-carl", "carl"}
	for app, who := range map[string]as{"zebra": anna, "ant": anna, "bobs": bob, "carls": carl} {
		e.role(who, access.Creator)
		e.must(who, "create_app", args{"name": app})
	}
	e.worker.byTurns = true
	ahead := func(who as, app, want string) {
		t.Helper()
		if text := e.must(who, "get_deployment", args{"app": app, "version": 1}); !strings.Contains(text, want) {
			t.Errorf("%s: %s, want %s", app, text, want)
		}
	}
	e.ask(anna, "zebra")
	e.waitForLine("zebra 1")
	e.ask(anna, "ant")
	ahead(anna, "ant", "waits for its turn: 1 deployment is ahead of it")
	e.ask(bob, "bobs")
	e.waitForLine("zebra 1", "bobs 1") // and not ant
	ahead(anna, "zebra", "still running (queued)")
	ahead(bob, "bobs", "1 deployment is ahead of it")
	ahead(anna, "ant", "2 deployments are ahead of it")
	e.ask(carl, "carls")
	e.waitForLine("zebra 1", "bobs 1", "carls 1")
	ahead(anna, "ant", "3 deployments are ahead of it")
	ahead(carl, "carls", "2 deployments are ahead of it")

	e.built("failed") // which ends a turn too
	e.waitForLine("bobs 1", "carls 1", "ant 1")
	ahead(anna, "ant", "2 deployments are ahead of it")
	for _, want := range []string{"bobs 1", "carls 1", "ant 1"} {
		if got := e.built("live"); got != want {
			t.Fatal(got)
		}
	}
	e.waitFor("the last", func() bool {
		return strings.Contains(e.must(anna, "get_deployment", args{"app": "ant", "version": 1}), "was deployed")
	})
}

// The release before sent them all at once.
func TestDeploymentsUnderWayFinishAfterAnUpdate(t *testing.T) {
	e := setup(t)
	for _, app := range []string{"one", "two"} {
		e.must(anna, "create_app", args{"name": app})
	}
	e.must(bob, "create_app", args{"name": "bobs"})
	e.worker.byTurns = true
	e.stop()
	for _, app := range []string{"one", "two"} {
		e.ask(anna, app)
		if _, err := e.p.send(t.Context(), app, 1); err != nil {
			t.Fatal(err)
		}
	}
	e.ask(bob, "bobs")
	e.start()
	e.p.wait = 0
	e.waitForLine("one 1", "two 1", "bobs 1")
	for range 3 {
		e.built("live")
	}
	e.waitFor("all of them", func() bool {
		all, err := e.p.allUnfinished(t.Context())
		return err == nil && len(all) == 0
	})
	// Another leader keeps the order.
	e.ask(anna, "two")
	e.ask(anna, "one")
	e.waitForLine("two 2")
	e.start()
	e.waitForLine("two 2")
	e.built("live")
	e.waitForLine("one 2")
}

func TestAStoppedAppsVersionLosesItsTurn(t *testing.T) {
	e := setup(t)
	e.p.wait = 0
	for _, app := range []string{"first", "stopped", "third"} {
		e.must(anna, "create_app", args{"name": app})
	}
	e.worker.byTurns = true
	e.ask(anna, "first")
	e.ask(anna, "stopped")
	e.waitForLine("first 1")
	e.admin("POST", "/stop/stopped")
	version := func(n int) string {
		return e.must(anna, "get_deployment", args{"app": "stopped", "version": n})
	}
	e.waitFor("the end of it", func() bool { return !strings.Contains(version(1), "waits for its turn") })
	wantText(t, version(1), "Version 1 of stopped failed", "the operator stopped the app")
	// It holds up nothing else of the same author.
	e.ask(anna, "third")
	e.built("live")
	e.waitForLine("third 1")
	e.built("live")
	// After a release it goes on, with a new version.
	e.admin("POST", "/release/stopped")
	e.waitForLine()
	e.ask(anna, "stopped")
	e.waitForLine("stopped 2")
	e.built("live")
	e.waitFor("the new one", func() bool { return strings.Contains(version(2), "was deployed") })
}
