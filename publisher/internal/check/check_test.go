package check

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

func serve(t *testing.T, c *access.Client) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := Server("", Handler(c, nil, "apps.example.com", "https://console.example.com", slog.New(slog.DiscardHandler)))
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	return "http://" + l.Addr().String()
}

type got struct {
	status int
	kind   string
	body   string
	took   time.Duration
}

func ask(t *testing.T, url, method, path string, ids []string, h ...string) got {
	t.Helper()
	r, err := http.NewRequest(method, url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "todo.apps.example.com"
	if len(h) > 0 && h[0] == "Host" {
		r.Host, h = h[1], h[2:]
	}
	r.Header["X-Apps-User-Id"] = ids
	for i := 0; i < len(h); i += 2 {
		r.Header.Set(h[i], h[i+1])
	}
	start := time.Now()
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return got{resp.StatusCode, resp.Header.Get("Content-Type"), string(b), time.Since(start)}
}

// grant sets who can open an app that OpenFGA doesn't know yet.
func grant(t *testing.T, c *access.Client, app string, grants ...access.Grant) {
	t.Helper()
	if err := c.ChangeApp(t.Context(), app, &access.AppAccess{Revision: -1}, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.ChangeApp(t.Context(), app, &access.AppAccess{}, 1, grants, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWhoMayOpenApps(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	c.SetRole(t.Context(), "id-anna", access.Creator)
	c.SetRole(t.Context(), "id-bob", access.Viewer)
	grant(t, c, "todo", access.Everyone)
	url := serve(t, c)
	// Whatever the request is, also if a ServeMux would answer it by itself.
	for _, req := range [][2]string{{"GET", "/"}, {"POST", "/a?b=c"}, {"GET", "//a/../b"}, {"GET", "/metrics"}, {"GET", "/ready"}, {"OPTIONS", "/"}, {"PROPFIND", "/x"}, {"DELETE", "/a%2fb"}} {
		for id, want := range map[string]int{"id-anna": 200, "id-bob": 200, "id-carl": 403} {
			if g := ask(t, url, req[0], req[1], []string{id}); g.status != want || (want == 403 && !strings.Contains(g.body, "haven't been given access")) {
				t.Errorf("%s %s as %s: %+v", req[0], req[1], id, g)
			}
		}
	}
	if g := ask(t, url, "HEAD", "/", []string{"id-carl"}); g.status != 403 {
		t.Error(g)
	}

	for name, ids := range map[string][]string{"none": nil, "empty": {""}, "two": {"id-anna", "id-bob"}, "twice": {"id-anna", "id-anna"}, "a list": {"id-anna,id-bob"}, "everyone": {"*"}, "malformed": {"user:id-anna"}, "long": {strings.Repeat("a", 65)}} {
		if g := ask(t, url, "GET", "/", ids); g.status != 403 || !strings.Contains(g.body, "can't be checked") {
			t.Errorf("%s: %+v", name, g)
		}
	}

	// A changed role counts at once, on another copy too.
	other := serve(t, access.New(s.Other(t).Config, slog.New(slog.DiscardHandler)))
	for _, step := range []struct {
		role access.Role
		want int
	}{{access.None, 403}, {access.Viewer, 200}, {access.None, 403}} {
		c.SetRole(t.Context(), "id-bob", step.role)
		for _, u := range []string{url, other} {
			if g := ask(t, u, "GET", "/", []string{"id-bob"}); g.status != step.want {
				t.Fatal(step, g)
			}
		}
	}
}

// The table in docs/02-app-access.md, "The access check".
func TestWhoMayOpenAnApp(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	for id, role := range map[string]access.Role{"id-anna": access.Creator, "id-bob": access.Viewer, "id-carl": access.Viewer, "id-erin": access.Creator} {
		c.SetRole(t.Context(), id, role)
	}
	grant(t, c, "todo", access.Owner("id-anna"), access.Guest("id-bob"), access.Guest("id-dave")) // dave has no role
	grant(t, c, "open", access.Owner("id-anna"), access.Everyone)
	grant(t, c, "gone")
	url := serve(t, c)
	const none, notYours = "haven't been given access", "You can't open this"
	for app, all := range map[string]map[string]string{
		"todo":  {"id-anna": "", "id-bob": "", "id-carl": notYours, "id-erin": notYours, "id-dave": none},
		"open":  {"id-anna": "", "id-bob": "", "id-carl": "", "id-erin": "", "id-dave": none},
		"gone":  {"id-anna": notYours, "id-carl": notYours, "id-dave": none},
		"never": {"id-anna": notYours, "id-carl": notYours, "id-dave": none},
	} {
		for id, want := range all {
			g := ask(t, url, "GET", "/", []string{id}, "Host", app+".apps.example.com", "Sec-Fetch-Mode", "navigate")
			if want == "" && g.status != 200 || want != "" && (g.status != 403 || !strings.Contains(html.UnescapeString(g.body), want)) {
				t.Errorf("%s, %s: %+v", app, id, g)
			}
		}
	}
	page := ask(t, url, "GET", "/", []string{"id-carl"}, "Sec-Fetch-Mode", "navigate")
	if !strings.Contains(page.body, `<a href="https://console.example.com">open the console</a>`) || strings.Contains(page.body, "todo") {
		t.Fatal(page.body)
	}
	if g := ask(t, url, "GET", "/", []string{"id-carl"}); strings.Contains(g.body, "<") || !strings.Contains(g.body, "https://console.example.com\n") {
		t.Fatal(g.body)
	}
}

// Whoever may not open an app can't tell whether there is one.
func TestARefusalDoesntSayWhetherThereIsAnApp(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	c.SetRole(t.Context(), "id-carl", access.Viewer)
	grant(t, c, "todo", access.Owner("id-anna"))
	url := serve(t, c)
	raw := func(method, host, mode string) string {
		conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprintf(conn, "%s / HTTP/1.1\r\nHost: %s\r\nX-Apps-User-Id: id-carl\r\nSec-Fetch-Mode: %s\r\nConnection: close\r\n\r\n", method, host, mode)
		b, _ := io.ReadAll(conn)
		return regexp.MustCompile(`Date: [^\r]*`).ReplaceAllString(string(b), "")
	}
	for _, method := range []string{"GET", "POST", "HEAD"} {
		for _, mode := range []string{"navigate", "cors", "websocket"} {
			there := raw(method, "todo.apps.example.com", mode)
			if !strings.HasPrefix(there, "HTTP/1.1 403") {
				t.Fatal(there)
			}
			for _, host := range []string{"never.apps.example.com", "x.example.org", "a.todo.apps.example.com"} {
				if got := raw(method, host, mode); got != there {
					t.Errorf("%s %s %s:\n%s\n%s", method, host, mode, got, there)
				}
			}
		}
	}
}

func TestHosts(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	c.SetRole(t.Context(), "id-anna", access.Creator)
	grant(t, c, "todo", access.Owner("id-anna"))
	url := serve(t, c)
	for host, want := range map[string]int{
		"todo.apps.example.com": 200, "TODO.Apps.Example.com": 200, "todo.apps.example.com:443": 200, "todo.apps.example.com:": 200,
		"todo.example.com": 403, "todo.apps.example.org": 403, "apps.example.com": 403, "todoapps.example.com": 403, ".apps.example.com": 403,
		"a.todo.apps.example.com": 403, "todo.todo.apps.example.com": 403, "todo.apps.example.com.": 403, "todo..apps.example.com": 403,
		"todo.apps.example.com:80:80": 403, "todo.apps.example.com:x": 403, "todo.apps.example.com.evil.example": 403, "127.0.0.1": 403, "[::1]:80": 403,
		"to.do.apps.example.com": 403, "xn--todo.apps.example.com": 403,
	} {
		if g := ask(t, url, "GET", "/", []string{"id-anna"}, "Host", host); g.status != want {
			t.Errorf("%s: %+v", host, g)
		}
	}
	for name, text := range map[string]string{
		"no host":   "GET / HTTP/1.0\r\nX-Apps-User-Id: id-anna\r\n\r\n",
		"empty":     "GET / HTTP/1.1\r\nHost: \r\nX-Apps-User-Id: id-anna\r\n\r\n",
		"two hosts": "GET / HTTP/1.1\r\nHost: todo.apps.example.com\r\nHost: todo.apps.example.com\r\nX-Apps-User-Id: id-anna\r\n\r\n",
	} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		io.WriteString(conn, text)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || resp.StatusCode < 400 {
			t.Errorf("%s: %v %v", name, resp, err)
		}
	}
}

// broken gives no answer about apps, or about this app.
type broken struct{ apps, this bool }

func (b broken) MayOpen(context.Context, string, string) (bool, bool, error) {
	return b.apps, b.this, errors.New("no answer")
}

func TestAnErrorIsNeverAYes(t *testing.T) {
	t.Parallel()
	for _, b := range []broken{{}, {true, false}, {true, true}} {
		rw := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "http://todo.apps.example.com/", nil)
		r.Header.Set("X-Apps-User-Id", "id-anna")
		Handler(b, nil, "apps.example.com", "https://console.example.com", slog.New(slog.DiscardHandler)).ServeHTTP(rw, r)
		if rw.Code != 403 || !strings.Contains(rw.Body.String(), "can't be checked") {
			t.Error(b, rw.Code, rw.Body)
		}
	}
}

func TestOptionsForTheWholeServer(t *testing.T) {
	t.Parallel()
	conn, err := net.Dial("tcp", strings.TrimPrefix(serve(t, accesstest.New(t).Client(t)), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "OPTIONS * HTTP/1.1\r\nHost: a\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != 403 {
		t.Fatal(resp, err)
	}
}

func TestRefusalsAreForWhoeverAsked(t *testing.T) {
	t.Parallel()
	url := serve(t, accesstest.New(t).Client(t))
	page := ask(t, url, "GET", "/", []string{"id-carl"}, "Sec-Fetch-Mode", "navigate")
	if page.status != 403 || page.kind != "text/html; charset=utf-8" || !strings.Contains(page.body, "<h1>No access yet</h1>") || strings.Contains(page.body, "<script") || strings.Contains(page.body, "todo") {
		t.Fatalf("%+v", page)
	}
	for _, mode := range []string{"cors", "websocket", ""} {
		if g := ask(t, url, "GET", "/", []string{"id-carl"}, "Sec-Fetch-Mode", mode); g.kind != "text/plain; charset=utf-8" || strings.Contains(g.body, "<") {
			t.Fatalf("%s: %+v", mode, g)
		}
	}
	if page := ask(t, url, "GET", "/", nil, "Sec-Fetch-Mode", "navigate"); !strings.Contains(page.body, "<h1>Try again later</h1>") {
		t.Fatalf("%+v", page)
	}
}

func TestNoAnswerIsARefusal(t *testing.T) {
	t.Parallel()
	for _, how := range accesstest.Failures {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := accesstest.New(t)
			c := s.Client(t)
			c.SetRole(t.Context(), "id-anna", access.Creator)
			grant(t, c, "todo", access.Owner("id-anna"))
			url := serve(t, c)
			if g := ask(t, url, "GET", "/", []string{"id-anna"}); g.status != 200 {
				t.Fatal(g)
			}
			s.Fail(how)
			if g := ask(t, url, "GET", "/", []string{"id-anna"}); g.status != 403 || !strings.Contains(g.body, "can't be checked") || g.took > 3*time.Second {
				t.Fatalf("%+v", g)
			}
			s.Fail("")
			if g := ask(t, url, "GET", "/", []string{"id-anna"}); g.status != 200 {
				t.Fatal(g)
			}
		})
	}
}

func TestBecomesReadyByItself(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	s.Client(t)
	s.Fail("stopped")
	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	go c.Run(t.Context())
	status := httptest.NewServer(Status(c))
	defer status.Close()
	get := func(path string) (int, string) {
		resp, err := http.Get(status.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	time.Sleep(50 * time.Millisecond)
	if n, _ := get("/ready"); n != 503 {
		t.Fatal(n)
	}
	if n, _ := get("/alive"); n != 200 {
		t.Fatal(n)
	}
	url := serve(t, c)
	if g := ask(t, url, "GET", "/", []string{"id-carl"}); g.status != 403 {
		t.Fatal(g)
	}
	s.Fail("")
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if n, _ := get("/ready"); n == 200 {
			break
		} else if time.Now().After(end) {
			t.Fatal("not ready")
		}
	}
	ask(t, url, "GET", "/", []string{"id-carl"})
	_, m := get("/metrics")
	for _, want := range []string{`apps_access_check_questions_total{answer="refused"} 1`, `{answer="failed"} 1`, `{answer="allowed"} 0`, "apps_access_check_openfga_up 1"} {
		if !strings.Contains(m, want) {
			t.Errorf("no %q in %s", want, m)
		}
	}
}
