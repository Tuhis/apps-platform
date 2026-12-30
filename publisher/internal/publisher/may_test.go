package publisher

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

// dave has no role. anna is a creator and bob a viewer, after enforced.
var dave = as{"id-dave", "dave"}

func (e *env) role(who as, r access.Role) {
	e.t.Helper()
	e.visit(who) // or it isn't known whose ID that is
	wantText(e.t, e.admin("POST", "/role/"+who.id+"/"+string(r)), ": "+string(r)+", was")
}

func enforced(t *testing.T) (*env, *accesstest.Server) {
	t.Helper()
	e, s := setupRoles(t)
	e.role(anna, access.Creator)
	e.role(bob, access.Viewer)
	return e, s
}

// raw makes one JSON-RPC request without a client, which would stop at the
// first refusal.
func (e *env) raw(who as, method string, params any) (status int, code int, message string) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	r, _ := http.NewRequest("POST", e.url+"/mcp", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := (&http.Client{Transport: who}).Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var a struct {
		Error *struct {
			Code    int
			Message string
		}
	}
	if err := json.Unmarshal(b, &a); err != nil {
		e.t.Fatalf("%s: %d %q", method, resp.StatusCode, b)
	}
	if a.Error == nil {
		return resp.StatusCode, 0, ""
	}
	return resp.StatusCode, a.Error.Code, a.Error.Message
}

const (
	saysViewer = "Ask the operator to make you a creator, then reconnect. Signing in again doesn't help."
	saysNone   = "but you haven't been given access yet. Ask the person who invited you, then reconnect. Signing in again doesn't help."
	saysLater  = "Access can't be checked right now. Try again in a few minutes. Signing in again doesn't help."
)

func (e *env) listTools() []*mcp.Tool {
	e.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(e.t.Context(), &mcp.StreamableClientTransport{Endpoint: e.url + "/mcp", HTTPClient: &http.Client{Transport: anna}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	defer s.Close()
	list, err := s.ListTools(e.t.Context(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return list.Tools
}

func (e *env) tools() []string {
	e.t.Helper()
	var names []string
	for _, t := range e.listTools() {
		names = append(names, t.Name)
	}
	if len(names) < 12 {
		e.t.Fatal(names)
	}
	return names
}

func TestOnlyCreatorsUseMCP(t *testing.T) {
	e, _ := enforced(t)
	type req struct {
		method string
		params any
	}
	reqs := []req{
		{"initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "x", "version": "1"}}},
		{"ping", nil}, {"tools/list", map[string]any{}}, {"prompts/list", map[string]any{}}, {"resources/list", map[string]any{}},
	}
	for _, name := range e.tools() {
		reqs = append(reqs, req{"tools/call", map[string]any{"name": name, "arguments": map[string]any{"app": "todo", "name": "todo", "version": 1, "upload_id": "x"}}})
	}
	for _, r := range reqs {
		what := fmt.Sprint(r.method, " ", r.params)
		if status, code, text := e.raw(anna, r.method, r.params); status != 200 || code == refusedCode {
			t.Errorf("a creator: %s: %d %d %s", what, status, code, text)
		}
		for who, want := range map[as]string{bob: "You are signed in as bob, who can open apps here but not publish them. " + saysViewer, dave: "You are signed in as dave, " + saysNone} {
			if status, code, text := e.raw(who, r.method, r.params); status != 200 || code != refusedCode || text != want {
				t.Errorf("%s: %s: %d %d %s", who.name, what, status, code, text)
			}
		}
	}
	var n int
	if err := e.p.db.QueryRow(`SELECT count(*) FROM apps WHERE owner IN ($1, $2)`, bob.id, dave.id).Scan(&n); err != nil || n != 0 {
		t.Fatal("a refused person has an app", n, err)
	}
	// Without a login it is still the 401 that tells an agent where to sign in.
	if status, _ := e.request("POST", "/mcp", nil, []byte("{}")); status != 401 {
		t.Fatal(status)
	}
}

func justEnforced(t *testing.T) *env { e, _ := enforced(t); return e }

func TestConsoleByRole(t *testing.T) { eachConsoleWith(t, justEnforced, testConsoleByRole) }

func testConsoleByRole(t *testing.T, e *env) {
	e.role(bob, access.Creator)
	e.role(dave, access.Creator)
	apps := map[as]string{anna: "annas", bob: "bobs", dave: "daves"}
	for who, app := range apps {
		e.publish(who, app)
		if status, _ := e.browse(who, "POST", "/apps/"+app+"/secrets/KEY", url.Values{"value": {"1"}}, nil); status != 200 {
			t.Fatal(status)
		}
		e.worker.apps[app].data = []byte("data")
	}
	e.role(bob, access.Viewer)
	e.role(dave, access.None)

	for _, c := range []struct {
		method, path          string
		creator, viewer, none int
		viewerSees            string
	}{
		{"GET", "/", 200, 200, 403, "You can&#39;t change these any more, but you can download their data and source."},
		{"GET", "/connect", 200, 200, 403, "To publish your own, ask the operator to make you a creator."},
		{"GET", "/apps/APP", 200, 200, 403, "You can&#39;t change this app any more"},
		{"GET", "/apps/APP?days=30", 200, 200, 403, "You can&#39;t change this app any more"},
		{"GET", "/apps/APP/versions/1/source", 200, 200, 403, ""},
		{"GET", "/apps/APP/data", 200, 200, 403, ""},
		{"GET", "/apps/APP/secrets/KEY", 200, 403, 403, "Ask the operator to make you a creator."},
		{"POST", "/apps/APP/secrets/KEY", 200, 403, 403, "Ask the operator to make you a creator."},
	} {
		for who, want := range map[as]int{anna: c.creator, bob: c.viewer, dave: c.none} {
			path := strings.ReplaceAll(c.path, "APP", apps[who])
			var form url.Values
			if c.method == "POST" {
				form = url.Values{"value": {"new"}}
			}
			status, text := e.browse(who, c.method, path, form, nil)
			if status != want {
				t.Errorf("%s %s as %s: %d", c.method, path, who.name, status)
			}
			viewerText := strings.ReplaceAll(c.viewerSees, "&#39;", "'")
			if who == bob && !strings.Contains(strings.NewReplacer("&#39;", "'", "’", "'").Replace(text), viewerText) {
				t.Errorf("%s: no %q in %s", path, viewerText, text)
			}
			if who == bob && strings.Contains(text, "<form") {
				t.Errorf("%s offers a viewer a form", path)
			}
			if who == dave && !strings.Contains(text, "Ask the person who invited you.") {
				t.Errorf("%s: %s", path, text)
			}
		}
		// A refusal doesn't say whether there is such an app.
		if c.none == 403 && strings.Contains(c.path, "APP") {
			for _, who := range []as{dave, bob} {
				_, own := e.browse(who, c.method, strings.ReplaceAll(c.path, "APP", apps[who]), nil, nil)
				_, nope := e.browse(who, c.method, strings.ReplaceAll(c.path, "APP", "nope"), nil, nil)
				if (who == dave || c.viewer == 403) && own != nope {
					t.Errorf("%s tells the difference: %s, %s", c.path, own, nope)
				}
			}
		}
	}
	if e.worker.apps["bobs"].secrets["KEY"] != "1" || e.worker.apps["daves"].secrets["KEY"] != "1" || e.worker.apps["annas"].secrets["KEY"] != "new" {
		t.Fatal("a secret was changed by whom it shouldn't, or not by whom it should")
	}
	// Removing goes through the same form.
	if status, _ := e.browse(bob, "POST", "/apps/bobs/secrets/KEY", url.Values{"remove": {"1"}}, nil); status != 403 || e.worker.apps["bobs"].secrets["KEY"] != "1" {
		t.Fatal(status)
	}
	// A viewer without apps isn't told about changing them.
	e.role(as{"id-eve", "eve"}, access.Viewer)
	if _, text := e.browse(as{"id-eve", "eve"}, "GET", "/", nil, nil); strings.Contains(text, "any more") || strings.Contains(text, "no apps yet") || !strings.Contains(text, "sk them for the address") {
		t.Fatal(text)
	}
	if status, _ := e.request("GET", "/.well-known/oauth-protected-resource", nil, nil); status != 200 {
		t.Fatal(status)
	}
}

// Use, limits and events go with the app: a viewer still sees those of their own.
func TestUseInTheConsoleByRole(t *testing.T) {
	eachConsoleWith(t, justEnforced, testUseInTheConsoleByRole)
}

func testUseInTheConsoleByRole(t *testing.T, e *env) {
	e.role(bob, access.Creator)
	e.role(dave, access.Creator)
	apps := map[as]string{anna: "annas", bob: "bobs", dave: "daves"}
	e.worker.enforced = today
	for who, app := range apps {
		e.publish(who, app)
	}
	e.olderApps()
	for _, app := range apps {
		e.app(app, func(a *fakeApp) { a.use = args{"events": []Event{{time.Now().Unix(), "memory", 512}}} })
	}
	e.measured()
	e.role(bob, access.Viewer)
	e.role(dave, access.None)
	list, memory := []string{"31 of 512 MB", "Hit a limit in the last day: memory", "All your apps together"}, "31 of 512 MB"
	if e.p.cfg.NewConsole != "" {
		list = []string{"31 MB", "ran out of memory in the last day", "All your apps together"}
		memory = "<b>31</b> <small>of 512 MB"
	}
	for path, shows := range map[string][]string{
		"/":                 list,
		"/apps/APP":         {memory, "Ran out of memory (512 MB)", "<figure", "Over time"},
		"/apps/APP?days=30": {memory, "Ran out of memory (512 MB)", "<figure", "Over time"},
	} {
		for who, app := range apps {
			status, text := e.browse(who, "GET", strings.ReplaceAll(path, "APP", app), nil, nil)
			if want := map[as]int{anna: 200, bob: 200, dave: 403}[who]; status != want {
				t.Errorf("%s as %s: %d", path, who.name, status)
			}
			for _, s := range shows {
				if strings.Contains(text, s) != (who != dave) {
					t.Errorf("%s as %s: %q in %s", path, who.name, s, text)
				}
			}
			// What to do about it is only for who can.
			if advice := strings.Contains(text, "Your agent can look for that") && strings.Contains(text, "the operator can allow it"); advice != (who == anna && path != "/") {
				t.Errorf("%s as %s: advice: %v", path, who.name, advice)
			}
			for _, other := range apps {
				if other != app && strings.Contains(text, other) {
					t.Errorf("%s as %s shows %s", path, who.name, other)
				}
			}
		}
	}
	for _, query := range []string{"", "?days=30"} {
		if status, text := e.browse(bob, "GET", "/apps/annas"+query, nil, nil); status == 200 || strings.Contains(text, "MB") {
			t.Error("a viewer sees someone else's use", status, text)
		}
	}
}

func TestStartAndRollbackByRole(t *testing.T) {
	e, _ := enforced(t)
	apps := map[as]string{anna: "annas", bob: "bobs", dave: "daves"}
	e.worker.enforced = append(today, "crashes")
	for who, app := range apps {
		e.role(who, access.Creator)
		e.publish(who, app)
		e.must(who, "deploy", args{"app": app, "upload_id": e.upload(who, app, "Dockerfile", "FROM scratch")})
	}
	e.role(bob, access.Viewer)
	e.role(dave, access.None)
	for who, app := range apps {
		e.app(app, func(a *fakeApp) { a.stopped, a.use = true, args{"crashed": true} })
		// In this order: going back starts the app too.
		for _, call := range []struct {
			tool string
			args args
		}{{"start_app", args{"app": app}}, {"rollback", args{"app": app, "version": 1}}} {
			tool := call.tool
			_, code, text := e.raw(who, "tools/call", map[string]any{"name": tool, "arguments": call.args})
			if refused := code == refusedCode; refused != (who != anna) {
				t.Errorf("%s as %s: %s", tool, who.name, text)
			}
		}
		e.app(app, func(a *fakeApp) {
			if a.stopped != (who != anna) || (a.current == 1) != (who == anna) {
				t.Errorf("%s: stopped: %v, version %d", app, a.stopped, a.current)
			}
		})
	}
	var n int
	if err := e.p.db.QueryRow(`SELECT count(*) FROM audit WHERE event = 'start.started'`).Scan(&n); err != nil || n != 1 {
		t.Error(n, "starts", err)
	}
}

func TestUploadAndDownloadTokensByRole(t *testing.T) {
	e, s := enforced(t)
	e.publish(anna, "todo")
	path, token, id := e.ticket(anna, "todo")
	archive := pack("Dockerfile", "FROM scratch")
	source := func() (string, map[string]string) {
		text := e.must(anna, "download_source", args{"app": "todo", "version": 1})
		return "/downloads/" + find(t, `/downloads/([0-9a-f]{32})`, text), map[string]string{"Download-Token": find(t, `Download-Token: ([0-9a-f]{64})`, text)}
	}
	down1, token1 := source()
	down2, token2 := source()

	e.role(anna, access.Viewer)
	if status, text := e.request("PUT", path, token, archive); status != 403 || !strings.Contains(text, "make you a creator") {
		t.Fatal(status, text)
	}
	if status, _ := e.request("GET", down1, token1, nil); status != 200 {
		t.Fatal("a viewer's link from before:", status)
	}
	e.role(anna, access.None)
	for _, c := range []struct {
		method, path string
		h            map[string]string
	}{{"PUT", path, token}, {"GET", down2, token2}} {
		if status, text := e.request(c.method, c.path, c.h, archive); status != 403 || !strings.Contains(text, "haven't been given access") {
			t.Fatal(status, text)
		}
	}
	s.Fail("stopped")
	if status, text := e.request("PUT", path, token, archive); status != 503 || !strings.Contains(text, "can't be checked") {
		t.Fatal(status, text)
	}
	s.Fail("")
	// None of that used the tokens up.
	e.role(anna, access.Creator)
	if status, text := e.request("PUT", path, token, archive); status != 200 {
		t.Fatal(status, text)
	}
	if status, _ := e.request("GET", down2, token2, nil); status != 200 {
		t.Fatal(status)
	}
	e.must(anna, "deploy", args{"app": "todo", "upload_id": id})
}

func TestAChangedRoleCountsOnEveryCopy(t *testing.T) {
	e, _ := enforced(t)
	other := *e
	other.p, other.url, _ = e.another()
	for i, r := range []access.Role{access.Viewer, access.Creator, access.None, access.Creator} {
		e.role(anna, r)
		for _, copy := range []*env{&other, e} {
			_, code, text := copy.raw(anna, "tools/list", map[string]any{})
			if refused := code == refusedCode; refused != (r != access.Creator) {
				t.Fatalf("change %d to %s: %s", i, r, text)
			}
		}
	}
}

func TestADeploymentUnderWayIsFinished(t *testing.T) {
	e, _ := enforced(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.p.wait = 50 * time.Millisecond
	wantText(t, e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "slow")}), "still running")
	e.role(anna, access.Viewer)
	e.worker.Lock()
	e.worker.release = true
	e.worker.Unlock()
	e.waitFor("the deployment", func() bool { return e.events("published") == "anna published todo" })
}

func TestFailuresOfOpenFGARefuse(t *testing.T) {
	e, s := enforced(t)
	e.publish(anna, "todo")
	path, token, _ := e.ticket(anna, "todo")
	for _, how := range accesstest.Failures {
		s.Fail(how)
		start := time.Now()
		for _, who := range []as{anna, bob, dave} {
			if status, code, text := e.raw(who, "tools/list", map[string]any{}); status != 200 || code != refusedCode || text != saysLater {
				t.Fatalf("%s: %s: %d %d %s", how, who.name, status, code, text)
			}
		}
		if took := time.Since(start); took > 9*time.Second {
			t.Fatalf("%s took %v for three", how, took)
		}
		for _, setting := range []string{"", "everyone"} {
			e.p.cfg.NewConsole = setting
			for _, page := range []string{"/", "/apps/todo", "/apps/todo/secrets/KEY"} {
				start := time.Now()
				if status, text := e.browse(anna, "GET", page, nil, nil); status != 503 || !strings.Contains(strings.ReplaceAll(text, "&#39;", "'"), "Access can't be checked right now") {
					t.Fatalf("%s: %s: %d %s", how, page, status, text)
				}
				if took := time.Since(start); took > 3*time.Second {
					t.Fatalf("%s took %v, new console: %q", how, took, setting)
				}
			}
		}
		if status, _ := e.request("PUT", path, token, nil); status != 503 {
			t.Fatal(how, status)
		}
	}
	s.Fail("")
	e.must(anna, "list_apps", nil)
}

func TestReadyOnceItCanAsk(t *testing.T) {
	e, s := enforced(t)
	ready := func(p *Publisher) int {
		rw := httptest.NewRecorder()
		p.MetricsHandler().ServeHTTP(rw, httptest.NewRequest("GET", "/ready", nil))
		return rw.Code
	}
	s.Fail("stopped")
	e.start()
	go e.p.WatchAccess(t.Context())
	time.Sleep(50 * time.Millisecond)
	if n := ready(e.p); n != 503 {
		t.Fatal("without OpenFGA:", n)
	}
	wantText(t, e.admin("GET", "/users"), "error:") // the commands work all the same
	s.Fail("")
	e.waitFor("ready", func() bool { return ready(e.p) == 200 })

	cfg := e.cfg
	cfg.Access = access.Config{}
	if _, err := New(cfg, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("starts without anyone to ask")
	}
}
