package publisher

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

// olga is an operator without a role.
var olga = as{"id-olga", "olga"}

func (a as) user() User { return User{ID: a.id, Name: a.name} }

func operated(t *testing.T) (*env, *accesstest.Server) {
	t.Helper()
	e, s := enforced(t)
	e.worker.enforced = append(today, "owner_memory", "disk")
	for _, who := range []as{olga, dave} {
		e.visit(who)
	}
	e.admin("POST", "/operator/id-olga/on")
	return e, s
}

// send submits a form, and returns where that leads.
func (e *env) send(who as, path string, form url.Values, h map[string]string) (status int, to, text string) {
	e.t.Helper()
	r, _ := http.NewRequest("POST", e.url+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range h {
		r.Header.Set(k, v)
	}
	resp, text := e.answer(who, r)
	return resp.StatusCode, resp.Header.Get("Location"), text
}

func (e *env) answer(who http.RoundTripper, r *http.Request) (*http.Response, string) {
	e.t.Helper()
	resp, err := (&http.Client{Transport: who, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, string(b)
}

// see opens a page as olga.
func (e *env) see(path string, want ...string) string {
	e.t.Helper()
	status, text := e.browse(olga, "GET", path, nil, nil)
	if status != 200 {
		e.t.Fatalf("%s: %d %s", path, status, text)
	}
	text = plainText(text)
	for _, w := range want {
		if !strings.Contains(text, w) {
			e.t.Fatalf("%s has no %q: %s", path, w, text)
		}
	}
	return text
}

var tagRE = regexp.MustCompile(`<[^>]*>`)

// plainText is what one reads on a page.
func plainText(s string) string {
	_, s, _ = strings.Cut(s, "<main")
	return strings.Join(strings.Fields(strings.NewReplacer("&#39;", "'", "&#34;", `"`, "&amp;", "&", " ,", ",", " .", ".").Replace(tagRE.ReplaceAllString(s, " "))), " ")
}

func (e *env) news() []string {
	if all := e.events(""); all != "" {
		return strings.Split(all, "; ")
	}
	return nil
}

func operatorPatterns(e *env) (all []string) {
	_, patterns := e.p.consoleRoutes()
	for _, pattern := range patterns {
		if strings.Contains(pattern, " /operator") {
			all = append(all, fillIn.Replace(pattern))
		}
	}
	return all
}

func TestOperatorsPagesAnswerAnOperator(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	e.must(anna, "send_feedback", note("It failed."))
	e.leftOut("todo", bob)
	e.raise("killed")
	e.openLink("todo")
	e.openCreatorLink()
	patterns := operatorPatterns(e)
	if len(patterns) != 54 {
		t.Fatal(len(patterns), patterns)
	}
	for _, pattern := range patterns {
		method, path, _ := strings.Cut(pattern, " ")
		if method != "GET" {
			continue
		}
		resp, text := e.open(olga, "GET", path, nil)
		if resp.StatusCode != 200 || !strings.Contains(text, `aria-label="Operator"`) || strings.Count(text, "<script") != 1 || !strings.HasSuffix(resp.Header.Get("Content-Security-Policy"), "; script-src 'self'; connect-src 'self'") {
			t.Errorf("%s: %d %s", path, resp.StatusCode, text)
		}
	}
	// The third entry of the menu is for operators only.
	entry := `href="/operator"`
	e.admin("POST", "/operator/id-anna/on")
	if _, text := e.open(anna, "GET", "/apps/nope", nil); !strings.Contains(text, entry) {
		t.Fatal(text)
	}
	if _, text := e.open(bob, "GET", "/apps/nope", nil); strings.Contains(text, entry) {
		t.Fatal(text)
	}
}

// To everyone else, an address of the operator's pages is one that there isn't.
func TestOperatorsPagesDontExistForOthers(t *testing.T) {
	e, s := operated(t)
	e.publish(anna, "todo")
	type answer struct {
		status int
		header http.Header
		text   string
	}
	ask := func(who http.RoundTripper, method, path string, h map[string]string) answer {
		r, _ := http.NewRequest(method, e.url+path, nil)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		for k, v := range h {
			r.Header.Set(k, v)
		}
		resp, text := e.answer(who, r)
		resp.Header.Del("Date")
		return answer{resp.StatusCode, resp.Header, text}
	}
	var addresses [][2]string
	for _, pattern := range append(operatorPatterns(e), "GET /operator/", "GET /operator/nope", "GET /operator/apps/nope", "GET /operator/people/nope") {
		_, path, _ := strings.Cut(pattern, " ")
		for _, method := range []string{"GET", "HEAD", "POST", "PUT", "DELETE", "OPTIONS"} {
			if a := [2]string{method, path}; !slices.Contains(addresses, a) {
				addresses = append(addresses, a)
			}
		}
	}
	same := func(name string, who http.RoundTripper, status int, says string, h map[string]string, some int) {
		t.Helper()
		nope := map[string]answer{}
		for i, a := range addresses {
			if i%some != 0 {
				continue
			}
			want, ok := nope[a[0]]
			if !ok {
				want = ask(who, a[0], "/no/such/address", h)
				nope[a[0]] = want
			}
			got := ask(who, a[0], a[1], h)
			if got.status != status || !reflect.DeepEqual(got, want) || a[0] != "HEAD" && !strings.Contains(got.text, says) {
				t.Errorf("%s, %s %s: %+v, not %+v", name, a[0], a[1], got, want)
			}
		}
	}
	const nothing, noRole, later = "There is nothing at this address.", "you haven&#39;t been given access yet. Ask the person who invited you.", "Access can&#39;t be checked right now."
	same("no login", http.DefaultTransport, 401, "sign in first", nil, 1)
	same("a creator", anna, 404, nothing, nil, 1)
	same("a viewer", bob, 404, nothing, nil, 1)
	same("no role", dave, 403, noRole, nil, 1)
	elsewhere := map[string]string{"Sec-Fetch-Site": "same-site"}
	if got, want := ask(anna, "POST", "/operator/apps/todo/stop", elsewhere), ask(anna, "POST", "/no/such/address", elsewhere); got.status != 403 || !reflect.DeepEqual(got, want) {
		t.Errorf("a form from an app: %+v, not %+v", got, want)
	}

	s.Fail("error") // which is quick
	for _, who := range []as{anna, bob, dave, olga} {
		same("OpenFGA fails for "+who.name, who, 503, later, nil, 13)
	}
	s.Fail("")
	if status, _ := e.browse(olga, "GET", "/operator", nil, nil); status != 200 {
		t.Fatal("it stays away", status)
	}
	if len(e.audited("app.stopped")) != 0 || len(e.audited(roleChanged)) != 2 {
		t.Fatal("someone else changed something")
	}
}

func TestNoLongerAnOperatorAtOnce(t *testing.T) {
	e, _ := operated(t)
	is := func(who as, want int) {
		t.Helper()
		if status, _ := e.browse(who, "GET", "/operator", nil, nil); status != want {
			t.Fatalf("%s: %d", who.name, status)
		}
	}
	page := func(who as) string { return "/operator/people/" + who.id + "/operator" }
	is(anna, 404)
	if status, to, text := e.send(olga, page(anna), url.Values{"on": {"on"}, "typed": {"anna"}}, nil); status != 303 || to != "/operator/people/id-anna" {
		t.Fatal(status, to, text)
	}
	is(anna, 200)
	// A wrong name changes nothing.
	for _, typed := range []string{"", "Olga", "anna", "olg"} {
		if status, _, text := e.send(anna, page(olga), url.Values{"on": {"off"}, "typed": {typed}}, nil); status != 400 || !strings.Contains(text, "nothing is changed") || !strings.Contains(text, "<form method") {
			t.Fatal(typed, status, text)
		}
	}
	is(olga, 200)
	if status, _, _ := e.send(anna, page(olga), url.Values{"on": {"off"}, "typed": {"olga"}}, nil); status != 303 {
		t.Fatal(status)
	}
	is(olga, 403) // as she has no role either
	if status, _, _ := e.send(olga, page(anna), url.Values{"on": {"off"}, "typed": {"anna"}}, nil); status != 403 {
		t.Fatal("one who was removed still changes something", status)
	}
	is(anna, 200)
	// The last one, by command and then by themselves.
	e.admin("POST", "/operator/anna/off")
	is(anna, 404)
	e.admin("POST", "/operator/anna/on")
	if status, to, _ := e.send(anna, page(anna), url.Values{"on": {"off"}, "typed": {anna.id}}, nil); status != 303 || to != "/" {
		t.Fatal(status, to)
	}
	is(anna, 404)
	want := []string{"operator: id-olga on", "id-olga: id-anna on", "id-anna: id-olga off", "operator: id-anna off", "operator: id-anna on", "id-anna: id-anna off"}
	if got := e.audited(operatorChanged); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if got := e.news(); !slices.Contains(got, "olga (id-olga) made anna (id-anna) an operator") || !slices.Contains(got, "anna (id-anna) took the operator's rights from olga (id-olga)") {
		t.Fatalf("%q", got)
	}
}

func TestAnOperatorWhoNeverVisitedIsOnPeople(t *testing.T) {
	e, _ := operated(t)
	never := "0b0b0b0b-0000-4000-8000-00000000000b"
	e.admin("POST", "/operator/"+never+"/on")
	e.see("/operator/people", "dave is waiting for a role.", "Never been here "+never+" No role, and an operator.")
	if got := e.admin("GET", "/users"); !regexp.MustCompile(never + ` +none +never +0 +yes`).MatchString(got) {
		t.Fatal(got)
	}
	// Olga has no role and is an operator, so she waits for none.
	if e.role(dave, access.Viewer); !strings.Contains(e.see("/operator/people"), "Nobody is waiting for a role.") {
		t.Fatal("somebody waits")
	}
}

// Each change of the pages: what it does, whom the audit log names, and what
// arrives on the phone.
func TestEveryChangeIsRecordedAndTold(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	e.must(anna, "create_app", args{"name": "quiet"}) // nobody was told of it
	e.must(anna, "send_feedback", note("It failed."))
	e.worker.Lock()
	e.worker.apps["orphan"] = &fakeApp{}
	e.worker.Unlock()
	e.role(carl, access.Viewer)
	e.leftOut("todo", carl)
	e.share("poll/everyone")
	e.leftOut("poll", as{})
	e.asBefore("quiet")
	e.openLink("todo")
	e.openCreatorLink()
	e.raise("killed")
	stream := &alarmStream{drills: make(chan string, 10)}
	e.worker.Lock()
	e.worker.alarms = stream
	e.worker.Unlock()
	never := "0b0b0b0b-0000-4000-8000-00000000000b"
	memory := func(app string) (n int64) {
		o, err := e.p.orders(t.Context(), app)
		if err != nil {
			t.Fatal(err)
		}
		return o[app].Limits.MemoryMB
	}
	gone := func(app string) func() bool {
		return func() bool { _, there := e.worker.apps[app]; return !there }
	}
	none := func() bool { return true }
	for _, c := range []struct {
		path        string
		form        url.Values
		event, says string
		news        string
		done        func() bool
	}{
		{"/operator/apps/todo/limits", url.Values{"memory": {" 1024 "}, "cpu": {""}, "data": {"2048"}}, "limits.changed", "memory=1024 data=2048", "changed the limits of todo: memory=1024 data=2048", func() bool { return memory("todo") == 1024 }},
		{"/operator/apps/todo/limits", url.Values{"memory": {"700"}, "default": {"1"}}, "limits.changed", "default", "changed the limits of todo: default", func() bool { return memory("todo") == 0 }},
		{"/operator/people/id-anna/limits", url.Values{"memory": {"3000"}}, "limits.changed", "id-anna: memory=3000", "changed the limits of anna (id-anna): memory=3000", func() bool { return e.worker.owners[e.number(anna)].MemoryMB == 3000 }},
		{"/operator/people/id-anna/limits", url.Values{"default": {"1"}}, "limits.changed", "id-anna: default", "changed the limits of anna (id-anna): default", func() bool { return e.worker.owners[e.number(anna)].MemoryMB == 0 }},
		{"/operator/people/id-anna/invites", url.Values{"invites": {" 3 "}}, invitesSet, "id-anna 3", "let anna (id-anna) invite 3 more to be creators, was 0", func() bool { return e.count(`SELECT invites FROM users WHERE id = 'id-anna'`) == 3 }},
		{"/operator/apps/todo/stop", nil, "app.stopped", "", "stopped todo", func() bool { return e.worker.apps["todo"].stopped }},
		{"/operator/apps/todo/release", nil, "app.released", "", "released todo", func() bool { return !e.worker.apps["todo"].stopped }},
		{"/operator/people/id-dave/role", url.Values{"role": {"viewer"}}, "role.changed", "id-dave viewer", "made dave (id-dave) a viewer, was none", func() bool { return e.roles()["id-dave"] == access.Viewer }},
		{"/operator/people/id-dave/role", url.Values{"role": {"none"}}, "role.changed", "id-dave none", "took the role from dave (id-dave), was viewer", func() bool { return e.roles()["id-dave"] == "" }},
		{"/operator/people/" + never + "/role", url.Values{"role": {"creator"}}, "role.changed", never + " creator", "made " + never + " a creator, was none", func() bool { return e.roles()[never] == access.Creator }},
		{"/operator/people/id-anna/operator", url.Values{"on": {"on"}, "typed": {" anna"}}, "operator.changed", "id-anna on", "made anna (id-anna) an operator", func() bool { return e.operates(anna) }},
		{"/operator/people/id-anna/operator", url.Values{"on": {"off"}, "typed": {"id-anna"}}, "operator.changed", "id-anna off", "took the operator's rights from anna (id-anna)", func() bool { return !e.operates(anna) }},
		{"/operator/notes/1/close", nil, "feedback.deleted", "note 1", "closed note 1", func() bool { return e.notes() == 0 }},
		{"/operator/repairs/access/todo/give/id-carl", nil, accessChanged, "give guest id-carl", "let in again what the record of todo says: guest carl (id-carl)", func() bool { return e.getsIn(carl, "todo") }},
		{"/operator/repairs/access/poll/drop/everyone", nil, accessChanged, "drop everyone", "took out of the record of poll: everyone", func() bool { return !e.getsIn(carl, "poll") }},
		{"/operator/apps/poll/access/everyone", nil, accessChanged, "everyone", "opened poll to everyone here", func() bool { return e.getsIn(carl, "poll") }},
		{"/operator/apps/todo/link/end", nil, inviteEnded, "by the operator", "ended the invite link of todo", func() bool { return e.count(`SELECT count(*) FROM invites WHERE ended IS NULL`) == 0 }},
		{"/operator/creator-links/1/end", nil, creatorLinkEnded, "creator link 1", "ended creator link 1", func() bool { return e.count(`SELECT count(*) FROM creator_links WHERE ended IS NULL`) == 0 }},
		{"/operator/alarms/1/acknowledge", url.Values{"seen": {"0"}}, "alarm.acknowledged", "alarm 1", "acknowledged alarm 1", func() bool { return e.count(`SELECT count(*) FROM alarms WHERE acknowledged IS NULL`) == 0 }},
		{"/operator/alarms/test", nil, "alarm.tested", "", "is raising an alarm as a test", func() bool { return len(stream.drills) > 0 && strings.HasPrefix(<-stream.drills, "test") }},
		{"/operator/repairs/close", nil, closingAll, "", "is making every app invite-only that nobody has set", func() bool { return !e.getsIn(carl, "quiet") }},
		{"/operator/repairs/rebuild", nil, "rebuild.started", "run 1", "started a rebuild of all apps", none},
		{"/operator/apps/poll/delete", url.Values{"typed": {"poll "}}, "app.deleted", "", "deleted poll as an operator", gone("poll")},
		{"/operator/apps/quiet/delete", url.Values{"typed": {"quiet"}}, "app.deleted", "", "deleted quiet as an operator", gone("quiet")},
		{"/operator/apps/orphan/delete", url.Values{"typed": {"orphan"}}, "app.deleted", "", "deleted orphan as an operator", gone("orphan")},
	} {
		if strings.HasSuffix(c.path, "/delete") {
			e.waitFor("the rebuild", func() bool { s, err := e.p.lastRebuild(t.Context()); return err == nil && !s.ended.IsZero() })
		}
		log, news := e.audited(c.event), e.news()
		// Not from an app, nor from elsewhere.
		for _, h := range []map[string]string{{"Sec-Fetch-Site": "same-site"}, {"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "", "Origin": "https://todo.apps.example.com"}} {
			if status, _, _ := e.send(olga, c.path, c.form, h); status != 403 {
				t.Errorf("%s from elsewhere: %d", c.path, status)
			}
		}
		// Nor by looking.
		if status, text := e.browse(olga, "GET", c.path, nil, nil); status != 200 || !strings.Contains(text, "<form method=\"post\"") {
			t.Errorf("%s: %d", c.path, status)
		}
		if got := e.audited(c.event); !reflect.DeepEqual(got, log) || len(e.news()) != len(news) {
			t.Fatalf("%s changed something already: %q", c.path, got)
		}
		status, to, text := e.send(olga, c.path, c.form, nil)
		if status != 303 || !strings.HasPrefix(to, "/operator") {
			t.Errorf("%s: %d %s %s", c.path, status, to, plainText(text))
			continue
		}
		if status, text := e.browse(olga, "GET", to, nil, nil); status != 200 {
			t.Errorf("%s leads to %s: %d %s", c.path, to, status, text)
		}
		if got := e.audited(c.event); !reflect.DeepEqual(got, append(log, "id-olga: "+c.says)) {
			t.Errorf("%s: the audit log has %q", c.path, got)
		}
		if got := e.news(); !reflect.DeepEqual(got, append(news, "olga (id-olga) "+c.news)) {
			t.Errorf("%s: %q", c.path, got[len(news):])
		}
		if !c.done() {
			t.Errorf("%s did nothing", c.path)
		}
	}
}

func TestWhatThePagesRefuse(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	e.must(anna, "create_app", args{"name": "slow"})
	e.p.wait = 0
	e.must(anna, "deploy", args{"app": "slow", "upload_id": e.upload(anna, "slow", "Dockerfile", "slow")})
	e.worker.Lock()
	e.worker.apps["orphan"] = &fakeApp{current: 1}
	e.worker.Unlock()
	news := len(e.news())
	for _, c := range []struct {
		path string
		form url.Values
		says string
	}{
		{"/operator/apps/todo/limits", url.Values{"memory": {"9000"}}, "at most 4096 MB of memory"}, // the worker's own refusal
		{"/operator/apps/todo/limits", url.Values{"memory": {"a lot"}}, "Enter whole numbers"},
		{"/operator/apps/todo/limits", url.Values{"memory": {"0"}}, "Enter whole numbers"},
		{"/operator/apps/todo/limits", url.Values{}, "Nothing was entered"},
		{"/operator/people/id-anna/limits", url.Values{"memory": {"9000"}}, "nothing is changed, as the worker refused"},
		{"/operator/people/id-nobody/limits", url.Values{"memory": {"100"}}, "has signed in"},
		{"/operator/apps/todo/delete", url.Values{}, "nothing is deleted"},
		{"/operator/apps/todo/delete", url.Values{"typed": {"Todo"}}, "nothing is deleted"},
		{"/operator/apps/todo/delete", url.Values{"typed": {"slow"}}, "nothing is deleted"},
		{"/operator/apps/slow/delete", url.Values{"typed": {"slow"}}, "version 1 is still being deployed"},
		{"/operator/apps/nope/stop", nil, "there is no app called"},
		{"/operator/apps/orphan/stop", nil, "there is no app called"},
		{"/operator/apps/orphan/limits", url.Values{"memory": {"100"}}, "there is no app called"},
		{"/operator/people/id-anna/role", url.Values{"role": {"operator"}}, "the role must be"},
		{"/operator/people/id-anna/role", url.Values{}, "Choose one"},
		{"/operator/people/a:b/role", url.Values{"role": {"creator"}}, "isn't the ID of a login"},
		{"/operator/people/id-anna/operator", url.Values{"typed": {"anna"}}, "didn't arrive whole"},
		{"/operator/notes/7/close", nil, "there is no note 7"},
		{"/operator/notes/0/close", nil, "a note's number is needed"},
	} {
		status, _, text := e.send(olga, c.path, c.form, nil)
		if text = plainText(text); status != 400 || !strings.Contains(strings.ToLower(text), strings.ToLower(c.says)) {
			t.Errorf("%s %v: %d, no %q in %s", c.path, c.form, status, c.says, text)
		}
	}
	if e.worker.apps["todo"] == nil || len(e.news()) != news || len(e.audited("limits.changed")) != 0 {
		t.Fatal("a refused change did something")
	}
	// One that only the app server knows can only be deleted.
	if text := e.see("/operator/apps/orphan", "it can only be deleted", "Delete this app"); strings.Contains(text, "Stop orphan") || strings.Contains(text, "Limits") {
		t.Fatal(text)
	}
	for _, page := range []string{"stop", "limits", "release"} {
		if status, _ := e.browse(olga, "GET", "/operator/apps/orphan/"+page, nil, nil); status != 400 {
			t.Error(page, status)
		}
	}
	// The record holds it, even if the worker is away.
	e.worker.Lock()
	e.worker.down = true
	e.worker.Unlock()
	if status, _, text := e.send(olga, "/operator/apps/todo/stop", nil, nil); status != 400 || !strings.Contains(plainText(text), "but it may still run. This is tried again every half a minute") {
		t.Fatal(status, plainText(text))
	}
	if status, _, text := e.send(olga, "/operator/apps/todo/limits", url.Values{"memory": {"700"}}, nil); status != 400 || !strings.Contains(plainText(text), "Nothing is changed, as the worker doesn't answer.") {
		t.Fatal(status, plainText(text))
	}
	e.see("/operator", "The app server doesn’t answer.")
	e.see("/operator/repairs", "The app server doesn’t answer.")
	e.see("/operator/apps/todo", "Stopped by the operator", "Release it")
	if status, _, text := e.send(olga, "/operator/repairs/rebuild", nil, nil); status != 400 || !strings.Contains(plainText(text), "The app server doesn't answer") {
		t.Fatal(status, plainText(text))
	}
}

func TestARoleGoesToTheIDOnThePage(t *testing.T) {
	e, _ := operated(t)
	// Two with the same name, one whose name is another's ID, and one who was never here.
	never := "0b0b0b0b-0000-4000-8000-00000000000b"
	for _, who := range []as{{"id-1", "carl"}, {"id-2", "carl"}, {"id-3", never}, {"id-4", "id-1"}} {
		e.visit(who)
	}
	e.see("/operator/people/id-2/role", "carl id-2", "What may carl do?")
	before := e.roles()
	if status, _, text := e.send(olga, "/operator/people/id-2/role", url.Values{"role": {"creator"}}, nil); status != 303 {
		t.Fatal(text)
	}
	before["id-2"] = access.Creator
	if got := e.roles(); !reflect.DeepEqual(got, before) {
		t.Fatal(got)
	}
	// The field for an ID leads to a page that says that nobody was here.
	resp, _ := e.open(olga, "GET", "/operator/people?id=+"+never+"+", nil)
	if to := resp.Header.Get("Location"); resp.StatusCode != 303 || to != "/operator/people/"+never {
		t.Fatal(resp.StatusCode, to)
	}
	for _, path := range []string{"", "/role"} {
		e.see("/operator/people/"+never+path, never, "Nobody with this ID has been here yet")
	}
	if status, _, text := e.send(olga, "/operator/people/"+never+"/role", url.Values{"role": {"viewer"}}, nil); status != 303 {
		t.Fatal(text)
	}
	before[never] = access.Viewer
	if got := e.roles(); !reflect.DeepEqual(got, before) {
		t.Fatal(got)
	}
	for _, id := range []string{"", "*", "a b", "../x", "a%3Ab"} {
		if status, _ := e.browse(olga, "GET", "/operator/people?id="+url.QueryEscape(id), nil, nil); status != 400 {
			t.Errorf("%q: %d", id, status)
		}
	}
	e.see("/operator/people/id-1/role", "With nothing, they can’t download copies of their apps’ data and source either.")
}

func TestHostileNamesAndNotesOnTheOperatorsPages(t *testing.T) {
	e, _ := operated(t)
	eve := as{"id-eve", `<script>alert(1)</script>"'><img src=x>`}
	e.visit(eve)
	e.role(eve, access.Creator)
	e.publish(eve, "evil")
	e.must(eve, "send_feedback", args{"kind": "error", "app": "evil", "text": `</blockquote><script>alert(2)</script> {{.}} javascript:alert(3)`})
	e.worker.Lock()
	e.worker.apps[`<b>"x"`+strings.Repeat("W", 200)] = &fakeApp{}
	for i := range 60 {
		e.worker.apps[fmt.Sprintf("many-%d", i)] = &fakeApp{}
	}
	e.worker.Unlock()
	for path, want := range map[string]string{"/operator": "&lt;b&gt;", "/operator/apps/evil": "&lt;script&gt;", "/operator/apps/evil/stop": "&lt;script&gt;", "/operator/apps/evil/delete": "&lt;script&gt;",
		"/operator/people": "&lt;script&gt;", "/operator/people/id-eve": "&lt;script&gt;", "/operator/people/id-eve/role": "&lt;script&gt;", "/operator/people/id-eve/operator": "&lt;script&gt;",
		"/operator/notes": "&lt;/blockquote&gt;&lt;script&gt;", "/operator/notes/1/close": "&lt;/blockquote&gt;&lt;script&gt;", "/operator/repairs": "evil"} {
		status, text := e.browse(olga, "GET", path, nil, nil)
		if status != 200 || !strings.Contains(text, want) && path != "/operator/repairs" || strings.Count(text, "<script") != 1 || strings.Contains(text, "<script>") || strings.Contains(text, "<img") || strings.Contains(text, `<b>"x"`) {
			t.Errorf("%s: %d %s", path, status, text)
		}
	}
	if text := e.see("/operator"); strings.Count(text, "Manage") != 50 || !strings.Contains(text, "And 11 more.") { // evil, and 50 of 61 strangers, of which one has no link
		t.Errorf("%d %s", strings.Count(text, "Manage"), text)
	}
}

// No page of the operator's has what D20 keeps out.
func TestThePagesKeepOthersThings(t *testing.T) {
	e, _ := operated(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	value := "s3cret"
	if err := e.p.SetSecret(t.Context(), anna.user(), "todo", "SPECIAL_KEY", &value); err != nil {
		t.Fatal(err)
	}
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "bad")}) // whose log says "no such file"
	e.worker.logs = "a line of the log"
	e.must(anna, "send_feedback", note("It failed."))
	e.worker.Lock()
	clear(e.worker.apps)
	e.worker.Unlock()
	if status, _, text := e.send(olga, "/operator/repairs/rebuild", nil, nil); status != 303 {
		t.Fatal(text)
	}
	e.waitFor("the rebuild", func() bool { s, err := e.p.lastRebuild(t.Context()); return err == nil && !s.ended.IsZero() })
	e.see("/operator/repairs", "One secret is lost. Its author has to set it again.")
	for _, pattern := range operatorPatterns(e) {
		method, path, _ := strings.Cut(pattern, " ")
		if method != "GET" {
			continue
		}
		_, text := e.browse(olga, "GET", path, nil, nil)
		for _, never := range []string{"SPECIAL_KEY", "s3cret", "step 1", "no such file", "a line of the log", "/data\"", "/source", "/secrets", "/downloads"} {
			if strings.Contains(text, never) {
				t.Errorf("%s has %q", path, never)
			}
		}
	}
}

func TestAppsPageOfTheOperator(t *testing.T) {
	e, _ := operated(t)
	e.see("/operator", "No apps yet.")
	e.role(bob, access.Creator)
	e.publish(anna, "todo")
	e.publish(bob, "poll")
	e.publish(bob, "quiz")
	e.see("/operator", "Three apps from two people.", "poll Running, by bob Memory 31 of 512 MB")
	e.admin("POST", "/stop/poll")
	e.app("quiz", func(a *fakeApp) { a.use, a.stopped = args{"crashed": true}, true })
	e.see("/operator", "Three apps from two people. Two are stopped.", "Stopped by the operator, by bob", "Stopped after crashes, by bob")
	e.limits("todo", "", "data=5120")
	text := e.see("/operator/apps/todo", "Running, version 1, by anna", "Memory Everyone’s default Uses 31 MB, at most 88 MB in the last hour. 512 MB", "5120 MB")
	if want := "Data Set by an operator, " + time.Now().UTC().Format("2 Jan 2006"); !strings.Contains(text, want) {
		t.Fatal(text)
	}
	// What an earlier app of that name had doesn't count.
	e.admin("POST", "/delete/todo")
	e.publish(anna, "todo")
	if text := e.see("/operator/apps/todo"); strings.Contains(text, "Set by an operator") {
		t.Fatal(text)
	}
}

// Nothing but the audit log tells of an app that only the app server knew.
func TestDeletingAStrangerIsRecordedFirst(t *testing.T) {
	e, _ := operated(t)
	e.worker.Lock()
	e.worker.apps["orphan"] = &fakeApp{}
	e.worker.Unlock()
	there := func() bool { e.worker.Lock(); defer e.worker.Unlock(); return e.worker.apps["orphan"] != nil }
	const path = "/operator/apps/orphan/delete"
	form := url.Values{"typed": {"orphan"}}

	e.p.db.Exec(`ALTER TABLE audit RENAME TO gone`)
	if status, _, _ := e.send(olga, path, form, nil); status < 400 || !there() {
		t.Fatalf("%d, and it is there: %v", status, there())
	}
	e.p.db.Exec(`ALTER TABLE gone RENAME TO audit`)
	news := e.news()
	if status, _, text := e.send(olga, path, form, nil); status != 303 || there() {
		t.Fatal(status, text)
	}
	if got := e.news(); len(got) != len(news)+1 || !reflect.DeepEqual(e.audited("app.deleted"), []string{"id-olga: "}) {
		t.Fatal(got, e.audited("app.deleted"))
	}
	// One that nobody knows leaves no trace.
	if err := e.p.AdminDelete(t.Context(), olga.user(), "nope"); err == nil || len(e.audited("app.deleted")) != 1 {
		t.Fatal(err, e.audited("app.deleted"))
	}
}

func TestTwoChangesOfAPersonsLimits(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	for i := range 8 {
		memory, disk := int64(2100+i), int64(20000+i)
		var both sync.WaitGroup
		for _, set := range []string{fmt.Sprint("memory=", memory), fmt.Sprint("disk=", disk)} {
			both.Go(func() {
				for { // the other one is under way
					_, err := e.p.setUserLimits(t.Context(), olga.user(), anna.id, []string{set})
					if err == nil {
						return
					} else if !strings.Contains(err.Error(), "is under way") {
						t.Error(err)
						return
					}
					time.Sleep(time.Millisecond)
				}
			})
		}
		both.Wait()
		if _, _, l, err := e.p.limitsOf(t.Context(), anna.id); err != nil || l.MemoryMB != memory || l.DiskMB != disk {
			t.Fatalf("round %d: %+v %v", i, l, err)
		}
	}
}

func TestWhatNothingAndARebuildDont(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	e.role(bob, access.Viewer)
	e.admin("POST", "/access/todo/add/id-bob")
	e.see("/operator/people/id-bob/role", "still a guest of one app", "again with a role")
	if text := e.see("/operator/people/id-anna/role"); strings.Contains(text, "still a guest") {
		t.Error(text)
	}
	// Only what isn't stopped comes back.
	e.admin("POST", "/stop/todo")
	e.worker.Lock()
	delete(e.worker.apps, "todo")
	e.worker.Unlock()
	if text := e.see("/operator/repairs", "A rebuild skips it until it is released."); strings.Contains(text, "A rebuild brings back") {
		t.Error(text)
	}
	e.worker.Lock()
	delete(e.worker.apps, "poll")
	e.worker.Unlock()
	e.see("/operator/repairs", "A rebuild brings back")
}

// leftOut makes a guest, or everyone if they are nobody, one whom only the record
// lets in.
func (e *env) leftOut(app string, who as) {
	e.t.Helper()
	if who.id == "" { // the copy has the revision, but not the grant
		have := e.openfga(app)
		if err := e.p.access.ChangeApp(e.t.Context(), app, have, have.Revision+1, nil, []access.Grant{access.Everyone}); err != nil {
			e.t.Fatal(err)
		}
		e.exec(`UPDATE apps SET access_rev = $1 WHERE name = $2`, have.Revision+1, app)
		return
	}
	e.exec(`INSERT INTO guests (app, user_id, rev, added) VALUES ($1, $2, 1, 0)`, app, who.id)
}

// openLink is one that lets nobody in, as there is no key here.
func (e *env) openLink(app string) {
	e.exec(`INSERT INTO invites (app, number, key, made) VALUES ($1, 'N', 'K', 0)`, app)
}

// openCreatorLink is one like that.
func (e *env) openCreatorLink() {
	e.exec(`INSERT INTO creator_links (number, key, maker, places, made, until) VALUES ('N', 'K', 'id-olga', 1, 0, unixepoch() + 1000)`)
}

func (e *env) raise(kind string) {
	e.t.Helper()
	if err := e.p.alarm(e.t.Context(), alarmLine{Kind: kind, Program: "/bin/<b>evil</b>", Detail: "uid=1"}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) getsIn(who as, app string) bool {
	e.t.Helper()
	_, ok, err := e.p.access.MayOpen(e.t.Context(), who.id, app)
	if err != nil {
		e.t.Fatal(err)
	}
	return ok
}

func TestAnOperatorChangesWhoCanOpenAnApp(t *testing.T) {
	e, s := operated(t)
	e.role(carl, access.Viewer)
	e.publish(anna, "todo")
	const path = "/operator/apps/todo/access"
	e.see("/operator/apps/todo", "Who can open it Only its author.")
	if text := e.see(path, "anna made it and always gets in.", "None yet.", "carl id-carl Add"); strings.Contains(text, "dave") {
		t.Error("someone without a role can be added", text)
	}
	send := func(change string, who as) {
		t.Helper()
		if status, to, text := e.send(olga, path, url.Values{"change": {change}, "who": {who.id}}, nil); status != 303 || to != path {
			t.Fatal(change, status, to, plainText(text))
		}
	}
	news := len(e.news())
	send("add", carl)
	send("add", bob)
	e.wantIn("todo", anna, bob, carl)
	e.see("/operator/apps/todo", "Its author and two guests.")
	e.see(path, "bob id-bob", "carl id-carl")
	e.role(carl, access.None)
	e.see(path, "carl id-carl No role, so they can’t open it")
	e.role(carl, access.Viewer)
	send("remove", carl)
	if status, _, _ := e.send(olga, path+"/everyone", nil, nil); status != 303 {
		t.Fatal(status)
	}
	e.see(path, "Everyone who has access here")
	send("invited", as{})
	e.wantIn("todo", anna, bob)
	want := []string{"made carl (id-carl) a guest of todo", "made bob (id-bob) a guest of todo", "removed carl (id-carl) from the guests of todo", "opened todo to everyone here", "made todo invite-only"}
	got := e.news()[news:]
	got = slices.DeleteFunc(got, func(s string) bool { return !strings.HasPrefix(s, "olga") })
	for i := range want {
		want[i] = "olga (id-olga) " + want[i]
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	log := e.audited(accessChanged)
	if !reflect.DeepEqual(log, []string{"id-olga: add id-carl", "id-olga: add id-bob", "id-olga: remove id-carl", "id-olga: everyone", "id-olga: invited"}) {
		t.Fatalf("%q", log)
	}
	for _, form := range []url.Values{{}, {"change": {"everyone"}}, {"change": {"add"}, "who": {"id-dave"}}, {"change": {"add"}, "who": {"id-anna"}}, {"change": {"add"}, "who": {"*"}}, {"change": {"remove"}, "who": {"id-carl"}}} {
		if status, _, _ := e.send(olga, path, form, nil); status != 400 {
			t.Errorf("%v: %d", form, status)
		}
	}
	if status, _, _ := e.send(olga, path, url.Values{"change": {"invited"}}, map[string]string{"Sec-Fetch-Site": "same-site"}); status != 403 {
		t.Error("a form from an app", status)
	}
	if got := e.audited(accessChanged); len(got) != len(log) {
		t.Fatalf("%q", got)
	}
	// The author sees it like any other change.
	if text := e.page("/apps/todo"); !strings.Contains(text, `<bdi class="name">bob</bdi>`) {
		t.Error(text)
	}
	// One that isn't in force yet is saved, and said to be so.
	noWrites(s)
	send("remove", bob)
	e.see(path, "The last change is saved, but not in force yet.")
	e.see("/operator/apps/todo", "Only its author.", "not in force yet")
	if text := e.see("/operator/repairs", "Nothing to repair. The app server has what the record says.", "A change of who can open one app isn’t in force yet."); strings.Contains(text, "and OpenFGA have") {
		t.Error(text)
	}
	writes(s)
}

func TestRepairsShowsWhoIsLeftOut(t *testing.T) {
	e, _ := operated(t)
	e.role(carl, access.Viewer)
	e.publish(anna, "todo")
	e.see("/operator/repairs", "Nothing to repair.")
	e.leftOut("todo", carl)
	if e.getsIn(carl, "todo") {
		t.Fatal("the fixture lets them in")
	}
	const at = "/operator/repairs/access/todo/"
	e.see("/operator/repairs", "Who may do what differs from the record in one place.", "todo Guest carl id-carl", "Let in", "Take out")
	e.see("/operator/apps/todo/access", "Not let in until you decide on Repairs who is right: carl.")
	e.see(at+"give/id-carl", "Let carl in again?")
	e.see(at+"drop/id-carl", "Take carl out of the record?")
	if e.getsIn(carl, "todo") || len(e.audited(accessChanged)) != 0 {
		t.Fatal("looking changed something")
	}
	for _, path := range []string{"give/id-bob", "give/everyone", "drop/id-anna", "keep/id-carl", "give/a:b"} {
		if status, _ := e.browse(olga, "GET", at+path, nil, nil); status != 400 {
			t.Errorf("%s: %d", path, status)
		}
		if status, _, _ := e.send(olga, at+path, nil, nil); status != 400 {
			t.Errorf("a form to %s: %d", path, status)
		}
	}
	if status, _, _ := e.send(olga, at+"drop/id-carl", nil, nil); status != 303 || e.getsIn(carl, "todo") {
		t.Fatal(status)
	}
	e.see("/operator/repairs", "Nothing to repair.")
	e.see("/operator/apps/todo/access", "None yet.")

	// The author can only be let in.
	have := e.openfga("todo")
	if err := e.p.access.ChangeApp(t.Context(), "todo", have, have.Revision+1, nil, []access.Grant{access.Owner(anna.id)}); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE apps SET access_rev = $1`, have.Revision+1)
	if text := e.see("/operator/repairs", "todo Author anna id-anna"); strings.Contains(text, "Take out") {
		t.Error(text)
	}
	for _, method := range []string{"GET", "POST"} {
		if status, text := e.browse(olga, method, at+"drop/id-anna", nil, nil); status != 400 || !strings.Contains(plainText(text), "is its author's") {
			t.Error(method, status, plainText(text))
		}
	}
	if status, _, _ := e.send(olga, at+"give/id-anna", nil, nil); status != 303 || !e.getsIn(anna, "todo") {
		t.Fatal(status)
	}

	// Roles and operators that aren't as they were set last.
	e.exec(`UPDATE audit SET detail = 'id-carl creator' WHERE event = $1 AND detail LIKE 'id-carl %'`, roleChanged)
	e.exec(`UPDATE audit SET detail = 'id-olga off' WHERE event = $1`, operatorChanged)
	e.see("/operator/repairs", "in two places.", "carl id-carl Role in OpenFGA: viewer. Set last: creator.", "olga id-olga An operator in OpenFGA, but not as it was set last.")
}

func TestRepairsWithoutAComparison(t *testing.T) {
	e, _ := operated(t)
	e.publish(anna, "todo")
	e.between(func(path string) bool { return !strings.HasSuffix(path, "/read") })
	if text := e.see("/operator/repairs", "Who may do what couldn’t be compared."); strings.Contains(text, "Nothing to repair") {
		t.Error(text)
	}
}

func TestAskingWhoGetsIn(t *testing.T) {
	e, _ := operated(t)
	e.see("/operator/repairs/ask", "No apps yet.")
	e.role(carl, access.Viewer)
	e.publish(anna, "todo")
	e.share("todo/add/bob")
	e.publish(anna, "poll")
	e.share("poll/everyone")
	if text := e.see("/operator/repairs/ask", "poll Everyone with a role gets in", "todo Not let in: carl id-carl"); strings.Contains(text, "bob") || strings.Contains(text, "dave") {
		t.Error(text)
	}
}

func TestClosingAppsOnThePage(t *testing.T) {
	e, _ := operated(t)
	e.role(erin, access.Creator)
	e.role(bob, access.Creator)
	e.see("/operator/repairs/close", "Nothing to close.")
	e.publish(anna, "plain")
	e.publish(anna, "chosen")
	e.publish(bob, "former")
	e.publish(erin, "later")
	e.asBefore("plain", "chosen", "former", "later")
	e.share("chosen/everyone")
	e.role(bob, access.Viewer)
	text := e.see("/operator/repairs/close", "Three apps are open to everyone here, and nobody chose that.", "former by bob Its author can’t publish any more", "plain by anna", "Make them invite-only")
	if strings.Contains(text, "chosen by") {
		t.Error(text)
	}
	if status, to, text := e.send(olga, "/operator/repairs/close", nil, nil); status != 303 || to != "/operator/repairs/close" {
		t.Fatal(status, to, plainText(text))
	}
	e.wantIn("plain", anna)
	e.wantIn("later", erin)
	e.wantIn("chosen", anna, bob, erin)
	e.wantIn("former", anna, bob, erin)
	e.must(erin, "share_app", args{"app": "later", "everyone": true})
	text = e.see("/operator/repairs/close", "One app is open to everyone here", "former by bob", "Closed this way later by erin Set by somebody since.", "plain by anna")
	if strings.Contains(text, "Make them invite-only") { // it would do nothing
		t.Error(text)
	}
}

func TestAlarmsOnThePage(t *testing.T) {
	e, _ := operated(t)
	e.see("/operator/alarms", "No open alarms.", "No drill has raised its alarm yet.")
	e.exec(`UPDATE alarm_state SET drill_seen = unixepoch() - 3600`)
	if text := e.see("/operator/alarms", "The last one raised its alarm"); strings.Contains(text, "raised none") {
		t.Error(text)
	}
	e.exec(`UPDATE alarm_state SET drill_seen = unixepoch() - 100000`)
	e.see("/operator/alarms", "The daily drill raised none.", "the watch may not work")
	e.raise("killed")
	_, text := e.browse(olga, "GET", "/operator/alarms", nil, nil)
	if strings.Contains(text, "<b>evil") || !strings.Contains(text, "/bin/&lt;b&gt;evil&lt;/b&gt;") || !strings.Contains(text, "A process made a forbidden system call") || !strings.Contains(text, "One alarm is open.") {
		t.Fatal(text)
	}
	// Another one that is only counted keeps it open, until that was seen too.
	const path = "/operator/alarms/1/acknowledge"
	e.see(path, "Acknowledge this alarm?")
	e.raise("killed")
	if status, _, text := e.send(olga, path, url.Values{"seen": {"0"}}, nil); status != 400 || !strings.Contains(plainText(text), "More of this kind came meanwhile") || !strings.Contains(text, `name="seen" value="1"`) {
		t.Fatal(status, plainText(text))
	}
	if status, _, _ := e.send(olga, path, url.Values{}, nil); status != 400 || len(e.audited("alarm.acknowledged")) != 0 {
		t.Fatal(status)
	}
	if status, _, text := e.send(olga, path, url.Values{"seen": {"1"}}, nil); status != 303 {
		t.Fatal(status, plainText(text))
	}
	e.see("/operator/alarms", "No open alarms.", "Acknowledged lately", "and 1 more of this kind since.")
	for _, n := range []string{"1", "7", "0", "x"} {
		if status, _ := e.browse(olga, "GET", "/operator/alarms/"+n+"/acknowledge", nil, nil); status != 400 {
			t.Errorf("%s: %d", n, status)
		}
	}
	e.worker.Lock()
	e.worker.down = true
	e.worker.Unlock()
	if status, _, text := e.send(olga, "/operator/alarms/test", nil, nil); status != 400 || !strings.Contains(plainText(text), "The app server doesn't answer") {
		t.Fatal(status, plainText(text))
	}
}

// Links on the operator's pages: a role that is taken ends them, and an account
// that the registrar made gets no more rights without a warning.
func TestTheOperatorsPagesAndLinks(t *testing.T) {
	e, _, f := inviting(t)
	e.visit(olga)
	e.admin("POST", "/operator/id-olga/on")
	link := e.link("todo")
	e.registers(link, e.form(link), "zoe")
	if f.orders != 1 {
		t.Fatal(f.orders)
	}
	e.role(bob, access.Viewer)
	e.joins(bob, link)

	const made, zoe = "This account was made through an invite link.", "/operator/people/id-zoe"
	e.see(zoe+"/role", made, "Before you make them a creator", "It also ends those apps’ invite links.")
	e.see(zoe+"/operator", made, "Before you make them an operator")
	for _, page := range []string{"/role", "/operator"} {
		if text := e.see("/operator/people/id-bob" + page); strings.Contains(text, made) {
			t.Error(page, text)
		}
	}
	wantText(t, e.admin("POST", "/operator/id-zoe/on"), "TAKE IT OUT OF THE GROUP")
	for _, path := range []string{"/operator/id-zoe/off", "/operator/id-bob/on", "/operator/id-bob/off"} {
		if text := e.admin("POST", path); strings.Contains(text, "GROUP") {
			t.Error(path, text)
		}
	}

	if status, _, text := e.send(olga, "/operator/people/id-bob/role", url.Values{"role": {"none"}}, nil); status != 303 {
		t.Fatal(status, text)
	}
	e.staysOut(dave, link, errLink)
	if n := e.count(`SELECT count(*) FROM audit WHERE event = $1 AND user_id = 'id-olga' AND app = 'todo'`, inviteEnded); n != 1 {
		t.Error("the audit log doesn't say who ended the link:", n)
	}
}

func TestTheOperatorsLinksPage(t *testing.T) {
	e, _, _ := inviting(t)
	e.visit(olga)
	e.admin("POST", "/operator/id-olga/on")
	const page = "/operator/links"
	e.see("/operator", "Invite links")
	e.see(page, "No open invite links.")
	if text := e.see("/operator/apps/todo/access"); strings.Contains(text, "Invite link") {
		t.Error(text)
	}
	link := e.link("todo")
	e.see(page, "One invite link is open.", "todo by anna", "Nobody has joined through it End")
	e.joins(bob, link)
	e.see(page, "One person has joined through it")
	e.exec(`INSERT INTO joins (app, number, key, name, taken, state, user_id, form) VALUES ('todo', 'N', 'K', 'kim', 0, 'ordered', '', 'F'), ('todo', 'N', 'K', '<b>', 0, 'recorded', 'id-kim', 'G')`)
	e.see(page, "kim joins todo, since", "Their account is being made, and stays so", "Waits for the role, and stays so")
	// Whoever sees the link could join.
	secret := link[strings.LastIndex(link, "/")+1:]
	for _, path := range []string{page, "/operator/apps/todo", "/operator/apps/todo/access", "/operator/apps/todo/link/end"} {
		if status, text := e.browse(olga, "GET", path, nil, nil); status != 200 || strings.Contains(text, secret) || strings.Contains(text, "<b><b>") {
			t.Errorf("%s: %d %s", path, status, text)
		}
	}
	e.see("/operator/apps/todo/access", "Invite link It has one", "bob id-bob Joined through the link")
	e.key("")
	e.see(page, "Invite links are switched off.", "todo by anna")
	e.key(testInviteKey)
	if status, to, text := e.send(olga, "/operator/apps/todo/link/end", nil, nil); status != 303 || to != page {
		t.Fatal(status, to, text)
	}
	e.see(page, "No open invite links.")
	e.staysOut(dave, link, errLink)
	e.wantIn("todo", anna, bob)
	for _, app := range []string{"todo", "nothing"} {
		if status, _ := e.browse(olga, "GET", "/operator/apps/"+app+"/link/end", nil, nil); status < 400 {
			t.Error(app, status)
		}
		if status, _, _ := e.send(olga, "/operator/apps/"+app+"/link/end", nil, nil); status < 400 {
			t.Error(app, status)
		}
	}
}

// A deleted app isn't there to be shown, but OpenFGA may still have its grants.
func TestRepairsCountsADeletedAppThatOpenFGAHas(t *testing.T) {
	e, s := operated(t)
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	noWrites(s)
	e.must(anna, "delete_app", args{"app": "todo"})
	e.see("/operator/repairs", "A change of who can open one app isn’t in force yet.")
	// As after a restore of the database from before the app.
	e.exec(`DELETE FROM guests; DELETE FROM apps WHERE name = 'todo'`)
	e.see("/operator/repairs", "A change of who can open one app isn’t in force yet.")
	writes(s)
}

// Two clicks at once: the second finds nothing left, so it says nothing.
func TestSettlingTwiceSaysItOnce(t *testing.T) {
	e, _ := operated(t)
	e.role(carl, access.Viewer)
	e.publish(anna, "todo")
	e.leftOut("todo", carl)
	news := len(e.news())
	// The guest goes after settle has looked and before it changes anything.
	var racing, done atomic.Bool
	var looked atomic.Int32
	e.between(func(path string) bool {
		if strings.HasSuffix(path, "/read") && racing.Load() && looked.Add(1) == 2 {
			e.exec(`DELETE FROM guests WHERE user_id = 'id-carl'`)
			done.Store(true)
		}
		return true
	})
	racing.Store(true)
	status, _, text := e.send(olga, "/operator/repairs/access/todo/drop/id-carl", nil, nil)
	if status != 400 || !strings.Contains(plainText(text), "no such difference") || !done.Load() {
		t.Error(status, done.Load(), plainText(text))
	}
	if got := e.audited(accessChanged); len(got) != 0 || len(e.news()) != news {
		t.Errorf("%q %q", got, e.news()[news:])
	}
}

func TestNothingIsSaidAboutClosingNothing(t *testing.T) {
	e, _ := operated(t)
	e.role(bob, access.Creator)
	e.publish(bob, "former")
	e.asBefore("former")
	e.role(bob, access.Viewer)
	news := len(e.news())
	if status, _, text := e.send(olga, "/operator/repairs/close", nil, nil); status != 303 {
		t.Fatal(status, text)
	}
	if got := e.audited(closingAll); len(got) != 0 || len(e.news()) != news {
		t.Errorf("%q %q", got, e.news()[news:])
	}
}

func TestTakingOutSaysThatTheLinkEnds(t *testing.T) {
	e, _ := operated(t)
	e.role(carl, access.Viewer)
	e.publish(anna, "todo")
	e.leftOut("todo", carl)
	const at, ends = "/operator/repairs/access/todo/", "It also ends the app’s invite link."
	if text := e.see(at + "drop/id-carl"); strings.Contains(text, ends) {
		t.Error("there is no link", text)
	}
	e.openLink("todo")
	e.see(at+"drop/id-carl", ends)
	if text := e.see(at + "give/id-carl"); strings.Contains(text, ends) {
		t.Error(text)
	}
}
