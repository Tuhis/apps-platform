package publisher

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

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

// fillIn makes an address from a route's pattern.
var fillIn = strings.NewReplacer("{$}", "", "{app}", "todo", "{version}", "1", "{name}", "KEY", "{id}", "id-anna", "{note}", "1", "{alarm}", "1", "{what}", "give", "{who}", "id-bob", "{key}", "0123456789abcdef", "{link}", "1")

func TestEveryRouteNeedsALogin(t *testing.T) {
	e := setup(t)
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
		if resp, _ := e.open(as{id: "id-stranger", name: "stranger"}, method, path, nil); resp.StatusCode != 403 {
			t.Errorf("%s without a role: %d", pattern, resp.StatusCode)
		}
	}
}

func TestEveryFormStaysHere(t *testing.T) {
	e := setup(t)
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
}

func TestHeadersOfPagesAndFiles(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	for path, page := range map[string]bool{"/": true, "/connect": true, "/apps/todo": true, "/apps/todo/secrets/KEY": true, "/apps/nope": true,
		"/apps/todo/data": false, "/apps/todo/versions/1/source": false} {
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
	// The pages' files are the only ones that may be kept, and need no login.
	_, text := e.open(anna, "GET", "/apps/nope", nil)
	_, text, _ = strings.Cut(text, `rel="stylesheet" href="`)
	css, _, _ := strings.Cut(text, `"`)
	resp, _ := e.open(http.DefaultTransport, "GET", css, nil)
	if h := resp.Header; resp.StatusCode != 200 || h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Cache-Control"), "immutable") || h.Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Errorf("%s: %d %v", css, resp.StatusCode, h)
	}
}

func TestRefusalsAsPages(t *testing.T) {
	e := setup(t)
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
	e.role(bob, access.Viewer)
	resp, text := e.open(bob, "GET", "/apps/todo/secrets/KEY", nil)
	if resp.StatusCode != 403 || !strings.Contains(text, `class="menu"`) || strings.Contains(text, `href="/connect"`) || !strings.Contains(text, "Back to your apps") {
		t.Fatal(resp.StatusCode, text)
	}
}
