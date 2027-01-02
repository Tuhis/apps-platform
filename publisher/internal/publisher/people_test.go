package publisher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

// juho has an account and never was here, unless a test says so.
var juho = as{"0b0b0b0b-0000-4000-8000-00000000000b", "juho.m"}

// fakeLogin is a registrar that tells about these people, and makes accounts as
// the other one does.
type fakeLogin struct {
	fakeRegistrar
	people map[string]registrar.Person
	asked  [][]string
	fails  bool
}

func (f *fakeLogin) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/people" {
		f.fakeRegistrar.ServeHTTP(rw, r)
		return
	}
	var o struct{ IDs []string }
	json.NewDecoder(r.Body).Decode(&o)
	f.Lock()
	defer f.Unlock()
	f.asked = append(f.asked, o.IDs)
	if f.fails {
		http.Error(rw, `{"result":"failed"}`, http.StatusBadGateway)
		return
	}
	all := []registrar.Person{}
	for _, id := range o.IDs {
		p := f.people[id]
		p.ID = id
		all = append(all, p)
	}
	json.NewEncoder(rw).Encode(map[string]any{"people": all})
}

// has sets what the login says about someone, who is enabled.
func (f *fakeLogin) has(who as, first, last, email string) {
	f.Lock()
	defer f.Unlock()
	f.people[who.id] = registrar.Person{There: true, Enabled: true, Username: who.name, First: first, Last: last, Email: email}
}

func (f *fakeLogin) times() int {
	f.Lock()
	defer f.Unlock()
	return len(f.asked)
}

// knowing is a publisher that the login tells about people. anna and erin are
// creators, bob is a viewer, and juho one who never was here. anna has the app
// todo. Nothing asks the login by itself.
func knowing(t *testing.T) (*env, *accesstest.Server, *fakeLogin) {
	t.Helper()
	e, s := setupRoles(t)
	f := &fakeLogin{fakeRegistrar: fakeRegistrar{made: map[string]string{}}, people: map[string]registrar.Person{}}
	rs := httptest.NewServer(f)
	t.Cleanup(rs.Close)
	e.cfg.InviteKeyFile, e.cfg.RegistrarURL, e.cfg.RegistrarKeyFile = filepath.Join(e.cfg.DataDir, "invite-key"), rs.URL, filepath.Join(e.cfg.DataDir, "registrar-key")
	e.cfg.PeopleFromLogin = true
	e.key(testInviteKey)
	if err := os.WriteFile(e.cfg.RegistrarKeyFile, []byte(strings.Repeat("r", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	e.start()
	for _, who := range []as{anna, bob, erin} {
		f.has(who, "", "", who.name+"@example.com")
	}
	f.has(juho, "Juho", "Mäkinen", "Juho@Example.com")
	e.role(anna, access.Creator)
	e.role(erin, access.Creator)
	e.role(bob, access.Viewer)
	e.admin("POST", "/role/"+juho.id+"/viewer")
	e.publish(anna, "todo")
	return e, s, f
}

// asks has the publisher ask the login now.
func (e *env) asks() {
	e.t.Helper()
	if err := e.p.askLogin(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

// aMinuteLater lets the next question through that somebody waits for.
func (e *env) aMinuteLater() {
	e.t.Helper()
	if _, err := e.p.db.Exec(`UPDATE login_state SET tried = tried - 60`); err != nil {
		e.t.Fatal(err)
	}
}

func TestSomeoneIsAddedBeforeTheirFirstVisit(t *testing.T) {
	e, _, f := knowing(t)
	share := func(who string) args { return args{"app": "todo", "person": who} }
	e.asks()
	for _, name := range []string{"juho.m", "Juho", "makinen juho", "juho@example.com", " JUHO@example.COM "} {
		text := e.must(anna, "share_app", share(name))
		wantText(t, text, "these guests: juho.m,")
		if strings.Contains(strings.ToLower(text), "example.com") && !strings.Contains(text, "console.example.com") {
			t.Fatal(text) // nobody is told an address
		}
		e.wantIn("todo", anna, juho)
		wantText(t, e.must(anna, "restrict_app", share(strings.TrimSpace(name))), "only the person themself")
		e.wantIn("todo", anna)
	}
	text := e.must(anna, "share_app", share("juho@example.com"))
	wantText(t, text, "has the username juho.m. Tell your person", "\nJuho Mäkinen (juho.m)\n")
	e.must(anna, "restrict_app", share("juho.m"))

	// In the console too, which says so if two have one username.
	page := e.page("/apps/todo/sharing")
	wantText(t, page, `value="`+juho.id+`"`, "Juho Mäkinen", "They need access here from the operator.")
	if strings.Contains(strings.ToLower(page), "juho@") || strings.Contains(page, "not here yet") {
		t.Fatal(page)
	}
	e.posted(anna, "todo", "change", "add", "who", juho.id)
	e.wantIn("todo", anna, juho)
	wantText(t, e.page("/apps/todo/sharing"), "juho.m")
	e.role(as{"id-juho2", "juho.m"}, access.Viewer)
	wantText(t, e.page("/apps/todo/sharing"), "juho.m, not here yet", "juho.m, here since 20")

	// Their first visit is one.
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, juho.id); n != 0 {
		t.Fatal(n)
	}
	e.visits(juho, "/", "Juho", "Mäkinen")
	if all := e.news(); !slices.ContainsFunc(all, func(s string) bool { return strings.Contains(s, "juho.m signed in for the first time, as a viewer") }) {
		t.Fatal(all)
	}

	// Someone without a role isn't kept, nor asked about.
	e.admin("POST", "/role/"+juho.id+"/none")
	e.asks()
	if n := e.count(`SELECT count(*) FROM login_people WHERE user_id = $1`, juho.id); n != 0 || slices.Contains(f.asked[len(f.asked)-1], juho.id) {
		t.Fatal(n, f.asked)
	}
	e.refused(erin, "share_app", share("juho@example.com"), "you have no app")
	e.must(anna, "restrict_app", args{"app": "todo", "invite_only": true})
	e.refused(anna, "share_app", share("juho@example.com"), "obody with this name can be added")
}

func TestAddressesFindOnlyWhoseTheyAre(t *testing.T) {
	e, _, f := knowing(t)
	share := func(who string) args { return args{"app": "todo", "person": who} }

	// Not in the names that people choose, and not in part.
	f.has(erin, "juho@example.com", "Juho@Example.com", "erin@example.com")
	f.has(juho, "Juho", "", "")
	e.asks()
	for _, name := range []string{"juho@example.com", "erin", "@", "example.com", "erin@example", "rin@example.com", "xerin@example.com"} {
		if name != "erin" {
			e.refused(anna, "share_app", share(name), "obody with this name can be added")
		}
	}

	// Of two with one, nobody is added. Nor is the other one if the author has it.
	f.has(juho, "Juho", "", "erin@example.com")
	e.asks()
	e.refused(anna, "share_app", share("erin@example.com"), "fits 2 people, so nobody was added")
	f.has(juho, "Juho", "", "anna@example.com")
	e.asks()
	e.refused(anna, "share_app", share("anna@example.com"), "fits 2 people, so nobody was added")
	e.wantIn("todo", anna)

	// Nor if it is another's username.
	f.has(juho, "Juho", "", "erin@example.com")
	squatter := as{"id-squatter", "erin@example.com"}
	f.has(squatter, "", "", "")
	e.role(squatter, access.Viewer)
	e.asks()
	e.refused(anna, "share_app", share("erin@example.com"), "fits 3 people")
	e.wantIn("todo", anna)

	// What can't be an address finds nobody, and doesn't spoil the answer.
	for _, bad := range []string{"a\x00b@example.com", "a b@example.com", strings.Repeat("x", 400) + "@example.com", "none", ""} {
		f.has(juho, "Ju\x00ho", "", bad)
		e.asks()
		if n := e.count(`SELECT count(*) FROM login_people WHERE user_id = $1 AND email = ''`, juho.id); n != 1 {
			t.Fatal(bad)
		}
	}
	e.must(anna, "share_app", share("juho"))
	e.wantIn("todo", anna, juho)
}

func TestOnlyCheckedAddressesCount(t *testing.T) {
	e, _, f := knowing(t)
	e.cfg.CheckedEmailsOnly = true
	e.start()
	e.asks()
	share := args{"app": "todo", "person": "juho@example.com"}
	e.refused(anna, "share_app", share, "obody with this name can be added")
	p := f.people[juho.id]
	p.Checked = true
	f.Lock()
	f.people[juho.id] = p
	f.Unlock()
	e.asks()
	e.must(anna, "share_app", share)
	e.wantIn("todo", anna, juho)
}

func TestANameThatFitsNobodyAsksOnceMore(t *testing.T) {
	e, _, f := knowing(t)
	share := args{"app": "todo", "person": "juho@example.com"}
	e.must(anna, "share_app", share) // nobody asked before
	if n := f.times(); n != 1 {
		t.Fatal(n)
	}
	e.wantIn("todo", anna, juho)

	// A new name counts after the next answer, also of someone who was here.
	f.has(bob, "Robert", "Example", "bob@example.com")
	for range 3 {
		e.refused(anna, "share_app", args{"app": "todo", "person": "Robert"}, "obody with this name can be added")
		e.refused(erin, "share_app", args{"app": "todo", "person": "Robert"}, "you have no app")
	}
	if n := f.times(); n != 1 {
		t.Fatal("asked more than once a minute:", n)
	}
	e.aMinuteLater()
	e.must(anna, "share_app", args{"app": "todo", "person": "Robert"})
	e.wantIn("todo", anna, bob, juho)
	if n := e.count(`SELECT count(*) FROM users WHERE full_name = 'Robert Example'`); n != 1 || f.times() != 2 {
		t.Fatal(n, f.times())
	}

	// To remove a guest as well.
	f.has(bob, "Bobby", "Example", "bob@example.com")
	e.aMinuteLater()
	e.must(anna, "restrict_app", args{"app": "todo", "person": "Bobby"})
	e.wantIn("todo", anna, juho)

	// By a username that the publisher hears of only now.
	e.must(anna, "share_app", args{"app": "todo", "person": "bob"})
	f.has(as{bob.id, "robert"}, "", "", "")
	e.aMinuteLater()
	e.must(anna, "restrict_app", args{"app": "todo", "person": "robert"})
	e.wantIn("todo", anna, juho)
}

func TestWithoutAnAnswerPeopleAreFoundAsBefore(t *testing.T) {
	e, _, f := knowing(t)
	e.asks()
	f.Lock()
	f.fails = true
	f.Unlock()
	if err := e.p.askLogin(t.Context()); err == nil {
		t.Fatal("no error")
	}
	e.aMinuteLater()
	e.refused(anna, "share_app", args{"app": "todo", "person": "nobody@example.com"}, "obody with this name can be added")
	e.must(anna, "share_app", args{"app": "todo", "person": "juho@example.com"})
	e.wantIn("todo", anna, juho)

	// Someone who isn't there keeps what was known.
	f.Lock()
	f.fails = false
	delete(f.people, juho.id)
	f.Unlock()
	e.asks()
	e.must(anna, "restrict_app", args{"app": "todo", "person": "juho@example.com"})
}

// loginAge is the metric, or -1 if there is none.
func (e *env) loginAge() int {
	rw := httptest.NewRecorder()
	e.p.MetricsHandler().ServeHTTP(rw, httptest.NewRequest("GET", "/metrics", nil))
	m := regexp.MustCompile(`(?m)^apps_publisher_login_answer_age_seconds (\d+)$`).FindStringSubmatch(rw.Body.String())
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func TestTheLeaderAsksTheLogin(t *testing.T) {
	e, _, f := knowing(t)
	e.p.askLoginEvery = 20 * time.Millisecond
	stop := e.watch(e.p.FollowLogin)
	e.waitFor("an answer", func() bool {
		return e.count(`SELECT count(*) FROM login_people WHERE email = 'juho@example.com'`) == 1
	})
	e.waitFor("the next", func() bool { return f.times() > 2 })
	stop()
	if _, err := e.p.db.Exec(`UPDATE login_state SET answered = answered - 1000, since = since - 5000`); err != nil {
		t.Fatal(err)
	}
	if n := e.loginAge(); n < 1000 || n > 1100 {
		t.Fatal(n)
	}
	e.asks()
	if n := e.loginAge(); n > 60 {
		t.Fatal(n)
	}
}

func TestWithoutTheSettingNothingIsAsked(t *testing.T) {
	e, _, f := knowing(t)
	e.cfg.PeopleFromLogin = false
	e.start()
	e.p.askLoginEvery = time.Millisecond
	e.watch(e.p.FollowLogin)()
	e.refused(anna, "share_app", args{"app": "todo", "person": "juho@example.com"}, "obody with this name can be added")
	e.refused(anna, "share_app", args{"app": "todo", "person": "Juho"}, "obody with this name can be added")
	wantText(t, e.page("/apps/todo/sharing"), "They have to open this console once")
	if n := f.times(); n != 0 || e.loginAge() != -1 {
		t.Fatal(n, e.loginAge())
	}
	e.cfg.RegistrarURL, e.cfg.PeopleFromLogin = "", true
	if p, err := New(e.cfg, e.p.log); err == nil {
		p.Close()
		t.Fatal("no error without the registrar")
	}
}

func TestTheOperatorSeesWhomTheLoginKnows(t *testing.T) {
	e, _, _ := knowing(t)
	e.asks()
	wantText(t, e.admin("GET", "/users"), "juho.m")
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	if text := e.see("/operator/people", "juho.m", "Never been here"); strings.Contains(text, "juho@") {
		t.Fatal(text)
	}
	e.see("/operator/people/"+juho.id, "juho.m hasn’t been here yet")
	wantText(t, e.admin("POST", "/role/juho.m/creator"), "juho.m ("+juho.id+"): creator, was viewer")
	wantText(t, e.admin("POST", "/access/todo/add/juho.m"), "guest: juho.m ("+juho.id+")")
}
