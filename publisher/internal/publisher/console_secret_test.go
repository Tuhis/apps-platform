package publisher

import (
	"bytes"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// post sends a form like a browser, but doesn't follow where it is sent.
func (e *env) post(who as, path string, form url.Values) (*http.Response, string) {
	e.t.Helper()
	r, _ := http.NewRequest("POST", e.url+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := (&http.Client{Transport: who, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestNewAddressesDontExistToday(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	newOnes := []string{"/apps/todo/secrets/KEY/saved", "/apps/todo/secrets/KEY/removed", "/apps/todo/secrets/KEY/remove", "/state", "/apps/todo/state"}
	for _, setting := range []string{"", "id-bob"} {
		e.p.cfg.NewConsole = setting
		for _, who := range []as{anna, {id: "id-stranger", name: "stranger"}} {
			none, noText := e.open(who, "GET", "/apps/todo/secrets/KEY/nonsense", nil)
			if none.StatusCode != 404 {
				t.Fatal(none.StatusCode)
			}
			for _, path := range newOnes {
				resp, text := e.open(who, "GET", path, nil)
				resp.Header.Del("Date")
				none.Header.Del("Date")
				if resp.StatusCode != 404 || text != noText || !reflect.DeepEqual(resp.Header, none.Header) {
					t.Errorf("%q, %s, %s: %d %v %q", setting, who.name, path, resp.StatusCode, resp.Header, text)
				}
			}
		}
	}
	e.p.cfg.NewConsole = "id-anna"
	for _, path := range newOnes {
		if resp, _ := e.open(anna, "GET", path, nil); resp.StatusCode == 404 {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
}

// Each page about a secret says what is so when it is opened, whoever made the
// link and whatever happened before.
func TestPagesAboutASecretSayWhatIsSo(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	e.worker.enforced = []string{"memory"}
	e.publish(anna, "todo")
	const page, name, app = "/apps/todo/secrets/KEY", `<bdi class="name">KEY</bdi>`, `<bdi class="name">todo</bdi>`
	says := func(path, want string, never ...string) {
		t.Helper()
		resp, text := e.open(anna, "GET", path, nil)
		if resp.StatusCode != 200 || !strings.Contains(text, want) || strings.Contains(text, "<script") {
			t.Errorf("%s: %d, no %q in %s", path, resp.StatusCode, want, text)
		}
		for _, n := range never {
			if strings.Contains(text, n) {
				t.Errorf("%s has %q", path, n)
			}
		}
		if policy := resp.Header.Get("Content-Security-Policy"); policy != console.Policy(&console.Secret{}) || strings.Contains(policy, "script-src") {
			t.Errorf("%s: %s", path, policy)
		}
	}

	says(page, "Enter a value for "+name, "Replace", "asked for it")
	says(page+"/saved", name+" isn’t set.", "Saved")
	if resp, _ := e.open(anna, "GET", page+"/remove", nil); resp.StatusCode != 303 || resp.Header.Get("Location") != page+"/removed" {
		t.Error("offers to remove what isn't there", resp.StatusCode)
	}

	resp, _ := e.post(anna, page, url.Values{"value": {"1"}})
	if resp.StatusCode != 303 || resp.Header.Get("Location") != page+"/saved" {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	says(page+"/saved", "Saved. <span>"+app+"</span> is running with it.")
	says(page+"/removed", name+" is still set.", "is gone")
	says(page, "Replace the value of "+name)

	e.worker.apps["todo"].use = args{"crashed": true}
	says(page+"/saved", "Saved, but <span>"+app+"</span> isn’t running.", " is running with it")
	says(page+"/saved", "Stopped after crashes")
	e.worker.apps["todo"].use = nil
	e.p.db.Exec(`UPDATE apps SET stopped = true WHERE name = 'todo'`)
	says(page+"/saved", "Stopped by the operator", " is running with it")
	e.worker.down = true
	for _, after := range []string{"/saved", "/removed"} {
		says(page+after, "It isn’t known right now whether "+name+" is set.", "Saved", "is gone")
	}
	says(page, "Enter a value for "+name)
	says(page+"/remove", "Remove "+name+"?")
	e.worker.down = false
	e.p.db.Exec(`UPDATE apps SET stopped = false WHERE name = 'todo'`)

	// Asking changes nothing.
	says(page+"/remove", "Remove "+name+"?")
	if e.worker.apps["todo"].secrets["KEY"] != "1" {
		t.Fatal("removed by looking")
	}
	resp, _ = e.post(anna, page, url.Values{"remove": {"1"}})
	if resp.StatusCode != 303 || resp.Header.Get("Location") != page+"/removed" {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	says(page+"/removed", name+" is gone.")

	// What went wrong is told at once, as it is kept nowhere.
	e.worker.logs = "needs another"
	resp, text := e.post(anna, page, url.Values{"value": {"1"}})
	if resp.StatusCode != 400 || !strings.Contains(text, "KEY may not have been saved") || !strings.Contains(text, "The app server says") || !strings.Contains(text, "&lt;b&gt;exited") || !strings.Contains(text, `href="`+page+`"`) {
		t.Fatal(resp.StatusCode, text)
	}
	e.worker.logs = "still needs it"
	if resp, text = e.post(anna, page, url.Values{"remove": {"1"}}); resp.StatusCode != 400 || !strings.Contains(text, "KEY may not have been removed") || !strings.Contains(text, `href="`+page+`/remove"`) {
		t.Fatal(resp.StatusCode, text)
	}

	// An app whose first version never worked, perhaps for want of the secret.
	e.worker.logs = ""
	e.must(anna, "create_app", args{"name": "quiz"})
	e.call(anna, "deploy", args{"app": "quiz", "upload_id": e.upload(anna, "quiz", "Dockerfile", "bad")})
	e.post(anna, "/apps/quiz/secrets/KEY", url.Values{"value": {"1"}})
	says("/apps/quiz/secrets/KEY/saved", `Saved, but <span><bdi class="name">quiz</bdi></span> isn’t running.`, "Open <bdi")
}

type syncBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}

func TestSecretsValueIsNowhere(t *testing.T) {
	eachConsole(t, func(t *testing.T, e *env) {
		e.publish(anna, "todo")
		var logged syncBuffer
		e.p.log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
		const value, page = "sk-Very5ecret", "/apps/todo/secrets/KEY"
		look := func(what string, resp *http.Response, text string) {
			t.Helper()
			var all strings.Builder
			all.WriteString(text)
			for h := range maps.Values(resp.Header) {
				all.WriteString(strings.Join(h, "\n"))
			}
			if strings.Contains(all.String(), value) {
				t.Errorf("%s has the value: %s", what, all.String())
			}
		}
		long := value + strings.Repeat("a", 5*maxSecret)
		for what, c := range map[string]struct {
			path, value, logs string
			down, stopped     bool
			who               as
		}{
			"saved":             {path: page, value: value, who: anna},
			"not started":       {path: page, value: value, logs: "needs another", who: anna},
			"not saved":         {path: page, value: value, logs: "disk full", who: anna},
			"server away":       {path: page, value: value, down: true, who: anna},
			"stopped":           {path: page, value: value, stopped: true, who: anna},
			"with a NUL":        {path: page, value: value + "\x00", who: anna},
			"too long":          {path: page, value: value + strings.Repeat("a", maxSecret), who: anna},
			"more than is read": {path: page, value: long, who: anna},
			"a bad name":        {path: "/apps/todo/secrets/key", value: value, who: anna},
			"someone else's":    {path: page, value: value, who: bob},
			"without a role":    {path: page, value: value, who: as{id: "id-stranger", name: "stranger"}},
		} {
			e.worker.Lock()
			e.worker.logs, e.worker.down = c.logs, c.down
			e.worker.Unlock()
			e.p.db.Exec(`UPDATE apps SET stopped = $1`, c.stopped)
			resp, text := e.post(c.who, c.path, url.Values{"value": {c.value}})
			if (resp.StatusCode == 303) != (what == "saved") {
				t.Errorf("%s: %d", what, resp.StatusCode)
			}
			look(what, resp, text)
		}
		e.worker.logs, e.worker.down = "", false
		e.p.db.Exec(`UPDATE apps SET stopped = false`)
		if resp, _ := e.post(anna, page, url.Values{"value": {value}}); resp.StatusCode != 303 || e.worker.apps["todo"].secrets["KEY"] != value {
			t.Fatal(resp.StatusCode)
		}
		for _, path := range []string{"/", "/apps/todo", page, page + "/saved", page + "/remove", page + "/removed"} {
			resp, text := e.open(anna, "GET", path, nil)
			look(path, resp, text)
		}
		for _, table := range []string{"audit", "outbox", "apps", "versions"} {
			var text string
			if err := e.p.db.QueryRow(`SELECT coalesce(json_agg(t)::text, '') FROM ` + table + ` AS t`).Scan(&text); err != nil || strings.Contains(text, value) {
				t.Errorf("%s: %v %s", table, err, text)
			}
		}
		logged.Lock()
		defer logged.Unlock()
		if text := logged.String(); !strings.Contains(text, "secret.set") || strings.Contains(text, value) {
			t.Errorf("the log: %s", text)
		}
	})
}
