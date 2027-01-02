package publisher

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// tools are what someone's agent gets to read: the instructions, and all tools.
func (e *env) offered(who as) (instructions, all string) {
	e.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(e.t.Context(), &mcp.StreamableClientTransport{Endpoint: e.url + "/mcp", HTTPClient: &http.Client{Transport: who}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	defer s.Close()
	list, err := s.ListTools(e.t.Context(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	var b strings.Builder
	for _, t := range list.Tools {
		one, err := json.Marshal(t)
		if err != nil {
			e.t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s\n", one)
	}
	return s.InitializeResult().Instructions, b.String()
}

func (e *env) defaults(who as, id string) {
	e.t.Helper()
	if status, to, text := e.send(who, computersPage+"/default", url.Values{"run": {id}}, nil); status != 303 || to != computersPage {
		e.t.Fatal(status, to, text)
	}
}

func (e *env) placed(app string) (id string) {
	e.t.Helper()
	if err := e.p.db.QueryRow(`SELECT coalesce(computer, '') FROM apps WHERE name = $1 AND deleted IS NULL`, app).Scan(&id); err != nil {
		e.t.Fatal(app, err)
	}
	return id
}

func TestAgentsOfWhoHasNoComputerSeeNothingNew(t *testing.T) {
	r := withRelay(setup(t))
	r.allow(anna, "1")
	r.allow(bob, "1") // who connects none
	before, without := r.offered(anna)
	attic := r.connects(anna, "attic")
	for _, who := range []as{anna, bob} {
		told, all := r.offered(who)
		has := who == anna
		if strings.Contains(all, "run_on") != has || strings.Contains(told, "where the app runs") != has || strings.Contains(told, "{{") {
			t.Error(who.name, told, all)
		}
		if !has && (told != before || all != without) {
			t.Error("bob's agent reads something else than anna's did")
		}
		// Claude Code cuts off what is longer.
		if len(told) > 4096 {
			t.Error(who.name, "has instructions of ", len(told))
		}
		// An agent can't change the default.
		if n := strings.Count(all, "\n"); n != strings.Count(without, "\n") || strings.Contains(all, "set_default") {
			t.Error(n, "tools")
		}
	}
	text := r.must(bob, "create_app", args{"name": "bobs"}) + r.must(bob, "list_apps", nil)
	if strings.Contains(text, "cloud") || strings.Contains(text, "computer") {
		t.Error(text)
	}
	if text, ok := r.call(bob, "create_app", args{"name": "other", "run_on": "attic"}); ok {
		t.Error(text)
	}
	// It is cut off, and the app on it stays in the list.
	r.place(anna, "recipes", attic.ID)
	if err := r.p.cutOff(t.Context(), User{anna.id, anna.name}, anna.id, attic.ID); err != nil {
		t.Fatal(err)
	}
	if told, all := r.offered(anna); told != before || all != without {
		t.Error("anna's agent still hears of a computer")
	}
	wantText(t, r.must(anna, "list_apps", nil), "runs on the person's computer attic, which was cut off")
	r.must(anna, "delete_app", args{"app": "recipes"})
}

func TestWhereNewAppsRun(t *testing.T) {
	r := withRelay(setup(t))
	r.allow(anna, "2")
	r.allow(bob, "1")
	attic, other := r.connects(anna, "attic"), r.connects(bob, "cellar")

	// The cloud, until she changes it.
	wantText(t, r.must(anna, "create_app", args{"name": "first"}), "Created first. It will run in the cloud, the default. Its address")
	wantText(t, r.visitConsole(anna), `value="cloud" required checked`)
	r.defaults(anna, attic.ID)
	wantText(t, r.visitConsole(anna), `value="`+attic.ID+`" required checked`)
	wantText(t, r.must(anna, "create_app", args{"name": "recipes"}), "Created recipes. It will run on the person's computer attic, the default. Its address")
	wantText(t, r.must(anna, "create_app", args{"name": "todo", "run_on": "cloud"}), "It will run in the cloud. Its")
	if r.placed("recipes") != attic.ID || r.placed("todo") != "" || r.placed("first") != "" {
		t.Fatal("an app is in the wrong place")
	}
	r.deployed(anna, "recipes")
	r.deployed(anna, "todo")
	if !attic.has("recipes") || r.worker.has("recipes") || attic.has("todo") || !r.worker.has("todo") {
		t.Fatal("a version is in the wrong place")
	}
	if status, text := r.open("recipes"); status != 200 || !strings.Contains(text, "attic has") { // at once
		t.Error(status, text)
	}
	wantText(t, r.must(anna, "list_apps", nil), "recipes: running", "runs on the person's computer attic\n", "runs in the cloud\n")
	r.defaults(anna, "cloud")
	wantText(t, r.must(anna, "create_app", args{"name": "poll", "run_on": "attic"}), "It will run on the person's computer attic. Its")

	// Bob's is as good as none.
	for _, name := range []string{"nothere", "cellar"} {
		if text, ok := r.call(anna, "create_app", args{"name": "sneaky", "run_on": name}); ok || text != "there is no computer with that name. run_on can be: cloud, attic." {
			t.Error(name, text)
		}
	}
	for who, id := range map[as]string{anna: other.ID, bob: attic.ID} {
		if status, _, _ := r.send(who, computersPage+"/default", url.Values{"run": {id}}, nil); status != 404 {
			t.Error(who.name, "chose somebody else's: ", status)
		}
	}
	for _, form := range []url.Values{nil, {"run": {""}}} {
		r.defaults(anna, attic.ID)
		if status, _, _ := r.send(anna, computersPage+"/default", form, nil); status != 400 {
			t.Error(form, status)
		}
		wantText(t, r.visitConsole(anna), `value="`+attic.ID+`" required checked`)
	}

	// Cut off, the cloud is the default again, also if a name comes back.
	wantText(t, r.asks(anna, computersPage+"/"+attic.ID+"/cut-off"), "New apps run on it now.")
	if status, _, text := r.send(anna, computersPage+"/"+attic.ID+"/cut-off", nil, nil); status != 303 {
		t.Fatal(status, text)
	}
	wantText(t, r.asks(anna, computersPage), "New apps ran on attic, which was cut off. So they run in the cloud again.")
	r.must(anna, "create_app", args{"name": "after"})
	if r.placed("after") != "" {
		t.Error("the app isn't in the cloud")
	}
	again := r.connects(anna, "attic")
	wantText(t, r.must(anna, "create_app", args{"name": "after2"}), "in the cloud, the default")
	r.defaults(anna, "cloud")
	if text := r.asks(anna, computersPage); strings.Contains(text, "was cut off") {
		t.Error("she chose since: ", text)
	}

	// While connecting one it is asked.
	cellar := newMachine(t, "cellar")
	if err := r.join(cellar, r.code(anna)); err != nil {
		t.Fatal(err)
	}
	if text := r.visitConsole(anna); !strings.Contains(text, `value="cloud" required checked`) || again.ID == "" {
		t.Error(text)
	}
	_, text := r.browse(anna, "GET", computersPage+"/"+cellar.ID+"/confirm", nil, nil)
	wantText(t, text, `type="checkbox" name="default" value="yes"><`)
	if status, _, text := r.send(anna, computersPage+"/"+cellar.ID+"/confirm", url.Values{"default": {"yes"}}, nil); status != 303 {
		t.Fatal(status, text)
	}
	wantText(t, r.visitConsole(anna), `value="`+cellar.ID+`" required checked`)
}

func TestNoAppIsMadeOnAComputerThatIsAway(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "list_apps", nil)
	attic := e.home(w, anna, "attic")
	e.exec(`UPDATE users SET default_computer = 'attic' WHERE id = 'id-anna'`)
	e.place(anna, "old", "attic")
	e.deployed(anna, "old")
	e.tend("attic")
	// What she has already is there, and not strange or away.
	e.refused(anna, "create_app", args{"name": "old"}, "you already have old")
	w.set("attic", nil)
	e.refused(anna, "create_app", args{"name": "old"}, "you already have old")
	e.refused(anna, "create_app", args{"name": "recipes"}, "the computer attic, where new apps run by default, doesn't answer, so nothing was created. It last answered at 20")
	e.refused(anna, "create_app", args{"name": "recipes", "run_on": "attic"}, "the computer attic doesn't answer, so nothing was created")
	if n := e.count(`SELECT count(*) FROM apps WHERE name = 'recipes'`); n != 0 {
		t.Error("it was created")
	}
	e.must(anna, "create_app", args{"name": "recipes", "run_on": "cloud"})

	// A name that the computer still has, because it was away when the app was
	// deleted: the new app gets nothing of the old one.
	e.must(anna, "delete_app", args{"app": "old"})
	w.set("attic", byHand{attic})
	if !attic.has("old") {
		t.Fatal("it is gone already")
	}
	e.must(anna, "create_app", args{"name": "old"})
	if attic.has("old") || e.placed("old") != "attic" || e.count(`SELECT count(*) FROM computer_leftovers`) != 0 {
		t.Error("the old app is still there")
	}
	// One that nobody here knows isn't taken over, and not deleted.
	attic.Lock()
	attic.apps["strange"] = &fakeApp{states: map[int]string{}}
	attic.Unlock()
	e.refused(anna, "create_app", args{"name": "strange"}, "that the platform doesn't know")
	if !attic.has("strange") {
		t.Error("it was deleted")
	}
	// The cloud's apps are somebody's too.
	e.must(bob, "create_app", args{"name": "bobs"})
	e.refused(anna, "create_app", args{"name": "bobs"}, "is taken")
}

func TestHowManyAppsAtHome(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "list_apps", nil)
	e.home(w, anna, "attic")
	e.home(w, anna, "cellar")
	fill := func(where string, n int) {
		t.Helper()
		for i := range n {
			e.exec(`UPDATE audit SET time = time - 90000 WHERE event = 'app.created'`) // ten a day
			e.must(anna, "create_app", args{"name": fmt.Sprintf("%s-%d", where, i), "run_on": where})
		}
	}
	fill("cloud", maxApps)
	e.refused(anna, "create_app", args{"name": "more"}, "you have 5 apps in the cloud, which is the most")
	if _, text := e.browse(anna, "GET", "/", nil, nil); !strings.Contains(text, "One more") {
		t.Error("there is room at home, and the page doesn't say so")
	}
	fill("attic", 6)
	fill("cellar", maxHomeApps-6)
	e.exec(`UPDATE audit SET time = time - 90000 WHERE event = 'app.created'`)
	for _, where := range []string{"attic", "cellar"} { // both together
		e.refused(anna, "create_app", args{"name": "more", "run_on": where}, "you have 10 apps on your own computers, which is the most")
	}
	if _, text := e.browse(anna, "GET", "/", nil, nil); strings.Contains(text, "One more") {
		t.Error("the page offers another")
	}
	e.must(anna, "delete_app", args{"app": "attic-0"})
	e.must(anna, "create_app", args{"name": "more", "run_on": "cellar"})
}

func TestWhatAComputerSaysOfItself(t *testing.T) {
	e := setup(t)
	w := e.homes()
	e.must(anna, "list_apps", nil)
	attic := e.home(w, anna, "attic")
	e.place(anna, "cam", "attic")
	e.place(anna, "todo", "attic")
	e.must(anna, "create_app", args{"name": "there"})
	for _, app := range []string{"cam", "todo", "there"} {
		e.deployed(anna, app)
	}
	page := func(path string) string {
		t.Helper()
		status, text := e.browse(anna, "GET", path, nil, nil)
		if status != 200 {
			t.Fatal(path, status, text)
		}
		return plainText(text)
	}
	computers := func() string { // without a relay there is no page
		t.Helper()
		all, err := e.p.homes(t.Context(), []string{"attic"})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%+v", all["attic"].shown([]string{"cam", "todo"}))
	}
	attic.Lock()
	attic.about = args{"version": "1.2.0\x1b[31m", "firewall": true, "limits": args{"memory_mb": 512, "milli_cpu": 1000, "data_mb": 1024}, "memory_mb": 4096}
	attic.opened = map[string]int{"cam": 2, "there": 7}
	attic.Unlock()
	e.worker.about = args{"firewall": false}
	e.tend("attic")
	wantText(t, computers(), "Here:true", "Version:1.2.0 ", "Open:false", "512 MB of memory, 1 core and 1024 MB of data for each app, and 4096 MB", "{Name:cam Opened:2} {Name:todo Opened:0}")

	const some, all = "can reach 2 addresses in the home network of the computer attic", "can reach everything in the home network"
	look := func(app, want string) {
		t.Helper()
		_, list, _ := strings.Cut(e.must(anna, "list_apps", nil), app+": ")
		list, _, _ = strings.Cut(list, "can open")
		for where, text := range map[string]string{"list_apps": list, "its page": page("/apps/" + app), "sharing": page("/apps/" + app + "/sharing"), "sharing on the list": page("/?share=" + app)} {
			if want == "" && (strings.Contains(text, some) || strings.Contains(text, all)) || !strings.Contains(text, want) {
				t.Error(app, "in", where, ":", text)
			}
		}
	}
	look("cam", some)
	look("todo", "")
	look("there", "")
	attic.Lock()
	attic.about["firewall"] = false
	attic.about["update"] = args{"waiting": "1.3.0\n" + strings.Repeat("x", 100), "problem": "1.2.9 was taken back: it can't build\x1b[31m"}
	attic.Unlock()
	e.tend("attic")
	look("cam", all)
	look("todo", all)
	look("there", "")
	wantText(t, computers(), "Open:true", "Waiting:1.3.0 xx", "Text:1.2.9 was taken back: it can't build")
	if text := computers(); strings.Contains(text, strings.Repeat("x", 50)) || strings.Contains(text, "\x1b") {
		t.Errorf("as it came: %q", text)
	}

	// Away, it stands as it was, and since when.
	e.exec(`UPDATE computers SET seen = seen - 7200`)
	w.set("attic", nil)
	look("todo", all)
	wantText(t, computers(), "Here:false", "Open:true", "Version:1.2.0 ")
	text := page("/")
	wantText(t, text, "The computer attic doesn’t answer. It was last here 2 hours ago. Its apps are back when it is on and connected.")
	if strings.Contains(text, "app server") {
		t.Error(text)
	}
	text = page("/apps/todo")
	wantText(t, text, "On your computer attic", "The computer attic doesn’t answer. It was last here 2 hours ago.")
	if strings.Contains(text, "app server") {
		t.Error(text)
	}
	if text := page("/apps/there"); strings.Contains(text, "attic") {
		t.Error(text)
	}
	wantText(t, e.must(anna, "list_apps", nil), "todo: unknown: the computer attic doesn't answer")
	e.exec(`UPDATE computers SET cut_off = 1`)
	wantText(t, page("/"), "The computer attic was cut off, so nobody can open the apps there.")
	wantText(t, page("/apps/todo"), "The computer attic was cut off.", "Delete the app here")
}

// What is used at home is no part of the cloud's limits.
func TestAppsAtHomeArentInTheSharedBars(t *testing.T) {
	apps := []Status{{App: App{Name: "there"}, Use: &AppUse{Memory: 100 << 20}}, {App: App{Name: "here"}, Computer: "attic", Use: &AppUse{Memory: 300 << 20}}}
	b := newSharedBar("Memory", 150<<20, 1024, apps, func(a *AppUse) int64 { return a.Memory })
	if len(b.Shares) != 2 || b.Shares[0].Name != "there" || b.Shares[1].Name != "" || b.Shares[1].Text != "50 MB" {
		t.Errorf("%+v", b.Shares)
	}
}

func TestOperatorsSayHowManyComputers(t *testing.T) {
	e, _ := enforced(t)
	r := withRelay(e)
	r.visit(olga)
	r.admin("POST", "/operator/id-olga/on")
	r.visitConsole(anna)
	const path = "/operator/people/id-anna"
	r.see(path, "Their own computers May connect None", "Let them connect one")
	r.see(path+"/computers", "How many computers may", "Computers, 0 to 10", "Now 0")
	_, text := r.browse(olga, "GET", path+"/computers", nil, nil)
	wantText(t, text, `value="1"`)
	for _, n := range []string{"", "-1", "11", "x"} {
		if status, _, text := r.send(olga, path+"/computers", url.Values{"computers": {n}}, nil); status != 400 || !strings.Contains(text, "from 0 to 10") {
			t.Error(n, status, text)
		}
	}
	if status, to, text := r.send(olga, path+"/computers", url.Values{"computers": {" 1 "}}, nil); status != 303 || to != path {
		t.Fatal(status, to, text)
	}
	r.connects(anna, "attic")
	r.see(path, "May connect attic is connected 1")
	if status, _ := r.browse(anna, "POST", computersPage+"/code", nil, nil); status != 400 {
		t.Error("anna can connect one more than she may: ", status)
	}
	// Only operators, and only for creators.
	if status, _, _ := r.send(anna, path+"/computers", url.Values{"computers": {"9"}}, nil); status == 303 {
		t.Error("anna allowed herself more")
	}
	if status, _, _ := r.send(olga, "/operator/people/id-bob/computers", url.Values{"computers": {"1"}}, nil); status == 303 {
		t.Error("a viewer may connect one")
	}
	r.role(anna, access.Viewer)
	r.see(path, "attic is connected")
}
