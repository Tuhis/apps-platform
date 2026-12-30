package publisher

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// eachConsole runs a test with today's pages and with the new ones. Every
// protection has to hold in both.
func eachConsole(t *testing.T, f func(t *testing.T, e *env)) { eachConsoleWith(t, setup, f) }

func eachConsoleWith(t *testing.T, setup func(*testing.T) *env, f func(t *testing.T, e *env)) {
	for name, setting := range map[string]string{"today": "", "new": "everyone"} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.p.cfg.NewConsole = setting
			f(t, e)
		})
	}
}

// open is browse with the headers of the answer.
func (e *env) open(who http.RoundTripper, method, path string, h map[string]string) (*http.Response, string) {
	e.t.Helper()
	r, _ := http.NewRequest(method, e.url+path, nil)
	for k, v := range h {
		r.Header.Set(k, v)
	}
	resp, err := (&http.Client{Transport: who, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

const newPage = `href="/assets/`

func TestNewConsoleIsForThoseNamed(t *testing.T) {
	e := setup(t)
	for _, who := range []as{anna, bob} {
		e.open(who, "GET", "/", nil) // a first visit
	}
	const refused = "/apps/nope"
	_, before := e.open(anna, "GET", refused, nil)
	if strings.Contains(before, newPage) || !strings.Contains(before, `href="/console.css"`) {
		t.Fatal(before)
	}
	for setting, want := range map[string][2]bool{
		"": {false, false}, " , ": {false, false}, "id-anna": {true, false}, " id-bob , id-anna": {true, true}, "id-ann": {false, false}, "anna": {false, false}, "everyone": {true, true},
	} {
		e.p.cfg.NewConsole = setting
		for i, who := range []as{anna, bob} {
			resp, text := e.open(who, "GET", refused, nil)
			if got := strings.Contains(text, newPage); got != want[i] || resp.StatusCode != 400 {
				t.Errorf("%q: %d, new: %v", setting, resp.StatusCode, got)
			}
			if !want[i] && who == anna && text != before {
				t.Errorf("%q changes today's page", setting)
			}
		}
	}
}

// fillIn makes an address from a route's pattern.
var fillIn = strings.NewReplacer("{$}", "", "{app}", "todo", "{version}", "1", "{name}", "KEY", "{id}", "id-anna", "{note}", "1")

// onlyNew are the routes that today's console doesn't have.
var onlyNew = regexp.MustCompile(`/(start|go-back|delete|saved|removed|remove|state)$`)

func TestEveryRouteNeedsALogin(t *testing.T) {
	eachConsole(t, func(t *testing.T, e *env) {
		e.publish(anna, "todo")
		_, patterns := e.p.consoleRoutes()
		if len(patterns) < 7 {
			t.Fatal(patterns)
		}
		for _, pattern := range patterns {
			method, path, _ := strings.Cut(fillIn.Replace(pattern), " ")
			for name, h := range map[string]map[string]string{"nobody": {}, "only a name": {"X-Apps-User": "anna"}} {
				if resp, text := e.open(http.DefaultTransport, method, path, h); resp.StatusCode != 401 || strings.Contains(text, "todo") {
					t.Errorf("%s for %s: %d %s", pattern, name, resp.StatusCode, text)
				}
			}
			// Someone who may do nothing here gets no further either.
			want := 403
			if e.p.cfg.NewConsole == "" && (onlyNew.MatchString(pattern) || strings.HasPrefix(path, "/operator")) {
				want = 404 // for them there is no such address
			}
			if resp, _ := e.open(as{id: "id-stranger", name: "stranger"}, method, path, nil); resp.StatusCode != want {
				t.Errorf("%s without a role: %d", pattern, resp.StatusCode)
			}
		}
	})
}

func TestEveryFormStaysHere(t *testing.T) {
	eachConsole(t, func(t *testing.T, e *env) {
		e.publish(anna, "todo")
		_, patterns := e.p.consoleRoutes()
		for _, pattern := range patterns {
			method, path, _ := strings.Cut(fillIn.Replace(pattern), " ")
			if method != "POST" {
				continue
			}
			for _, h := range []map[string]string{{"Sec-Fetch-Site": "same-site"}, {"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "", "Origin": "https://todo.apps.example.com"}} {
				if status, _ := e.browse(anna, method, path, url.Values{}, h); status != 403 {
					t.Errorf("%s from another site: %d", pattern, status)
				}
			}
			if status, _ := e.browse(anna, method, path, url.Values{}, nil); status == 403 {
				t.Errorf("%s from here: %d", pattern, status)
			}
		}
	})
}

func TestHeadersOfPagesAndFiles(t *testing.T) {
	eachConsole(t, func(t *testing.T, e *env) {
		e.publish(anna, "todo")
		for path, page := range map[string]bool{"/": true, "/connect": true, "/apps/todo": true, "/apps/todo/secrets/KEY": true, "/apps/nope": true,
			"/apps/todo/data": false, "/apps/todo/versions/1/source": false, "/console.css": false} {
			resp, _ := e.open(anna, "GET", path, nil)
			h := resp.Header
			if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: %v", path, h)
			}
			if policy := h.Get("Content-Security-Policy"); page && (h.Get("Referrer-Policy") != "same-origin" || !strings.Contains(policy, "default-src 'none'") ||
				!strings.Contains(policy, "frame-ancestors 'none'") || !strings.Contains(policy, "form-action 'self'") || strings.Contains(policy, "unsafe")) {
				t.Errorf("%s: %v", path, h)
			}
		}
		// The new pages' files are the only ones that may be kept, and need no login.
		e.p.cfg.NewConsole = "everyone"
		_, text := e.open(anna, "GET", "/apps/nope", nil)
		_, text, _ = strings.Cut(text, `rel="stylesheet" href="`)
		css, _, _ := strings.Cut(text, `"`)
		resp, _ := e.open(http.DefaultTransport, "GET", css, nil)
		if h := resp.Header; resp.StatusCode != 200 || h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Cache-Control"), "immutable") || h.Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Errorf("%s: %d %v", css, resp.StatusCode, h)
		}
	})
}

func TestNewRefusals(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	// Without a role there is no menu, as its entries would only refuse too.
	resp, text := e.open(as{id: "id-stranger", name: "<b>stranger"}, "GET", "/", nil)
	if resp.StatusCode != 403 || !strings.Contains(text, "haven&#39;t been given access yet") || strings.Contains(text, `class="menu"`) || strings.Contains(text, "<b>stranger") {
		t.Fatal(resp.StatusCode, text)
	}
	resp, text = e.open(anna, "GET", "/apps/nope", nil)
	if resp.StatusCode != 400 || !strings.Contains(text, `class="menu"`) {
		t.Fatal(resp.StatusCode, text)
	}
	e.publish(anna, "todo")
	e.worker.logs = "needs another"
	_, text = e.browse(anna, "POST", "/apps/todo/secrets/KEY", url.Values{"value": {"1"}}, nil)
	if !strings.Contains(text, "The app server says") || !strings.Contains(text, "&lt;b&gt;exited") {
		t.Fatal(text)
	}
}

// A viewer who may not do one thing still finds the rest.
func TestRefusedViewerKeepsTheMenu(t *testing.T) {
	e, _ := enforced(t)
	e.p.cfg.NewConsole = "everyone"
	e.role(bob, access.Viewer)
	resp, text := e.open(bob, "GET", "/apps/todo/secrets/KEY", nil)
	if resp.StatusCode != 403 || !strings.Contains(text, `class="menu"`) || strings.Contains(text, `href="/connect"`) || !strings.Contains(text, "Back to your apps") {
		t.Fatal(resp.StatusCode, text)
	}
}
