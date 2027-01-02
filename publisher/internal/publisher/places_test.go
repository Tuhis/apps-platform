package publisher

import (
	"crypto/hpke"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// byHand hands requests to a fake worker, as the way to a computer would.
type byHand struct{ http.Handler }

func (h byHand) RoundTrip(r *http.Request) (resp *http.Response, err error) {
	rw := httptest.NewRecorder()
	defer func() {
		if recover() != nil { // it broke off
			resp, err = nil, http.ErrServerClosed
		}
	}()
	if r.Body == nil {
		r.Body = http.NoBody
	}
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		h.ServeHTTP(rw, r)
	}()
	select {
	case broke := <-done:
		if broke != nil {
			return nil, http.ErrServerClosed
		}
		return rw.Result(), nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// ways are the computers that are connected.
type ways struct {
	sync.Mutex
	by map[string]http.RoundTripper
}

func (w *ways) set(id string, by http.RoundTripper) {
	w.Lock()
	defer w.Unlock()
	w.by[id] = by
}

// homes lets e have computers.
func (e *env) homes() *ways {
	e.t.Helper()
	w := &ways{by: map[string]http.RoundTripper{}}
	e.cfg.Reach = func(id, _ string) http.RoundTripper {
		w.Lock()
		defer w.Unlock()
		return w.by[id]
	}
	e.start()
	e.p.wait = 2 * time.Second
	return w
}

// home connects a computer of someone who was here before.
func (e *env) home(w *ways, who as, id string) *fakeWorker {
	e.t.Helper()
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		e.t.Fatal(err)
	}
	public := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	s, err := newSealer(public)
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec(`INSERT INTO computers (id, owner, name, key, added) VALUES ($1, $2, $1, $3, 1)`, id, who.id, public)
	f := &fakeWorker{apps: map[string]*fakeApp{}, owners: map[int64]OwnerLimits{}, queries: map[string]string{}, keys: map[string]hpke.PrivateKey{s.id: key}, enforced: []string{"memory", "cpu", "data"}}
	w.set(id, byHand{f})
	return f
}

// place creates an app on a computer, by the ID of that.
func (e *env) place(who as, app, id string) {
	e.t.Helper()
	all, err := e.p.computers(e.t.Context(), "id = $1", id)
	if err != nil || len(all) != 1 {
		e.t.Fatal(all, err)
	}
	e.must(who, "create_app", args{"name": app, "run_on": all[0].name})
}

func (e *env) deployed(who as, app string) {
	e.t.Helper()
	if text := e.must(who, "deploy", args{"app": app, "upload_id": e.upload(who, app, "Dockerfile", "FROM scratch")}); !strings.Contains(text, "deployed") {
		e.t.Fatal(text)
	}
}

func (e *env) tend(id string) {
	e.t.Helper()
	all, err := e.p.computers(e.t.Context(), "id = $1", id)
	if err != nil || len(all) != 1 {
		e.t.Fatal(all, err)
	}
	if _, err := e.p.tendHome(e.t.Context(), all[0], nil); err != nil {
		e.t.Fatal(err)
	}
}

func (f *fakeWorker) has(app string) bool {
	f.Lock()
	defer f.Unlock()
	return f.apps[app] != nil
}

func TestEachAppsOrdersGoToItsPlace(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "create_app", args{"name": "there"})
	attic := e.home(w, anna, "attic")
	e.place(anna, "here", "attic")
	e.deployed(anna, "there")
	e.deployed(anna, "here")
	if !attic.has("here") || attic.has("there") || !e.worker.has("there") || e.worker.has("here") {
		t.Fatal("an app is in the wrong place")
	}
	if q := attic.queries["here"]; q != "" {
		t.Error("a computer was told the cloud's limits: ", q)
	}

	attic.logs, e.worker.logs = "from the attic", "from the cloud"
	for app, want := range map[string]string{"here": "from the attic", "there": "from the cloud"} {
		if text := e.must(anna, "get_logs", args{"app": app}); !strings.Contains(text, want) {
			t.Error(app, text)
		}
	}
	e.deployed(anna, "here")
	e.must(anna, "rollback", args{"app": "here", "version": 1})
	if got := attic.apps["here"].current; got != 1 {
		t.Error("the version is ", got)
	}

	// Sealed for that computer, also though the cloud has no key here.
	value := "s3cret"
	if err := e.p.SetSecret(t.Context(), User{anna.id, anna.name}, "here", "KEY", &value); err != nil {
		t.Fatal(err)
	}
	if got := attic.apps["here"].runs["KEY"]; got != value {
		t.Errorf("the app got %q", got)
	}

	// What the operator does.
	if err := e.p.AdminStop(t.Context(), operator, "here"); err != nil || !attic.apps["here"].stopped {
		t.Error("not stopped: ", err)
	}
	if err := e.p.AdminRelease(t.Context(), operator, "here"); err != nil || attic.apps["here"].stopped {
		t.Error("not started: ", err)
	}
	if _, err := e.p.setAppLimits(t.Context(), operator, "here", []string{"memory=1024"}); err == nil {
		t.Error("the operator set a limit at home")
	}

	e.must(anna, "delete_app", args{"app": "here"})
	if attic.has("here") || !e.worker.has("there") {
		t.Error("the wrong app was deleted")
	}
}

func TestAComputerThatIsAwayHoldsUpOnlyItsOwnApps(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "create_app", args{"name": "there"})
	e.must(bob, "create_app", args{"name": "bobs"})
	attic := e.home(w, anna, "attic")
	e.home(w, bob, "cellar")
	e.place(anna, "here", "attic")
	e.place(anna, "second", "attic")
	e.place(bob, "below", "cellar")
	e.deployed(anna, "here")
	again, late := e.upload(anna, "here", "Dockerfile", "FROM scratch"), e.upload(anna, "second", "Dockerfile", "FROM scratch")
	attic.byTurns = true
	if _, err := e.p.Deploy(t.Context(), User{anna.id, anna.name}, "second", late); err != nil {
		t.Fatal(err)
	}
	e.waitFor("the computer to get it", func() bool { return attic.has("second") })
	e.tend("attic")

	release := make(chan struct{})
	hang := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
		panic(http.ErrAbortHandler)
	})
	for how, by := range map[string]http.RoundTripper{"gone": nil, "hanging": byHand{hang}} {
		w.set("attic", by)
		// Refused at once.
		if how == "gone" {
			began := time.Now()
			e.refused(anna, "deploy", args{"app": "here", "upload_id": again}, "the computer attic, where this app runs, doesn't answer. It last answered at 20")
			if took := time.Since(began); took > 2*time.Second {
				t.Error("refused after ", took)
			}
		}
		// The same author's others, and other people's.
		e.deployed(anna, "there")
		e.deployed(bob, "bobs")
		e.deployed(bob, "below")
		began := time.Now()
		text := e.must(bob, "list_apps", nil)
		if took := time.Since(began); took > 2*time.Second || !strings.Contains(text, "running") || strings.Contains(text, "unknown") {
			t.Error(how, took, text)
		}
	}
	w.set("attic", nil)
	close(release)
	all, _, err := e.p.Apps(t.Context(), User{anna.id, anna.name})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if away := s.Name != "there"; s.Away != away || (s.State == workerAway) != (s.Name == "here" || s.Name == "second") {
			t.Error(s.Name, s.State, s.Away)
		}
	}
	e.must(anna, "delete_app", args{"app": "there"})
	if e.worker.has("there") {
		t.Error("the app in the cloud wasn't deleted")
	}

	// The one under way waits, and ends after an hour.
	time.Sleep(50 * time.Millisecond)
	if v, err := getVersion(t.Context(), e.p.db, "second", 1); err != nil || v.done() {
		t.Fatal(v, err)
	}
	e.exec(`UPDATE computers SET seen = seen - 3700 WHERE id = 'attic'`)
	e.exec(`UPDATE versions SET created = created - 3700 WHERE app = 'second'`)
	e.waitFor("the deployment to end", func() bool {
		v, err := getVersion(t.Context(), e.p.db, "second", 1)
		return err == nil && v.State == "failed" && strings.Contains(v.Error, "didn't answer for an hour")
	})
}

func TestWhatHappenedWhileAComputerWasAway(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "create_app", args{"name": "other"})
	attic := e.home(w, anna, "attic")
	for _, app := range []string{"gone", "stays", "halted"} {
		e.place(anna, app, "attic")
		e.deployed(anna, app)
	}
	w.set("attic", nil)
	e.must(anna, "delete_app", args{"app": "gone"})
	if err := e.p.AdminStop(t.Context(), operator, "halted"); err == nil {
		t.Error("nobody said that it may still run")
	}
	value := "later"
	if err := e.p.SetSecret(t.Context(), User{anna.id, anna.name}, "stays", "KEY", &value); err != nil {
		t.Fatal(err)
	}
	// The name is free for the same author, and in the cloud again.
	e.must(anna, "create_app", args{"name": "gone"})
	e.deployed(anna, "gone")
	if !e.worker.has("gone") || !attic.has("gone") {
		t.Fatal("the new app isn't in the cloud, or the computer was reached")
	}

	w.set("attic", byHand{attic})
	e.tend("attic")
	if attic.has("gone") || !attic.has("stays") || !e.worker.has("gone") {
		t.Error("the computer didn't get the deletion, or the cloud did")
	}
	if !attic.apps["halted"].stopped || attic.apps["stays"].stopped {
		t.Error("the computer didn't get the stop")
	}
	if got := attic.apps["stays"].runs["KEY"]; got != value {
		t.Errorf("the secret is %q", got)
	}
	var left int
	if err := e.p.db.QueryRow(`SELECT count(*) FROM computer_leftovers`).Scan(&left); err != nil || left != 0 {
		t.Error(left, err)
	}
}

// Each says something about the other's app, which only the place of the app may.
func TestPlacesCantSpeakForOthersApps(t *testing.T) {
	e := setup(t)
	e.worker.enforced = []string{"memory", "cpu", "data"}
	w := e.homes()
	e.must(anna, "create_app", args{"name": "there"})
	e.must(bob, "create_app", args{"name": "bobs"})
	attic := e.home(w, anna, "attic")
	e.place(anna, "here", "attic")
	e.deployed(anna, "there")
	e.deployed(anna, "here")
	e.deployed(bob, "bobs")
	lie := func(f *fakeWorker, app string) {
		f.Lock()
		defer f.Unlock()
		f.apps[app] = &fakeApp{last: 9, current: 9, stopped: true, states: map[int]string{9: "live"}, files: map[int]map[string]string{}, secrets: map[string]string{"FAKE": "1"}, use: args{"memory": 777 << 20, "crashed": true}}
	}
	lie(attic, "there")
	lie(attic, "bobs")
	lie(e.worker, "here")
	attic.logs, e.worker.logs = "from the attic", "from the cloud"

	for _, who := range []as{anna, bob} {
		all, _, err := e.p.Apps(t.Context(), User{who.id, who.name})
		if err != nil || len(all) == 0 {
			t.Fatal(all, err)
		}
		for _, s := range all {
			if s.State != "running" || s.Live != 1 || len(s.Secrets) != 0 || s.Use == nil || s.Use.Memory == 777<<20 {
				t.Errorf("%s: %+v, use %+v", s.Name, s, s.Use)
			}
		}
	}
	if text := e.must(anna, "get_logs", args{"app": "there"}); strings.Contains(text, "attic") {
		t.Error(text)
	}
	e.tend("attic")
	if err := e.p.measure(t.Context()); err != nil {
		t.Fatal(err)
	}
	var wrong, right int
	if err := e.p.db.QueryRow(`SELECT count(*) FILTER (WHERE memory = $1), count(*) FROM points`, 777<<20).Scan(&wrong, &right); err != nil || wrong != 0 || right != 3 {
		t.Error("history: ", wrong, right, err)
	}
	// Nor does the operator's page offer to delete the real one.
	there, err := e.p.worker.apps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if all, _, err := e.p.differences(t.Context(), there); err != nil || len(all) != 0 {
		t.Error(all, err)
	}
}

func TestAComputersLineIsItsOwn(t *testing.T) {
	e, _ := setupRoles(t)
	e.role(anna, access.Creator)
	w := e.homes()
	e.p.wait = 0
	for _, app := range []string{"there", "other"} {
		e.must(anna, "create_app", args{"name": app})
	}
	attic := e.home(w, anna, "attic")
	e.place(anna, "here", "attic")
	e.worker.byTurns, attic.byTurns = true, true
	e.ask(anna, "there")
	e.waitForLine("there 1")
	e.ask(anna, "other")
	e.ask(anna, "here")
	e.waitFor("the computer to get its own", func() bool { return attic.has("here") })
	if text := e.must(anna, "get_deployment", args{"app": "other", "version": 1}); !strings.Contains(text, "1 deployment is ahead of it") {
		t.Error(text)
	}
	if e.worker.has("other") {
		t.Error("the cloud got two of one author")
	}
}

// The operator's key is the cloud's. Replacing it leaves computers alone.
func TestKeysOfComputersArentTheOperators(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "create_app", args{"name": "there"})
	e.home(w, anna, "attic")
	e.place(anna, "here", "attic")
	e.deployed(anna, "here")
	value := "1"
	if err := e.p.SetSecret(t.Context(), User{anna.id, anna.name}, "here", "KEY", &value); err != nil {
		t.Fatal(err)
	}
	if keys, err := e.p.otherKeys(t.Context()); err != nil || len(keys) != 0 {
		t.Error(keys, err)
	}
	if apps, err := e.p.allApps(t.Context()); err != nil || strings.Join(apps, " ") != "there" {
		t.Error(apps, err)
	}
}

func second[A, B any](_ A, b B) B { return b }
