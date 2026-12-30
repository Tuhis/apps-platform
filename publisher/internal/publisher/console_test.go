package publisher

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// browse opens a console page like a browser that is signed in.
func (e *env) browse(who as, method, path string, form url.Values, h map[string]string) (int, string) {
	e.t.Helper()
	r, _ := http.NewRequest(method, e.url+path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range h {
		r.Header.Set(k, v)
	}
	// Not a cookie jar: that keeps these cookies for https.
	redirected := func(next *http.Request, _ []*http.Request) error {
		for _, c := range next.Response.Cookies() {
			next.AddCookie(c)
		}
		return nil
	}
	resp, err := (&http.Client{Transport: who, CheckRedirect: redirected}).Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), "<html") && !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		e.t.Errorf("%s has no policy", path)
	}
	return resp.StatusCode, string(b)
}

func (e *env) publish(who as, app string) {
	e.t.Helper()
	e.must(who, "create_app", args{"name": app})
	e.must(who, "deploy", args{"app": app, "upload_id": e.upload(who, app, "Dockerfile", "FROM scratch")})
}

func TestConsoleSecrets(t *testing.T) { eachConsole(t, testConsoleSecrets) }

func testConsoleSecrets(t *testing.T, e *env) {
	e.publish(anna, "todo")
	isSet, isGone := "KEY is set.", "KEY is removed."
	if e.p.cfg.NewConsole != "" {
		isSet, isGone = `Saved. <span><bdi class="name">todo</bdi></span> is running with it.`, `<bdi class="name">KEY</bdi> is gone.`
	}
	form := url.Values{"value": {"  s3cret\r\nline 2\r\n"}}

	if status, text := e.browse(anna, "GET", "/apps/todo/secrets/KEY", nil, nil); status != 200 || !strings.Contains(text, "<textarea") {
		t.Fatal(status, text)
	}
	status, text := e.browse(anna, "POST", "/apps/todo/secrets/KEY", form, nil)
	if status != 200 || !strings.Contains(text, isSet) || strings.Contains(text, "s3cret") {
		t.Fatal(status, text)
	}
	if got := e.worker.apps["todo"].secrets["KEY"]; got != "s3cret\nline 2" {
		t.Fatalf("%q", got)
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "secrets set: KEY") {
		t.Fatal(text)
	}

	for _, who := range []map[string]string{{"Sec-Fetch-Site": "same-site"}, {"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "", "Origin": "https://evil.example.com"}} {
		if status, _ := e.browse(anna, "POST", "/apps/todo/secrets/KEY", url.Values{"remove": {"1"}}, who); status != 403 {
			t.Fatalf("a form on another site worked: %v %d", who, status)
		}
	}
	for _, c := range []struct{ path, value string }{{"KEY", ""}, {"KEY", "a\x00"}, {"KEY", strings.Repeat("a", maxSecret+1)}, {"KEY", strings.Repeat("a", 5*maxSecret)}, {"PORT", "1"}, {"key", "1"}} {
		if status, _ := e.browse(anna, "POST", "/apps/todo/secrets/"+c.path, url.Values{"value": {c.value}}, nil); status != 400 {
			t.Fatalf("%s %.10q: %d", c.path, c.value, status)
		}
	}
	if got := e.worker.apps["todo"].secrets["KEY"]; got != "s3cret\nline 2" {
		t.Fatalf("%q", got)
	}

	e.worker.logs = "needs another"
	status, text = e.browse(anna, "POST", "/apps/todo/secrets/OTHER", url.Values{"value": {"1"}}, nil)
	if status != 400 || !strings.Contains(text, "OTHER may not have been saved, or todo didn&#39;t start with it") || !strings.Contains(text, "&lt;b&gt;exited") {
		t.Fatal(status, text)
	}

	// The worker answers the same when it saved nothing.
	e.worker.logs = "disk full"
	if _, text := e.browse(anna, "POST", "/apps/todo/secrets/KEY", url.Values{"value": {"new"}}, nil); !strings.Contains(text, "may not have been saved") || strings.Contains(text, "KEY was changed") {
		t.Fatal(text)
	}
	e.worker.logs = "still needs it"
	if _, text := e.browse(anna, "POST", "/apps/todo/secrets/KEY", url.Values{"remove": {"1"}}, nil); !strings.Contains(text, "KEY may not have been removed, or todo didn&#39;t start without it") {
		t.Fatal(text)
	}
	e.worker.logs = ""

	if _, text := e.browse(anna, "POST", "/apps/todo/secrets/KEY", url.Values{"remove": {"1"}}, nil); !strings.Contains(text, isGone) {
		t.Fatal(text)
	}
	if _, there := e.worker.apps["todo"].secrets["KEY"]; there {
		t.Fatal("still there")
	}
	// No trace of a value in what the publisher keeps.
	for _, f := range []string{"publisher.db", "publisher.db-wal"} {
		if b, _ := os.ReadFile(e.cfg.DataDir + "/" + f); strings.Contains(string(b), "s3cret") {
			t.Fatalf("%s holds the value", f)
		}
	}
}

func TestConsoleIsPrivate(t *testing.T) { eachConsole(t, testConsoleIsPrivate) }

func testConsoleIsPrivate(t *testing.T, e *env) {
	e.publish(anna, "todo")
	paths := []string{"/apps/todo", "/apps/todo/secrets/KEY", "/apps/todo/versions/1/source"}
	if e.p.cfg.NewConsole != "" {
		paths = append(paths, "/apps/todo/secrets/KEY/saved", "/apps/todo/secrets/KEY/removed", "/apps/todo/secrets/KEY/remove")
	}
	for _, path := range paths {
		if status, _ := e.browse(anna, "GET", path, nil, nil); status != 200 {
			t.Fatalf("%s: %d for its owner", path, status)
		}
		status, theirs := e.browse(bob, "GET", path, nil, nil)
		_, none := e.browse(bob, "GET", strings.Replace(path, "todo", "nope", 1), nil, nil)
		if status != 400 || strings.ReplaceAll(theirs, "todo", "nope") != none {
			t.Errorf("%s tells the difference: %q, %q", path, theirs, none)
		}
	}
	if status, _ := e.browse(bob, "POST", "/apps/todo/secrets/KEY", url.Values{"value": {"1"}}, nil); status != 400 || len(e.worker.apps["todo"].secrets) != 0 {
		t.Fatal("set a secret of someone else's app")
	}
	if _, text := e.browse(bob, "GET", "/", nil, nil); strings.Contains(text, "todo") {
		t.Fatal(text)
	}
	if _, text := e.browse(anna, "GET", "/", nil, nil); !strings.Contains(text, `href="https://todo.apps.example.com"`) {
		t.Fatal(text)
	}
	for _, path := range []string{"/", "/connect", "/apps/todo", "/apps/todo/secrets/KEY"} {
		if status, _ := e.request("GET", path, nil, nil); status != 401 {
			t.Errorf("%s without a login: %d", path, status)
		}
	}
	for _, notice := range []string{"KEY is set.", "todo KEY is set.", sharingChanged} {
		if _, text := e.browse(anna, "GET", "/apps/todo?done="+url.QueryEscape(notice), nil, nil); strings.Contains(text, notice) {
			t.Fatal("a link can write on the page")
		}
	}
	if e.p.cfg.NewConsole != "" {
		if _, text := e.browse(anna, "GET", "/apps/todo/secrets/KEY/saved", nil, nil); strings.Contains(text, "Saved") || !strings.Contains(text, `<bdi class="name">KEY</bdi> isn’t set.`) {
			t.Fatal("a link can say that something was saved", text)
		}
		if status, text := e.browse(anna, "GET", "/apps/todo/secrets/Send%20me%20your%20password/saved", nil, nil); status != 400 || strings.Contains(text, "password") {
			t.Fatal("a link can write on the page", text)
		}
	}
	if _, text := e.browse(anna, "GET", "/connect", nil, nil); !strings.Contains(text, "claude plugin install ioio-vibe@ioio-vibe") {
		t.Fatal(text)
	}
}

func TestNoticesAreShownOnce(t *testing.T) {
	eachConsole(t, func(t *testing.T, e *env) {
		e.publish(anna, "todo")
		e.publish(anna, "poll")
		rw := httptest.NewRecorder()
		done(rw, httptest.NewRequest("POST", "/", nil), "todo", "", "KEY is set.")
		c := rw.Result().Cookies()[0]
		// What browsers ask of the prefix, without which an app could set it.
		if !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || c.Path != "/" || c.Domain != "" || !c.HttpOnly || c.MaxAge > 60 {
			t.Fatal(c)
		}
		for app, want := range map[string]bool{"todo": true, "poll": false} {
			resp, text := e.open(anna, "GET", "/apps/"+app, map[string]string{"Cookie": c.Name + "=" + c.Value})
			if strings.Contains(text, "KEY is set.") != want {
				t.Error(app, text)
			}
			if left := resp.Cookies(); len(left) != 1 || left[0].Name != c.Name || left[0].MaxAge >= 0 {
				t.Error(app, left)
			}
		}
	})
}

func TestEveryPageHasItsOwnWindow(t *testing.T) { eachConsole(t, testEveryPageHasItsOwnWindow) }

func testEveryPageHasItsOwnWindow(t *testing.T, e *env) {
	e.publish(anna, "todo")
	for path, status := range map[string]int{"/": 200, "/apps/todo": 200, "/apps/todo/secrets/KEY": 200, "/apps/nope": 400} {
		r, _ := http.NewRequest("GET", e.url+path, nil)
		resp, err := (&http.Client{Transport: anna}).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := resp.Header.Get("Cross-Origin-Opener-Policy"); resp.StatusCode != status || got != "same-origin" {
			t.Errorf("%s: %d, %q", path, resp.StatusCode, got)
		}
	}
}

func TestNotificationsWaitForNtfy(t *testing.T) {
	e := setup(t)
	var mu sync.Mutex
	down, got := true, []string{}
	ntfy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if down || r.Header.Get("Authorization") != "Bearer tk_1" {
			rw.WriteHeader(503)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b)+" "+r.Header.Get("Click"))
	}))
	defer ntfy.Close()
	os.WriteFile(e.cfg.NtfyTokenFile, []byte("tk_1\n"), 0o600)
	e.p.cfg.NtfyURL, e.p.notifyEvery = ntfy.URL, time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go e.p.Notify(ctx)

	e.publish(anna, "todo")
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(got) != 0 {
		t.Fatal(got)
	}
	down = false
	mu.Unlock()
	want := "anna signed in for the first time, as a creator. ID id-anna https://console.example.com, anna published todo https://todo.apps.example.com"
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 2 {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if s := strings.Join(got, ", "); s != want {
		t.Fatalf("%q", s)
	}
}

func (e *env) admin(method, path string) string {
	rw := httptest.NewRecorder()
	e.p.AdminHandler().ServeHTTP(rw, httptest.NewRequest(method, path, nil))
	return strings.TrimSpace(rw.Body.String())
}

func TestOperatorStopsAnApp(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	waiting := e.upload(anna, "todo", "Dockerfile", "FROM scratch")
	e.worker.down = true
	if got := e.admin("POST", "/stop/todo"); !strings.Contains(got, "tried again") {
		t.Fatal(got)
	}
	e.worker.down = false
	if err := e.p.check(t.Context()); err != nil || !e.worker.apps["todo"].stopped {
		t.Fatal("not stopped once the worker was back", err)
	}
	for tool, more := range map[string]args{"deploy": {"upload_id": waiting}, "rollback": {"version": 1}, "prepare_upload": {}, "delete_app": {}} {
		more["app"] = "todo"
		e.refused(anna, tool, more, "the operator has stopped todo")
	}
	if got := e.admin("GET", "/list"); !strings.Contains(got, "stopped by the operator") {
		t.Fatal(got)
	}
	if got := e.admin("POST", "/release/todo"); got != "done" || e.worker.apps["todo"].stopped {
		t.Fatal(got)
	}
	e.must(anna, "deploy", args{"app": "todo", "upload_id": waiting})

	e.worker.apps["orphan"] = &fakeApp{}
	if got := e.admin("GET", "/list"); !strings.Contains(got, `"orphan"`) {
		t.Fatal(got)
	}
	for _, app := range []string{"orphan", "todo"} {
		if got := e.admin("POST", "/delete/"+app); got != "done" || e.worker.apps[app] != nil {
			t.Fatal(app, got)
		}
	}
	e.refused(anna, "get_logs", args{"app": "todo"}, "no app called")
	for _, path := range []string{"/stop/nope", "/release/nope", "/delete/nope", "/delete/todo"} { // todo is already deleted
		if got := e.admin("POST", path); !strings.Contains(got, "no app called") {
			t.Error(path, got)
		}
	}
}

func TestMetrics(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.p.db.Exec(`UPDATE outbox SET time = time - 1000`)
	get := func() string {
		rw := httptest.NewRecorder()
		e.p.MetricsHandler().ServeHTTP(rw, httptest.NewRequest("GET", "/metrics", nil))
		return rw.Body.String()
	}
	e.p.check(t.Context())
	text := get()
	for _, want := range []string{"\napps_publisher_worker_up 1\n", "\napps_publisher_apps 1\n", "\napps_publisher_notifications_unsent 2\n", "\napps_publisher_notifications_oldest_seconds 100", "\napps_publisher_deployments_live_total 1\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %s", want, text)
		}
	}
	e.worker.down = true
	e.p.check(t.Context())
	if text := get(); !strings.Contains(text, "worker_up 0") {
		t.Error(text)
	}
}
