package publisher

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// enables sets whether someone is enabled in the login.
func (f *fakeLogin) enables(who as, on bool) {
	f.Lock()
	defer f.Unlock()
	p := f.people[who.id]
	p.Enabled = on
	f.people[who.id] = p
}

// hears has the publisher ask the login, and do what it says.
func (e *env) hears() {
	e.t.Helper()
	e.asks()
	if err := e.p.keepPauses(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) pausedIDs() []string {
	e.t.Helper()
	all, err := pauses(e.t.Context(), e.p.db)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []string
	for id := range all {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (e *env) wantPaused(who ...as) {
	e.t.Helper()
	var want []string
	for _, u := range who {
		want = append(want, u.id)
	}
	slices.Sort(want)
	if got := e.pausedIDs(); !slices.Equal(got, want) {
		e.t.Fatal(got, want)
	}
}

func (e *env) runs(app string, want bool) {
	e.t.Helper()
	e.worker.Lock()
	defer e.worker.Unlock()
	if a := e.worker.apps[app]; a == nil || a.stopped == want {
		e.t.Fatalf("%s: %+v", app, a)
	}
}

func TestWhoeverIsDisabledIsPausedAndComesBack(t *testing.T) {
	e, _, f := knowing(t)
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	e.publish(anna, "halted")
	e.admin("POST", "/stop/halted")
	e.publish(erin, "poll")
	for _, app := range []string{"todo", "poll"} {
		e.admin("POST", "/access/"+app+"/add/"+bob.id)
	}
	e.admin("POST", "/access/poll/add/"+anna.id)
	link := e.link("todo")
	e.give(anna, "3")
	creators := e.invites(anna)
	e.worker.enforced = append(today, "owner_memory", "disk")
	e.limits("", "anna", "memory=3000")
	e.worker.apps["todo"].data = []byte("kept")
	e.hears()
	e.wantPaused()
	before := e.roles()
	guests := e.count(`SELECT count(*) FROM guests`)

	f.enables(anna, false)
	e.hears()
	e.wantPaused(anna)
	e.wantIn("todo", bob)
	e.wantIn("poll", bob, erin)
	e.runs("todo", false)
	e.runs("halted", false)
	e.runs("poll", true)
	if _, code, message := e.raw(anna, "tools/list", nil); code == 0 || !strings.Contains(message, "given access") {
		t.Error("/mcp:", code, message)
	}
	e.must(erin, "list_apps", nil)
	for path, form := range map[string]url.Values{"/": nil, "/apps/todo": nil} {
		if status, text := e.browse(anna, "GET", path, form, nil); status != http.StatusForbidden {
			t.Error(path, status, text)
		}
	}
	if status, _ := e.browse(as{}, "GET", link, nil, nil); status != http.StatusNotFound {
		t.Error("her link:", status)
	}
	if status, _ := e.browse(as{}, "GET", creators, nil, nil); status != http.StatusNotFound {
		t.Error("her link for a friend:", status)
	}
	e.staysOut(anna, e.linkOf(erin, "poll"), errAccount)
	e.refused(erin, "share_app", args{"app": "poll", "person": "nobody"}, "obody with this name can be added")
	// What others see of it, and what the operator does.
	if _, page := e.others(bob); !strings.Contains(page, "todo") {
		t.Error(page)
	}
	e.see("/operator/people", "Paused.")
	e.see("/operator/people/"+anna.id, "Paused since", "May still invite", "Creator")
	e.see("/operator/apps/todo", "Stopped while its author is paused")
	wantText(t, e.admin("GET", "/users"), "creator (paused, disabled)")
	wantText(t, e.admin("GET", "/list"), "(its author is paused)")
	wantText(t, e.admin("GET", "/access/todo"), "paused, so they can't open it")
	if found := e.compare(); found.count() != 0 {
		t.Errorf("%+v", found)
	}
	if all := e.news(); !slices.ContainsFunc(all, func(s string) bool {
		return strings.Contains(s, "anna (id-anna) is disabled in the login, so they can use nothing here, and their two apps are shut down. Nothing is deleted")
	}) {
		t.Error(all)
	}
	// Again changes nothing.
	e.hears()
	e.hears()
	if got := e.audited(personPaused); !slices.Equal(got, []string{"login: id-anna disabled"}) {
		t.Error(got)
	}

	f.enables(anna, true)
	e.hears()
	e.wantPaused()
	if got := e.roles(); !reflect.DeepEqual(got, before) {
		t.Error(got, before)
	}
	e.wantIn("todo", anna, bob)
	e.wantIn("poll", anna, bob, erin)
	e.runs("todo", true)
	e.runs("halted", false)
	if got := string(e.worker.apps["todo"].data); got != "kept" {
		t.Error(got)
	}
	if e.link("todo", "make") != link || e.count(`SELECT count(*) FROM guests`) != guests {
		t.Error("the link or the guests aren't the same")
	}
	if status, _ := e.browse(as{}, "GET", creators, nil, nil); status != http.StatusOK {
		t.Error("her link for a friend:", status)
	}
	e.left(anna, 3)
	if n := e.count(`SELECT memory_mb FROM users WHERE id = 'id-anna'`); n != 3000 {
		t.Error(n)
	}
	if found := e.compare(); found.count() != 0 {
		t.Errorf("%+v", found)
	}
	// The operator's stop is still theirs.
	e.admin("POST", "/release/halted")
	e.runs("halted", true)
}

// linkOf makes a link as someone else than anna.
func (e *env) linkOf(who as, app string) string {
	e.t.Helper()
	text := e.must(who, "invite_link", args{"app": app})
	_, after, ok := strings.Cut(text, "https://console.example.com"+joinPath)
	if !ok {
		e.t.Fatal(text)
	}
	return joinPath + strings.Fields(after)[0]
}

func TestAnOperatorIsPausedToo(t *testing.T) {
	e, _, f := knowing(t)
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	f.has(olga, "", "", "")
	e.hears()
	e.see("/operator")
	f.enables(olga, false)
	e.hears()
	e.wantPaused(olga)
	if status, text := e.browse(olga, "GET", "/operator", nil, nil); status == http.StatusOK {
		t.Fatal(text)
	}
	if e.operates(olga) {
		t.Fatal("still one in OpenFGA")
	}
	f.enables(olga, true)
	e.hears()
	e.see("/operator")
}

func TestWhatIsChangedDuringAPauseCountsAfterIt(t *testing.T) {
	e, _, f := knowing(t)
	e.publish(anna, "poll")
	f.enables(anna, false)
	f.enables(bob, false)
	f.enables(erin, false)
	e.hears()
	e.wantPaused(anna, bob, erin)
	wantText(t, e.admin("POST", "/role/"+bob.id+"/creator"), "creator, was viewer")
	e.admin("POST", "/role/"+erin.id+"/none")
	e.admin("POST", "/operator/"+bob.id+"/on")
	e.admin("POST", "/stop/todo")
	e.admin("POST", "/stop/poll")
	e.admin("POST", "/release/poll")
	e.runs("poll", false)
	if now, err := e.p.access.Standing(t.Context()); err != nil || now.Knows(bob.id) || now.Knows(erin.id) || now.Knows(anna.id) {
		t.Fatal(now, err)
	}
	if found := e.compare(); found.count() != 0 {
		t.Fatalf("%+v", found)
	}
	for _, who := range []as{anna, bob, erin} {
		f.enables(who, true)
	}
	e.hears()
	if got := e.roles(); got[anna.id] != access.Creator || got[bob.id] != access.Creator || got[erin.id] != "" || !e.operates(bob) {
		t.Fatal(got)
	}
	e.runs("todo", false)
	e.runs("poll", true)
	e.admin("POST", "/release/todo")
	e.runs("todo", true)
	if found := e.compare(); found.count() != 0 {
		t.Fatalf("%+v", found)
	}
}

func TestThoseWithoutARoleButWithAppsArePausedToo(t *testing.T) {
	e, _, f := knowing(t)
	e.admin("POST", "/role/"+anna.id+"/none")
	e.runs("todo", true)
	f.enables(anna, false)
	e.hears()
	e.runs("todo", false)
	f.enables(anna, true)
	e.hears()
	e.runs("todo", true)
	if got := e.roles()[anna.id]; got != "" {
		t.Fatal(got)
	}
}

// The publisher may end after each step. The next leader goes on.
func TestAPauseGoesOnWhereItWasCutOff(t *testing.T) {
	e, s, f := knowing(t)
	tick := func() error { return e.p.keepPauses(t.Context()) }
	// It is recorded, and OpenFGA and the worker are away.
	f.enables(anna, false)
	e.asks()
	if _, err := e.p.db.Exec(`INSERT INTO pauses (user_id, since, role, operator) VALUES ('id-anna', 1, 'creator', false)`); err != nil {
		t.Fatal(err)
	}
	e.worker.down = true
	if err := tick(); err != nil { // nothing is new, so the worker isn't asked
		t.Fatal(err)
	}
	e.wantIn("todo")
	if err := e.p.check(t.Context()); err == nil {
		t.Fatal("no error")
	}
	e.worker.down = false
	e.runs("todo", true)
	if err := e.p.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.runs("todo", false)

	// OpenFGA has the role again, and the pause isn't over yet.
	if err := e.p.access.SetStanding(t.Context(), anna.id, access.Creator, false); err != nil {
		t.Fatal(err)
	}
	if err := tick(); err != nil {
		t.Fatal(err)
	}
	e.wantIn("todo")

	// Without OpenFGA neither begins nor ends.
	f.enables(anna, true)
	e.asks()
	f.enables(bob, false)
	s.Fail("error")
	if err := tick(); err == nil {
		t.Fatal("no error")
	}
	e.wantPaused(anna)
	s.Fail("")

	// The worker is away when the pause ends.
	e.worker.down = true
	if err := tick(); err == nil {
		t.Fatal("no error")
	}
	e.wantPaused()
	e.wantIn("todo", anna)
	e.worker.down = false
	e.runs("todo", false)
	if err := e.p.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.runs("todo", true)
	if n := e.count(`SELECT count(*) FROM apps WHERE paused_ran`); n != 0 {
		t.Fatal(n)
	}
}

func TestOnlyAFreshWholeAnswerPauses(t *testing.T) {
	e, _, f := knowing(t)
	e.hears()
	f.enables(bob, false)
	f.Lock()
	f.fails = true
	f.Unlock()
	if err := e.p.askLogin(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if err := e.p.keepPauses(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.wantPaused()
	// As after a restore of the database.
	f.Lock()
	f.fails = false
	f.Unlock()
	e.asks()
	if _, err := e.p.db.Exec(`UPDATE login_state SET answered = answered - 3600`); err != nil {
		t.Fatal(err)
	}
	if err := e.p.keepPauses(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.wantPaused()
	e.hears()
	e.wantPaused(bob)
}

func TestTheLeaderPauses(t *testing.T) {
	e, _, f := knowing(t)
	e.p.askLoginEvery = 20 * time.Millisecond
	defer e.watch(e.p.FollowLogin)()
	f.enables(anna, false)
	e.waitFor("the pause", func() bool { return e.roles()[anna.id] == "" && len(e.pausedIDs()) == 1 })
	f.enables(anna, true)
	e.waitFor("its end", func() bool { return e.roles()[anna.id] == access.Creator && len(e.pausedIDs()) == 0 })
}

func TestAVersionThatWaitsIsntDeployedDuringAPause(t *testing.T) {
	e, _, f := knowing(t)
	f.enables(anna, false)
	e.hears()
	if _, err := e.p.turn(t.Context(), "todo", 1); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	// One that was being built goes live, and is stopped then, and runs afterwards.
	e.worker.Lock()
	e.worker.apps["todo"].stopped = false
	e.worker.Unlock()
	e.exec(`UPDATE apps SET paused_ran = false`)
	if err := e.p.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.runs("todo", false)
	f.enables(anna, true)
	e.hears()
	e.runs("todo", true)
}

// dave joined just before he was disabled.
func TestSomeoneWhoJoinedIsPaused(t *testing.T) {
	e, _, f := knowing(t)
	e.exec(`INSERT INTO joins (app, number, key, name, taken, state, user_id, role_set) SELECT 'todo', 1, $1, 'dave', 1, 'recorded', 'id-dave', max(id) FROM audit`, e.keyID())
	e.exec(`INSERT INTO pauses (user_id, since, role, operator) VALUES ('id-dave', 1, 'none', false)`)
	e.exec(`UPDATE joins SET role_set = 0`)
	e.keep()
	e.wantStates("dave done")
	if got := e.roles()[dave.id]; got != "" {
		t.Fatal(got)
	}
	f.has(dave, "", "", "")
	e.hears()
	if got := e.roles()[dave.id]; got != access.Viewer {
		t.Fatal(got)
	}
}

func (e *env) keyID() string {
	e.t.Helper()
	k, err := e.p.inviteKey()
	if err != nil {
		e.t.Fatal(err)
	}
	return k.id()
}

func TestAPauseCanBeEndedWithoutTheLogin(t *testing.T) {
	e, _, f := knowing(t)
	f.enables(anna, false)
	e.hears()
	wantText(t, e.admin("POST", "/resume/anna"), "Enable them there")
	e.wantPaused(anna)
	e.cfg.PeopleFromLogin = false
	e.start()
	wantText(t, e.admin("POST", "/resume/bob"), "isn't paused")
	wantText(t, e.admin("POST", "/resume/anna"), "anna (id-anna) isn't paused any more")
	e.wantPaused()
	e.wantIn("todo", anna)
	if err := e.p.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.runs("todo", true)
}

func TestAPauseStopsAppsOnAComputer(t *testing.T) {
	e, _, f := knowing(t)
	w := e.homes()
	attic := e.home(w, anna, "attic")
	e.place(anna, "here", "attic")
	e.deployed(anna, "here")
	w.set("attic", nil)
	f.enables(anna, false)
	e.hears()
	w.set("attic", byHand{attic})
	e.tend("attic")
	if !attic.apps["here"].stopped {
		t.Fatal("it runs")
	}
	f.enables(anna, true)
	e.hears()
	e.tend("attic")
	if attic.apps["here"].stopped {
		t.Fatal("it doesn't run")
	}
}
