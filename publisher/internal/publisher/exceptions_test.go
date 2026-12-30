package publisher

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// limits is the operator's command.
func (e *env) limits(app, user string, set ...string) string {
	q := url.Values{"set": set}
	if user != "" {
		q.Set("user", user)
	} else {
		q.Set("app", app)
	}
	return e.admin("POST", "/limits?"+q.Encode())
}

func (e *env) wantLimits(app string, l Limits, o OwnerLimits) {
	e.t.Helper()
	e.worker.Lock()
	defer e.worker.Unlock()
	if a := e.worker.apps[app]; a == nil || a.Limits != l || a.OwnerLimits != o {
		e.t.Fatalf("the worker has %+v for %s", a, app)
	}
}

func TestOneAppsLimits(t *testing.T) {
	e := setup(t)
	e.worker.enforced = today
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	if got := e.limits("todo", ""); !strings.Contains(got, "memory: 512 MB, the default") || !strings.Contains(got, "cpu: 1000 thousandths of a core, the default") || !strings.Contains(got, "It uses 31 MB of memory (at most 88 in the last hour)") {
		t.Fatal(got)
	}
	got := e.limits("todo", "", "memory=1024", "data=5120")
	if !strings.Contains(got, "memory: 1024 MB\n") || !strings.Contains(got, "data: 5120 MB\n") || !strings.Contains(got, "cpu: 1000 thousandths of a core, the default") {
		t.Fatal(got)
	}
	want := Limits{MemoryMB: 1024, DataMB: 5120}
	e.wantLimits("todo", want, OwnerLimits{}) // without a deployment
	e.wantLimits("poll", Limits{}, OwnerLimits{})

	// It lasts.
	deploy := func() {
		e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	}
	deploy()
	e.wantLimits("todo", want, OwnerLimits{})
	if q := e.worker.queries["todo"]; !strings.Contains(q, "data_mb=5120&memory_mb=1024") {
		t.Fatal(q)
	}
	e.must(anna, "rollback", args{"app": "todo", "version": 1})
	e.app("todo", func(a *fakeApp) { a.Limits = Limits{} }) // as if the version had brought its own
	e.measured()
	e.wantLimits("todo", want, OwnerLimits{})
	e.start()
	clear(e.worker.apps)
	if got := e.admin("POST", "/rebuild-all"); !strings.Contains(got, "todo: live again") {
		t.Fatal(got)
	}
	e.wantLimits("todo", want, OwnerLimits{})
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "31 of 1024 MB") || !strings.Contains(text, "31 of 512 MB") {
		t.Fatal(text)
	}

	// One more, and all back.
	e.limits("todo", "", "cpu=1500")
	want.MilliCPU = 1500
	e.wantLimits("todo", want, OwnerLimits{})
	if got := e.limits("todo", "", "default"); !strings.Contains(got, "memory: 512 MB, the default") {
		t.Fatal(got)
	}
	e.wantLimits("todo", Limits{}, OwnerLimits{})
	deploy()
	e.wantLimits("todo", Limits{}, OwnerLimits{})

	// A deleted app's go with it.
	e.limits("todo", "", "memory=1024")
	e.must(anna, "delete_app", args{"app": "todo"})
	if got := e.limits("todo", ""); !strings.Contains(got, "no app called") {
		t.Fatal(got)
	}
	e.publish(anna, "todo")
	e.wantLimits("todo", Limits{}, OwnerLimits{})
}

func TestRefusedLimits(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	if got := e.limits("todo", "", "memory=1024"); !strings.Contains(got, "too old") {
		t.Fatal(got)
	}
	e.worker.enforced = today
	e.measured()
	e.limits("todo", "", "memory=600")
	e.app("todo", func(a *fakeApp) { a.use = args{"memory": 310 << 20} })
	for set, want := range map[string]string{"memory=5000": "at most 4096 MB of memory", "memory=200": "it uses 310 MB now",
		"memory=": "isn't a limit", "memory=-1": "isn't a limit", "memory=0": "isn't a limit", "memory=1GB": "isn't a limit", "disk=5": "isn't a limit", "x": "isn't a limit", "memory=9999999999": "isn't a limit"} {
		if got := e.limits("todo", "", set); !strings.Contains(got, want) {
			t.Errorf("%s: %s", set, got)
		}
		e.wantLimits("todo", Limits{MemoryMB: 600}, OwnerLimits{})
	}
	for _, set := range [][]string{{"memory=700", "memory=800"}, {"default", "memory=700"}, {"memory=700", "default"}} {
		if got := e.limits("todo", "", set...); !strings.Contains(got, "isn't a limit") {
			t.Error(set, got)
		}
	}
	if got := e.limits("todo", "", "memory=310", "data=1"); !strings.Contains(got, "memory: 310 MB") { // data below the use is fine
		t.Fatal(got)
	}
	e.worker.down = true
	if got := e.limits("todo", "", "memory=700"); !strings.Contains(got, "nothing is changed") {
		t.Fatal(got)
	}
	if got := e.limits("todo", ""); !strings.Contains(got, "memory: 310 MB") {
		t.Fatal(got)
	}
	e.worker.down = false
	// Nothing that was refused comes along later.
	e.measured()
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	e.wantLimits("todo", Limits{MemoryMB: 310, DataMB: 1}, OwnerLimits{})
	for _, app := range []string{"nope", "", "a/b"} {
		if got := e.limits(app, "", "memory=700"); !strings.Contains(got, "no app called") {
			t.Error(got)
		}
	}
}

func TestTheWorkerFailsToChangeLimits(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced, e.worker.blind = today, true
	if got := e.limits("todo", "", "memory=700"); !strings.Contains(got, "nothing is changed") || !strings.Contains(got, "hasn't looked yet") || len(e.worker.told) != 0 {
		t.Fatal(got)
	}
	for _, got := range []string{e.limits("todo", ""), e.limits("", "anna")} {
		if !strings.Contains(got, "memory: the default") || !strings.Contains(got, "hasn't looked yet") {
			t.Fatal(got)
		}
	}
	e.worker.blind, e.worker.noLimits = false, 500
	for _, got := range []string{e.limits("todo", "", "memory=700"), e.limits("", "anna", "memory=3000")} {
		if strings.Contains(got, "nothing is changed") || !strings.Contains(got, "the record isn't changed") || !strings.Contains(got, "no such limits") {
			t.Fatal(got)
		}
	}
	// It had saved them all the same, and gets the record's again.
	e.app("todo", func(a *fakeApp) { a.Owner, a.Limits = e.number(anna), Limits{MemoryMB: 700} })
	e.worker.noLimits = 0
	e.measured()
	e.wantLimits("todo", Limits{}, OwnerLimits{})
	if got := e.limits("todo", "", "memory=700"); !strings.Contains(got, "memory: 700 MB\n") {
		t.Fatal(got)
	}
}

func TestOnePersonsLimits(t *testing.T) {
	e := setup(t)
	e.worker.enforced = append(today, "owner_memory", "disk")
	e.must(anna, "create_app", args{"name": "a-new-one"})
	if got := e.limits("", "anna", "memory=3000"); !strings.Contains(got, "nothing to apply this to yet") || !strings.Contains(got, "memory: 3000 MB") {
		t.Fatal(got)
	}
	e.publish(anna, "todo")
	e.publish(bob, "bobs")
	e.wantLimits("todo", Limits{}, OwnerLimits{MemoryMB: 3000}) // with the deployment
	e.limits("todo", "", "memory=1024")
	if got := e.limits("", "anna", "memory=4096", "disk=61440"); strings.Contains(got, "yet") || !strings.Contains(got, "Limits of all apps of anna:\n  memory: 4096 MB\n  disk: 61440 MB\nThey use") {
		t.Fatal(got)
	}
	want := OwnerLimits{4096, 61440}
	e.wantLimits("todo", Limits{MemoryMB: 1024}, want)
	e.wantLimits("bobs", Limits{}, OwnerLimits{})
	told := len(e.worker.told)
	e.measured()
	if len(e.worker.told) != told {
		t.Fatal("told again", e.worker.told)
	}
	e.worker.Lock()
	e.worker.owners[e.number(anna)] = OwnerLimits{} // it lost them
	e.worker.Unlock()
	e.measured()
	if got := e.worker.owners[e.number(anna)]; got != want {
		t.Fatal(got)
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "of 4096 MB of memory") {
		t.Fatal(text)
	}
	if got := e.limits("", "anna", "memory=9000"); !strings.Contains(got, "the worker refused") {
		t.Fatal(got)
	}
	clear(e.worker.apps)
	e.admin("POST", "/rebuild-all")
	e.wantLimits("todo", Limits{MemoryMB: 1024}, want)
	e.limits("", "anna", "default")
	e.wantLimits("todo", Limits{MemoryMB: 1024}, OwnerLimits{})

	if got := e.limits("", "nobody", "memory=1"); !strings.Contains(got, "nobody with that name") {
		t.Fatal(got)
	}
	// A name that looks like an ID never stands for the person who has it.
	id := "0b0b0b0b-0000-4000-8000-00000000000b"
	e.visit(as{"id-eve", id})
	if got := e.limits("", id, "memory=3000"); !strings.Contains(got, "nobody with the ID") {
		t.Fatal(got)
	}
	e.visit(as{"id-anna-2", "anna"})
	if got := e.limits("", "anna", "memory=3000"); !strings.Contains(got, "id-anna or id-anna-2") {
		t.Fatal(got)
	}
	if got := e.limits("", "id-anna", "memory=3000"); !strings.Contains(got, "3000 MB") {
		t.Fatal(got)
	}
	e.wantLimits("todo", Limits{MemoryMB: 1024}, OwnerLimits{MemoryMB: 3000})
}

// The leader compares the worker with the record at any time, also between the
// two halves of a change.
func TestTheLeaderLeavesAChangeAlone(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	e.worker.enforced = append(today, "owner_memory")
	e.measured()
	tx, err := e.p.db.Begin() // the record has to wait
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('transaction', 0))`); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- e.limits("", "anna", "memory=3000") }()
	number := e.number(anna)
	has := func() int64 {
		e.worker.Lock()
		defer e.worker.Unlock()
		return e.worker.owners[number].MemoryMB
	}
	e.waitFor("the worker to know", func() bool { return has() == 3000 })
	use, err := e.p.worker.usage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	record, err := e.p.orders(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	clear(e.p.corrections)
	if err := e.p.correct(t.Context(), use, record); err != nil || has() != 3000 {
		t.Fatal(has(), err)
	}
	tx.Rollback()
	if got := <-done; !strings.Contains(got, "memory: 3000 MB\n") {
		t.Fatal(got)
	}
	if e.measured(); has() != 3000 {
		t.Fatal(has())
	}
	e.limits("", "anna", "memory=3500") // the locks are free again
	if has() != 3500 {
		t.Fatal(has())
	}
}

func TestLimitsChangedDuringADeployment(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.enforced = append(today, "owner_memory")
	e.worker.Lock()
	e.worker.before = func(r *http.Request) {
		if r.Method == "PUT" && r.URL.Path == "/v1/apps/todo/deployments/2" { // it brings what was true before
			e.p.db.Exec(`UPDATE apps SET memory_mb = 600 WHERE name = 'todo'`)
			e.p.db.Exec(`UPDATE users SET memory_mb = 3000 WHERE id = $1`, anna.id)
		}
	}
	e.worker.Unlock()
	deploy := func() {
		e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	}
	deploy()
	want, owner := Limits{MemoryMB: 600}, OwnerLimits{MemoryMB: 3000}
	e.wantLimits("todo", want, owner)
	told := len(e.worker.told)
	if deploy(); len(e.worker.told) != told {
		t.Fatal("told again without a change", e.worker.told)
	}
	e.wantLimits("todo", want, owner)
}
