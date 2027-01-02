package publisher

import (
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/home"
	"github.com/Tuhis/apps-platform/publisher/internal/relay"
)

// relayed lets creators connect computers, through a real relay.
type relayed struct {
	*env
	now               atomic.Pointer[relay.Relay]
	visits, computers *httptest.Server
	restart           func()
}

func withRelay(e *env) *relayed {
	e.t.Helper()
	r := &relayed{env: e}
	dir := e.cfg.DataDir
	for _, f := range []string{"/relay", "/orders"} {
		if err := os.WriteFile(dir+f, []byte(strings.Repeat(f, 10)), 0o600); err != nil {
			e.t.Fatal(err)
		}
	}
	r.restart = func() {
		if before := r.now.Swap(relay.New(relay.Config{Domain: e.cfg.AppsDomain, Address: r.computers.URL, KeyFile: dir + "/relay"}, slog.New(slog.DiscardHandler))); before != nil {
			before.Close()
		}
	}
	serve := func(which func(*relay.Relay) http.Handler) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) { which(r.now.Load()).ServeHTTP(rw, q) }))
		e.t.Cleanup(s.Close)
		return s
	}
	r.computers, r.visits = serve((*relay.Relay).Computers), serve((*relay.Relay).Visits)
	r.restart()
	e.cfg.RelayURL, e.cfg.RelayKeyFile, e.cfg.OrdersKeyFile = serve((*relay.Relay).Publisher).URL, dir+"/relay", dir+"/orders"
	e.cfg.RelayAddress = r.computers.URL
	e.start()
	e.t.Cleanup(func() { r.now.Load().Close() })
	return r
}

// machine is a computer at home.
type machine struct {
	*fakeWorker
	about home.About
	key   ed25519.PrivateKey
	home.Joined
}

func newMachine(t *testing.T, name string) *machine {
	t.Helper()
	public, key, _ := ed25519.GenerateKey(nil)
	secrets, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed := base64.StdEncoding.EncodeToString(secrets.PublicKey().Bytes())
	s, err := newSealer(sealed)
	if err != nil {
		t.Fatal(err)
	}
	return &machine{key: key, about: home.About{Name: name, Identity: public, Key: sealed, System: "Debian 13,\x1b[31m arm64"},
		fakeWorker: &fakeWorker{apps: map[string]*fakeApp{}, owners: map[int64]OwnerLimits{}, queries: map[string]string{}, keys: map[string]hpke.PrivateKey{s.id: secrets}}}
}

func (r *relayed) join(m *machine, code string) error {
	j, err := home.Join(r.t.Context(), r.url, code, m.about)
	if err == nil {
		m.Joined = *j
	}
	return err
}

func (r *relayed) run(m *machine) {
	ctx, stop := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	l := &home.Link{Joined: m.Joined, Identity: m.key, Orders: m.fakeWorker, Log: slog.New(slog.DiscardHandler),
		Visits: http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) { io.WriteString(rw, m.about.Name+" has "+q.Host) })}
	go func() { defer close(done); l.Run(ctx) }()
	r.t.Cleanup(func() { stop(); <-done })
}

func (r *relayed) allow(who as, n string) {
	r.t.Helper()
	r.visitConsole(who)
	wantText(r.t, r.admin("POST", "/computers/"+who.name+"/"+n), "may connect "+n)
}

func (r *relayed) visitConsole(who as) string {
	r.t.Helper()
	status, text := r.browse(who, "GET", computersPage, nil, nil)
	if status != 200 {
		r.t.Fatal(status, text)
	}
	return text
}

func (r *relayed) code(who as) string {
	r.t.Helper()
	status, text := r.browse(who, "POST", computersPage+"/code", nil, nil)
	if status != 200 {
		r.t.Fatal(status, text)
	}
	return find(r.t, `apps-home connect https://console.example.com ([A-Z2-7]{26})<`, text)
}

// connects takes a computer all the way.
func (r *relayed) connects(who as, name string) *machine {
	r.t.Helper()
	m := newMachine(r.t, name)
	if err := r.join(m, r.code(who)); err != nil {
		r.t.Fatal(err)
	}
	if status, to, text := r.send(who, computersPage+"/"+m.ID+"/confirm", nil, nil); status != 303 || to != computersPage {
		r.t.Fatal(status, to, text)
	}
	r.run(m)
	r.waitFor("the computer to answer", func() bool { return r.answers(m) })
	return m
}

func (r *relayed) answers(m *machine) bool {
	all, err := r.p.homes(r.t.Context(), []string{m.ID})
	return err == nil && all[m.ID] != nil && all[m.ID].err == nil
}

func (r *relayed) open(app string) (int, string) {
	r.t.Helper()
	q, _ := http.NewRequestWithContext(r.t.Context(), "GET", r.visits.URL, nil)
	q.Host = app + "." + r.cfg.AppsDomain
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestConnectingAComputer(t *testing.T) {
	r := withRelay(setup(t))
	// Nobody, unless an operator allowed it.
	if text := r.visitConsole(anna); !strings.Contains(text, "You have none connected.") || strings.Contains(text, "<form") {
		t.Error(text)
	}
	if status, text := r.browse(anna, "POST", computersPage+"/code", nil, nil); status != 400 || !strings.Contains(text, "An operator decides") {
		t.Error(status, text)
	}
	if _, text := r.browse(anna, "GET", "/connect", nil, nil); strings.Contains(text, computersPage) {
		t.Error("the page shows a way to it")
	}
	r.allow(anna, "1")
	if _, text := r.browse(anna, "GET", "/connect", nil, nil); !strings.Contains(text, `href="/computers"`) {
		t.Error("no way to the page")
	}

	attic := newMachine(t, "attic")
	code := r.code(anna)
	if n := r.count(`SELECT count(*) FROM computer_codes WHERE code = '` + code + `'`); n != 0 {
		t.Error("the code itself is kept")
	}
	for what, try := range map[string]func() error{
		"a wrong code": func() error { return r.join(newMachine(t, "attic"), "WRONG") },
		"no code":      func() error { return r.join(newMachine(t, "attic"), "") },
	} {
		if err := try(); err == nil || !strings.Contains(err.Error(), "wrong, used or too old") {
			t.Error(what, ": ", err)
		}
	}
	// What makes no sense doesn't use the code up.
	for _, name := range []string{"cloud", "", "Attic", "a b", "../x", strings.Repeat("a", 31)} {
		if err := r.join(newMachine(t, name), code); err == nil {
			t.Error("the name was taken: ", name)
		}
	}
	if err := r.join(attic, code); err != nil {
		t.Fatal(err)
	}
	if err := r.join(newMachine(t, "second"), code); err == nil || !strings.Contains(err.Error(), "wrong, used or too old") {
		t.Error("a used code: ", err)
	}
	old := r.code(anna)
	r.exec(`UPDATE computer_codes SET until = until - 601 WHERE name IS NULL`)
	if err := r.join(newMachine(t, "second"), old); err == nil {
		t.Error("an old code works")
	}
	old = r.code(anna)
	r.code(anna)
	if err := r.join(newMachine(t, "second"), old); err == nil {
		t.Error("a code works although there is a newer one")
	}

	// It can't do anything until anna has confirmed it, and nobody else can.
	r.run(attic)
	if n := r.count(`SELECT count(*) FROM computers`); n != 0 {
		t.Error("a computer that isn't confirmed is there")
	}
	path := computersPage + "/" + attic.ID
	for _, what := range []string{"/confirm", "/decline"} {
		if status, _ := r.browse(bob, "POST", path+what, nil, nil); status == 200 {
			t.Error("bob did ", what)
		}
	}
	r.allow(bob, "1")
	if status, _ := r.browse(bob, "POST", path+"/confirm", nil, nil); status != 404 {
		t.Error("bob confirmed it: ", status)
	}
	wantText(t, r.visitConsole(anna), "wants to connect", path+"/confirm")
	status, text := r.browse(anna, "GET", path+"/confirm", nil, nil)
	if status != 200 || !strings.Contains(text, home.Number(attic.about.Identity)) || !strings.Contains(text, "Debian 13, arm64") || !strings.Contains(text, "A flaw in its Linux could let an app out") || !strings.Contains(text, "GitHub signs them") {
		t.Error(status, text)
	}
	if status, to, text := r.send(anna, path+"/confirm", nil, nil); status != 303 || to != computersPage {
		t.Fatal(status, to, text)
	}
	r.waitFor("the computer to answer", func() bool { return r.answers(attic) })
	r.tend(attic.ID)
	wantText(t, r.visitConsole(anna), "attic", "Connected", "No apps")
	if n := r.count(`SELECT count(*) FROM outbox WHERE message = 'anna (id-anna) connected a computer, attic'`); n != 1 {
		t.Error("the operator wasn't told")
	}
	wantText(t, r.admin("GET", "/computers"), "anna", "id-anna", attic.ID, "attic")
	wantText(t, r.admin("POST", "/computers/anna/2"), "may connect 2, was 1.")
	wantText(t, r.admin("POST", "/computers/anna/1"), "may connect 1, was 2.")

	// One, and not two.
	if status, text := r.browse(anna, "POST", computersPage+"/code", nil, nil); status != 400 || !strings.Contains(text, "An operator decides") {
		t.Error(status, text)
	}
	r.allow(anna, "2")
	code = r.code(anna)
	if err := r.join(newMachine(t, "attic"), code); err == nil || !strings.Contains(err.Error(), "already have a computer called attic") {
		t.Error(err)
	}
	again := *attic
	again.about.Name = "again"
	if err := r.join(&again, code); err == nil || !strings.Contains(err.Error(), "used before") {
		t.Error(err)
	}
	second := newMachine(t, "second")
	if err := r.join(second, code); err != nil {
		t.Fatal(err)
	}
	r.allow(anna, "1")
	if status, _ := r.browse(anna, "POST", computersPage+"/"+second.ID+"/confirm", nil, nil); status != 400 {
		t.Error("one more than an operator allows: ", status)
	}
	if status, _, _ := r.send(anna, computersPage+"/"+second.ID+"/decline", nil, nil); status != 303 || strings.Contains(r.visitConsole(anna), "second") {
		t.Error("it is still there")
	}
}

func TestAppsOnAConnectedComputer(t *testing.T) {
	r := withRelay(setup(t))
	r.allow(anna, "2")
	r.allow(bob, "1")
	attic, cellar, other := r.connects(anna, "attic"), r.connects(anna, "cellar"), r.connects(bob, "attic")
	r.place(anna, "recipes", attic.ID)
	r.place(anna, "todo", cellar.ID)
	r.must(anna, "create_app", args{"name": "there"})
	for _, app := range []string{"recipes", "todo", "there"} {
		r.deployed(anna, app)
	}
	if !attic.has("recipes") || attic.has("todo") || !cellar.has("todo") || cellar.has("recipes") || other.has("recipes") || !r.worker.has("there") {
		t.Fatal("an app is in the wrong place")
	}
	if err := r.p.tellRelay(t.Context()); err != nil {
		t.Fatal(err)
	}
	for app, want := range map[string]string{"recipes": "attic has recipes.apps.example.com", "todo": "cellar has todo.apps.example.com"} {
		if status, text := r.open(app); status != 200 || text != want {
			t.Error(status, text)
		}
	}
	if status, _ := r.open("there"); status != 404 {
		t.Error("the relay has an app of the cloud: ", status)
	}

	// Stopping holds at once.
	if err := r.p.AdminStop(t.Context(), operator, "recipes"); err != nil {
		t.Fatal(err)
	}
	if status, text := r.open("recipes"); status != 503 || !strings.Contains(text, "has to start it again") {
		t.Error(status, text)
	}
	if err := r.p.AdminRelease(t.Context(), operator, "recipes"); err != nil {
		t.Fatal(err)
	}
	if status, _ := r.open("recipes"); status != 200 {
		t.Error(status)
	}

	// So does a pause of its author (docs/21).
	r.exec(`INSERT INTO pauses VALUES ('id-anna', 1, 'creator', false)`)
	if err := r.p.tellRelay(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status, _ := r.open("recipes"); status != 503 {
		t.Error("a paused person's app gets visits: ", status)
	}
	r.exec(`DELETE FROM pauses`)
	if err := r.p.tellRelay(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The database knows first, and the relay may not have heard of it.
	r.exec(`UPDATE computers SET cut_off = 1 WHERE id = '` + attic.ID + `'`)
	if !r.now.Load().Connected(attic.ID) {
		t.Fatal("the relay knows already")
	}
	if _, err := r.p.at(t.Context(), "recipes").apps(t.Context()); err == nil {
		t.Error("an order went to a computer that is cut off")
	}
	r.exec(`UPDATE computers SET cut_off = NULL`)

	// Nobody else cuts it off.
	path := computersPage + "/" + attic.ID + "/cut-off"
	if status, _ := r.browse(bob, "POST", path, nil, nil); status != 404 || !r.answers(attic) {
		t.Error("bob cut off anna's computer: ", status)
	}
	wantText(t, r.asks(anna, path), "Nobody can visit the app on it any more")
	if status, to, text := r.send(anna, path, nil, nil); status != 303 || to != computersPage {
		t.Fatal(status, to, text)
	}
	out := func() {
		t.Helper()
		if r.answers(attic) {
			t.Error("it still takes orders")
		}
		if status, _ := r.open("recipes"); status != 404 {
			t.Error("it still gets visits: ", status)
		}
	}
	out()
	r.restart()
	if err := r.p.tellRelay(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.waitFor("the others", func() bool { return r.answers(cellar) && r.answers(other) })
	out()
	r.refused(anna, "deploy", args{"app": "recipes", "upload_id": r.upload(anna, "recipes", "Dockerfile", "FROM scratch")}, "the computer attic, where this app runs, was cut off. The app can only be deleted")
	if text := r.visitConsole(anna); strings.Contains(text, "attic") || !strings.Contains(text, "cellar") {
		t.Error(text)
	}
	// An operator does it to anybody's.
	if text := r.admin("POST", "/computer-cut-off/"+other.ID); !strings.Contains(text, "done") || r.answers(other) || !r.answers(cellar) {
		t.Error(text)
	}
	// Its name is free, and its key isn't.
	code := r.code(anna)
	if err := r.join(&machine{about: attic.about}, code); err == nil || !strings.Contains(err.Error(), "used before") {
		t.Error(err)
	}
	if err := r.join(newMachine(t, "attic"), code); err != nil {
		t.Error(err)
	}
}

func (r *relayed) asks(who as, path string) string {
	r.t.Helper()
	status, text := r.browse(who, "GET", path, nil, nil)
	if status != 200 {
		r.t.Fatal(status, text)
	}
	return plainText(text)
}

func TestTheRelayIsTold(t *testing.T) {
	r := withRelay(setup(t))
	r.allow(anna, "1")
	attic := r.connects(anna, "attic")
	r.p.relayEvery = 20 * time.Millisecond
	stop := r.watch(r.p.KeepRelay)
	defer stop()
	r.restart()
	r.waitFor("the computer to be back", func() bool { return r.answers(attic) })
}

func TestComputersByRole(t *testing.T) {
	e, _ := enforced(t)
	r := withRelay(e)
	r.allow(anna, "1")
	attic := r.connects(anna, "attic")
	wantText(t, r.admin("POST", "/computers/bob/1"), "only a creator")
	for who := range map[as]bool{bob: true, dave: true} {
		for _, path := range []string{"", "/" + attic.ID + "/confirm", "/" + attic.ID + "/cut-off"} {
			if status, _ := r.browse(who, "GET", computersPage+path, nil, nil); status != 403 {
				t.Error(who.name, path, status)
			}
		}
		for _, path := range []string{"/code", "/" + attic.ID + "/confirm", "/" + attic.ID + "/decline", "/" + attic.ID + "/cut-off"} {
			if status, _ := r.browse(who, "POST", computersPage+path, url.Values{}, nil); status != 403 {
				t.Error(who.name, path, status)
			}
		}
	}
	if !r.answers(attic) {
		t.Error("it was cut off")
	}
	// With the role goes the leave to connect more, and a code that is open.
	r.allow(anna, "2")
	code := r.code(anna)
	r.role(anna, access.Viewer)
	if err := r.join(newMachine(t, "second"), code); err == nil {
		t.Error("the code still works")
	}
	r.role(anna, access.Creator)
	if n := r.count(`SELECT max_computers FROM users WHERE id = 'id-anna'`); n != 0 || !r.answers(attic) {
		t.Error(n, "or the computer is gone")
	}
}

func TestTwoNewComputersOfOneName(t *testing.T) {
	r := withRelay(setup(t))
	r.allow(anna, "2")
	r.allow(bob, "1")
	first, second := newMachine(t, "attic"), newMachine(t, "attic")
	if err := r.join(first, r.code(anna)); err != nil {
		t.Fatal(err)
	}
	code := r.code(anna)
	if err := r.join(second, code); err == nil || !strings.Contains(err.Error(), "called attic") {
		t.Error("the second could never be confirmed: ", err)
	}
	// Somebody else's may have the name, and the code still works.
	if err := r.join(newMachine(t, "attic"), r.code(bob)); err != nil {
		t.Error(err)
	}
	second.about.Name = "cellar"
	if err := r.join(second, code); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*machine{first, second} {
		if status, _, text := r.send(anna, computersPage+"/"+m.ID+"/confirm", nil, nil); status != 303 {
			t.Error(status, text)
		}
	}
}

// Gone from the login, see gone.go.
func TestADeletedPersonsComputerIsCutOff(t *testing.T) {
	e, _ := enforced(t) // with a store of its own, as anna's role goes too
	r := withRelay(e)
	r.role(bob, access.Creator)
	r.allow(anna, "1")
	r.allow(bob, "1")
	attic, cellar := r.connects(anna, "attic"), r.connects(bob, "cellar")
	r.place(anna, "recipes", attic.ID)
	r.deployed(anna, "recipes")
	r.exec(`INSERT INTO pauses (user_id, since, role, operator, why, gone, at_once) VALUES ('id-anna', 1, 'creator', false, 'gone', 1, true)`)
	r.exec(`INSERT INTO login_people (user_id, name, full_name, email, checked, enabled, missing) VALUES ('id-anna', 'anna', '', '', false, true, 3)`)
	if err := r.p.deletePerson(t.Context(), anna.id); err != nil {
		t.Fatal(err)
	}
	if n := r.count(`SELECT count(*) FROM computers WHERE cut_off IS NULL`); n != 1 {
		t.Error("there are ", n)
	}
	if got := r.now.Load().Connected(attic.ID); got {
		t.Error("the relay still has it")
	}
	if !r.now.Load().Connected(cellar.ID) || r.count(`SELECT max_computers FROM users WHERE id = 'id-anna'`) != 0 {
		t.Error("the other one is gone, or anna may still connect one")
	}
}
