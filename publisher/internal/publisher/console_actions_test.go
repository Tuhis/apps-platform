package publisher

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Starting, going back and deleting (docs/04-new-console.md, NC6). todo has
// version 2 of two, and was stopped after crashing.

type action struct {
	name, path string
	form       url.Values
	page       bool              // is also a page that asks
	event      string            // in the audit log
	done       func(e *env) bool // whether it has happened
	link       string            // on the app's page
	limit      *atMost           // or none
	tool       string            // the agents' for the same
	more       func(string) args // for the tool
}

var actions = []action{
	{"start", "/apps/APP/start", url.Values{}, false, "start.started", func(e *env) bool { return !e.worker.apps["todo"].stopped }, `action="/apps/APP/start"`, &maxStarted, "start_app",
		func(app string) args { return args{"app": app} }},
	{"go back", "/apps/APP/versions/1/go-back", url.Values{}, true, "rollback.started", func(e *env) bool { return e.worker.apps["todo"].current == 1 }, `href="/apps/APP/versions/1/go-back"`, &maxRolledBack, "rollback",
		func(app string) args { return args{"app": app, "version": 1} }},
	{"delete", "/apps/APP/delete", url.Values{"name": {"APP"}}, true, "app.deleted", func(e *env) bool { return e.worker.apps["todo"] == nil }, `href="/apps/APP/delete"`, nil, "delete_app",
		func(app string) args { return args{"app": app} }},
}

func (a action) of(app string) (path string, form url.Values) {
	form = url.Values{}
	for k, v := range a.form {
		form[k] = []string{strings.ReplaceAll(v[0], "APP", app)}
	}
	return strings.ReplaceAll(a.path, "APP", app), form
}

// crash is what the worker does with an app that keeps ending.
func (e *env) crash(app string) {
	e.app(app, func(a *fakeApp) { a.stopped, a.use = true, args{"crashed": true} })
}

func (e *env) twoVersions(who as, app string) {
	e.t.Helper()
	e.publish(who, app)
	e.must(who, "deploy", args{"app": app, "upload_id": e.upload(who, app, "Dockerfile", "FROM scratch")})
	e.crash(app)
}

func (e *env) newConsoleWith(roles map[as]access.Role) {
	e.t.Helper()
	e.p.cfg.NewConsole = "everyone"
	e.worker.enforced = append(today, "crashes")
	for who, r := range roles {
		e.role(who, r)
	}
}

func eachAction(t *testing.T, f func(t *testing.T, e *env, a action)) {
	for _, a := range actions {
		t.Run(a.name, func(t *testing.T) {
			e, _ := enforced(t)
			e.newConsoleWith(nil)
			e.twoVersions(anna, "todo")
			f(t, e, a)
		})
	}
}

func TestActionsByRole(t *testing.T) {
	eachAction(t, func(t *testing.T, e *env, a action) {
		former, other, stranger := as{"id-former", "former"}, as{"id-other", "other"}, as{"id-stranger", "stranger"}
		e.role(former, access.Creator)
		e.twoVersions(former, "formers")
		e.role(former, access.Viewer)
		e.role(other, access.Creator)
		e.visit(stranger)
		methods := []string{"POST"}
		if a.page {
			methods = append(methods, "GET")
		}
		for _, method := range methods {
			for who, want := range map[as]int{other: 400, bob: 403, former: 403, stranger: 403, {id: "", name: ""}: 401} {
				theirs, form := a.of("todo")
				none, noForm := a.of("nope")
				status, text := e.browse(who, method, theirs, form, nil)
				_, nope := e.browse(who, method, none, noForm, nil)
				if status != want || strings.ReplaceAll(text, "todo", "nope") != nope {
					t.Errorf("%s as %q: %d %s", method, who.name, status, text)
				}
			}
			own, form := a.of("formers")
			none, noForm := a.of("nope")
			status, text := e.browse(former, method, own, form, nil)
			if _, nope := e.browse(former, method, none, noForm, nil); status != 403 || text != nope {
				t.Errorf("%s of one's own as a former creator: %d %s", method, status, text)
			}
		}
		if f := e.worker.apps["formers"]; a.done(e) || f == nil || !f.stopped || f.current != 2 || len(e.audited(a.event)) != 0 {
			t.Fatal("someone did it who may not")
		}

		// The owner gets there from the app's page, and sees how it is now.
		if text := e.page("/apps/todo"); !strings.Contains(text, strings.ReplaceAll(a.link, "APP", "todo")) {
			t.Error("not offered: ", text)
		}
		path, form := a.of("todo")
		if a.page {
			e.has(e.page(path), `method="post" action="`+path+`"`, `href="/apps/todo">Cancel`)
		}
		resp := e.post(anna, path, form)
		where := "/apps/todo"
		if a.name == "delete" {
			where = "/"
		}
		if resp.StatusCode != 303 || resp.Header.Get("Location") != where || !a.done(e) {
			t.Fatal(resp.StatusCode, resp.Header)
		}
		if got := e.audited(a.event); len(got) != 1 || !strings.HasPrefix(got[0], "id-anna: ") {
			t.Error("the audit log: ", got)
		}
		switch text := e.page(where); a.name {
		case "delete":
			e.hasNot(text, "todo")
		case "start":
			e.has(text, "Running, version 2", "Open app")
			e.hasNot(text, "/start")
		default:
			e.has(text, "Running, version 1", "Version 1, running", "/versions/2/go-back")
			e.hasNot(text, "/versions/1/go-back")
		}
	})
}

// post doesn't follow a redirect.
func (e *env) post(who as, path string, form url.Values) *http.Response {
	e.t.Helper()
	r, _ := http.NewRequest("POST", e.url+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := who.RoundTrip(r)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestActionsOnlyFromHere(t *testing.T) {
	eachAction(t, func(t *testing.T, e *env, a action) {
		path, form := a.of("todo")
		for _, h := range []map[string]string{{"Sec-Fetch-Site": "same-site", "Origin": "https://evil.apps.example.com"}, {"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "", "Origin": "https://evil.apps.example.com"}} {
			if status, _ := e.browse(anna, "POST", path, form, h); status != 403 || a.done(e) {
				t.Fatalf("%v: %d", h, status)
			}
		}
		// Loading a page changes nothing, whatever its address says.
		for _, method := range []string{"GET", "HEAD"} {
			for _, query := range []string{"", "?" + form.Encode()} {
				status, _ := e.browse(anna, method, path+query, nil, nil)
				if want := map[bool]int{true: 200, false: 405}[a.page]; status != want {
					t.Errorf("%s: %d", method, status)
				}
			}
		}
		if a.done(e) || len(e.audited(a.event)) != 0 {
			t.Fatal("done by looking")
		}
		if status, _ := e.browse(anna, "POST", path, form, nil); status != 200 || !a.done(e) {
			t.Fatal("not from here either: ", status)
		}
	})
}

func TestActionsOnWhatTheOperatorStopped(t *testing.T) {
	eachAction(t, func(t *testing.T, e *env, a action) {
		e.admin("POST", "/stop/todo")
		path, form := a.of("todo")
		status, text := e.browse(anna, "POST", path, form, nil)
		if status != 400 || !strings.Contains(text, "The operator has stopped todo. Ask them about it.") || a.done(e) || !e.worker.apps["todo"].stopped {
			t.Fatal(status, text)
		}
		if a.page {
			if status, _ := e.browse(anna, "GET", path, nil, nil); status != 400 {
				t.Error(status)
			}
		}
		e.hasNot(e.page("/apps/todo"), "/start", "go-back", "/delete")
	})
}

func TestActionsWaitForADeployment(t *testing.T) {
	eachAction(t, func(t *testing.T, e *env, a action) {
		e.p.wait = 50 * time.Millisecond
		e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "slow")})
		path, form := a.of("todo")
		status, text := e.browse(anna, "POST", path, form, nil)
		if status != 400 || !strings.Contains(text, "Version 3 of todo is still being deployed. Try again when that is done.") || a.done(e) {
			t.Fatal(status, text)
		}
		// The agents' tool still names a tool.
		e.refused(anna, a.tool, a.more("todo"), "version 3 of todo is still being deployed. Follow it with get_deployment")
	})
}

func TestActionsShareTheLimits(t *testing.T) {
	eachAction(t, func(t *testing.T, e *env, a action) {
		if a.limit == nil { // deleting has none, for an agent either
			return
		}
		path, form := a.of("todo")
		e.did(a.limit.event, a.limit.n-2)
		if status, text := e.browse(anna, "POST", path, form, nil); status != 200 {
			t.Fatal(status, text)
		}
		again := a.more("todo")
		if a.name == "go back" {
			again["version"] = 2
		}
		e.crash("todo")
		e.must(anna, a.tool, again) // the last one
		e.crash("todo")
		status, text := e.browse(anna, "POST", path, form, nil)
		if status != 400 || !strings.Contains(text, "which is the most for one person") || !e.worker.apps["todo"].stopped {
			t.Fatal(status, text)
		}
		e.refused(anna, a.tool, again, "Don't try again now")
		if got := e.audited("limit.reached"); len(got) != 1 {
			t.Error(got)
		}
	})
}

func TestDeletingNeedsTheName(t *testing.T) {
	e := setupNew(t)
	e.worker.enforced = today
	e.publish(anna, "todo")
	e.has(e.page("/apps/todo/delete"), "It keeps 1.5 MB, including what its visitors entered.", `href="/apps/todo/data"`, "for 14 days")
	for _, form := range []url.Values{{}, {"name": {""}}, {"name": {"Todo"}}, {"name": {"TODO"}}, {"name": {" todo"}}, {"name": {"todo "}}, {"name": {"todo\r\n"}}, {"name": {"tod"}}, {"name": {"todos"}},
		{"name": {"tоdo"}}, {"name": {"todo\x00"}}, {"name": {"nope", "todo"}}, {"Name": {"todo"}}, {"name": {strings.Repeat("a", 2*maxActionForm)}}, {"name": {"<b>evil</b>"}}} {
		status, text := e.browse(anna, "POST", "/apps/todo/delete", form, nil)
		if status != 400 || strings.Contains(text, "evil") || e.worker.apps["todo"] == nil {
			t.Fatal(form, status, text)
		}
		if len(form.Encode()) < maxActionForm && !strings.Contains(text, "so nothing was deleted") {
			t.Error(form, text)
		}
	}
	// Nor does a link that brings it.
	if status, _ := e.browse(anna, "POST", "/apps/todo/delete?name=todo", url.Values{}, nil); status != 400 || len(e.audited("app.deleted")) != 0 {
		t.Fatal(status)
	}
	e.worker.down = true
	if status, text := e.browse(anna, "POST", "/apps/todo/delete", url.Values{"name": {"todo"}}, nil); status != 400 || !strings.Contains(text, "The app server doesn&#39;t answer.") {
		t.Fatal(status, text)
	}
	e.has(e.page("/apps/todo/delete"), "How much it keeps isn’t known right now.")
	e.worker.down = false
	if resp := e.post(anna, "/apps/todo/delete", url.Values{"name": {"todo"}}); resp.StatusCode != 303 || e.worker.apps["todo"] != nil {
		t.Fatal(resp.StatusCode)
	}
	if got := e.events("todo"); got != "anna published todo; anna deleted todo" {
		t.Error(got)
	}
	// A second tap finds what there is: nothing.
	if resp := e.post(anna, "/apps/todo/delete", url.Values{"name": {"todo"}}); resp.StatusCode != 400 {
		t.Error(resp.StatusCode)
	}
}

func TestGoingBackOnlyToWhatRuns(t *testing.T) {
	e := setupNew(t)
	e.publish(anna, "todo")
	deploy := func(dockerfile string) {
		e.call(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", dockerfile)})
	}
	deploy("bad")
	deploy("FROM scratch")
	text := e.page("/apps/todo")
	e.has(text, "/versions/1/go-back")
	e.hasNot(text, "/versions/2/go-back", "/versions/3/go-back", "/start")
	e.has(e.page("/apps/todo/versions/1/go-back"), "Go back to version 1?", "Version 3 is kept", "Only the code goes back.")
	for version, want := range map[string]string{"2": "can&#39;t run version 2 any more", "3": "Version 3 is the one", "4": "no version 4", "0": "no version 0", "x": "Bad version", "99999999999999999999": "Bad version"} {
		if status, text := e.browse(anna, "GET", "/apps/todo/versions/"+version+"/go-back", nil, nil); status != 400 || !strings.Contains(text, want) {
			t.Error(version, status, text)
		}
	}
	// Tapped twice, it goes back once.
	for range 2 {
		if resp := e.post(anna, "/apps/todo/versions/1/go-back", nil); resp.StatusCode != 303 {
			t.Fatal(resp.StatusCode)
		}
	}
	if got := e.audited(maxRolledBack.event); len(got) != 1 {
		t.Error(got)
	}
	e.worker.down = true
	if status, text := e.browse(anna, "GET", "/apps/todo/versions/3/go-back", nil, nil); status != 400 || !strings.Contains(text, "Try again in a few minutes") {
		t.Error(status, text)
	}
	e.worker.down = false
	// Nothing to start, in words for a person.
	if status, text := e.browse(anna, "POST", "/apps/todo/start", nil, nil); status != 400 || strings.Contains(text, "list_apps") || !strings.Contains(text, "there is nothing to start. Its page shows how it is now.") {
		t.Error(status, text)
	}
}

// For someone with today's console these addresses are like any that doesn't
// exist, whoever they are and whatever they ask.
func TestActionsAreOnlyInTheNewConsole(t *testing.T) {
	e, _ := enforced(t)
	e.publish(anna, "todo")
	e.p.cfg.NewConsole = "id-someone"
	for _, a := range actions {
		path, _ := a.of("todo")
		for _, who := range []as{anna, bob, dave} {
			for _, method := range []string{"GET", "HEAD", "POST", "PUT"} {
				got, text := e.open(who, method, path, nil)
				none, noText := e.open(who, method, "/apps/todo/nonsense", nil)
				got.Header.Del("Date")
				none.Header.Del("Date")
				if got.StatusCode != 404 || none.StatusCode != 404 || text != noText || fmt.Sprint(got.Header) != fmt.Sprint(none.Header) {
					t.Errorf("%s %s as %s: %d %v %q", method, path, who.name, got.StatusCode, got.Header, text)
				}
			}
		}
	}
	if e.worker.apps["todo"] == nil {
		t.Fatal("deleted")
	}
}
