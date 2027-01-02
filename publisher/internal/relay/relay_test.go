package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/check"
	"github.com/Tuhis/apps-platform/publisher/internal/home"
)

var nolog = slog.New(slog.DiscardHandler)

// env has a relay that listens at three addresses, as in production.
type env struct {
	t                            *testing.T
	g                            atomic.Pointer[Relay]
	cfg                          Config
	computers, publisher, visits *httptest.Server
	client                       *Client
}

func setup(t *testing.T, cfg Config) *env {
	t.Helper()
	t.Parallel()
	dir := t.TempDir()
	for _, f := range []string{"/relay", "/orders"} {
		if err := os.WriteFile(dir+f, []byte(rand.Text()+rand.Text()+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Domain, cfg.KeyFile = "apps.example.com", dir+"/relay"
	e := &env{t: t}
	serve := func(which func(*Relay) http.Handler) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { which(e.g.Load()).ServeHTTP(rw, r) }))
		t.Cleanup(s.Close)
		return s
	}
	e.computers, e.publisher, e.visits = serve((*Relay).Computers), serve((*Relay).Publisher), serve((*Relay).Visits)
	cfg.Address = e.computers.URL
	e.cfg = cfg
	e.restart()
	e.client = NewClient(e.publisher.URL, cfg.KeyFile, dir+"/orders")
	t.Cleanup(func() { e.g.Load().Close() }) // before the servers, which wait for connections
	return e
}

// restart forgets everything, as a new process would.
func (e *env) restart() {
	if before := e.g.Swap(New(e.cfg, nolog)); before != nil {
		before.Close()
	}
}

func (e *env) tell(t Table) {
	e.t.Helper()
	if err := e.client.Tell(e.t.Context(), t); err != nil {
		e.t.Fatal(err)
	}
}

// computer is one at home. Nothing can connect to it: it listens nowhere.
type computer struct {
	id   string
	key  ed25519.PrivateKey
	stop func()
}

func newID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:16])
}

func (e *env) computer(name string, orders, visits http.Handler) *computer {
	e.t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	c := &computer{id: newID(name), key: key}
	e.run(c, orders, visits)
	return c
}

func (e *env) run(c *computer, orders, visits http.Handler) {
	e.t.Helper()
	public, err := e.client.PublicKey()
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, stop := context.WithCancel(e.t.Context())
	l := &home.Link{Joined: home.Joined{ID: c.id, Relay: e.computers.URL, Publisher: public}, Identity: c.key, Orders: orders, Visits: visits, Log: nolog}
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	c.stop = func() { stop(); <-done }
	e.t.Cleanup(c.stop)
}

func (c *computer) with(apps ...string) Computer {
	open := map[string]bool{}
	for _, a := range apps {
		open[a] = true
	}
	return Computer{Identity: c.key.Public().(ed25519.PublicKey), Apps: open}
}

func (e *env) connected(c *computer) bool { return e.g.Load().Connected(c.id) }

func (e *env) waitFor(what string, ok func() bool) {
	e.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			e.t.Fatal("waited in vain for ", what)
		}
	}
}

func (e *env) visit(app, path string, h ...string) (int, string) {
	e.t.Helper()
	r, _ := http.NewRequestWithContext(e.t.Context(), "GET", e.visits.URL+path, nil)
	r.Host = app + ".apps.example.com"
	for i := 0; i < len(h); i += 2 {
		r.Header.Add(h[i], h[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err.Error()
	}
	return resp.StatusCode, string(b)
}

func says(text string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { io.WriteString(rw, text+" "+r.Host) })
}

var nobody = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { panic("nobody should get here") })

func (e *env) order(c *computer, identity ed25519.PublicKey, body io.Reader) (string, error) {
	ctx, cancel := context.WithTimeout(e.t.Context(), 20*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "PUT", "http://home/v1/apps", body)
	if body != nil {
		r.Header.Set("Expect", "100-continue")
	}
	resp, err := (&http.Client{Transport: e.client.To(c.id, identity)}).Do(r)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func TestOrdersAndVisitsReachAComputer(t *testing.T) {
	e := setup(t, Config{})
	echo := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { io.Copy(rw, r.Body) })
	release := make(chan struct{})
	c := e.computer("attic", echo, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/headers":
			fmt.Fprintf(rw, "%s|%q|%s|%s|%s", r.Host, r.Header["Cookie"], r.Header.Get("X-Apps-User-Id"), r.Header.Get("X-Forwarded-For"), r.Header.Get("X-Forwarded-Proto"))
		case "/slowly":
			io.WriteString(rw, "first\n")
			rw.(http.Flusher).Flush()
			<-release
			io.WriteString(rw, "second\n")
		case "/socket":
			conn, buf, err := http.NewResponseController(rw).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			io.Copy(conn, buf)
		default:
			http.NotFound(rw, r)
		}
	}))
	e.tell(Table{Computers: map[string]Computer{c.id: c.with("recipes")}})
	e.waitFor("the computer", func() bool { return e.connected(c) })

	// A source can be large, and so can a copy of an app's data.
	large := make([]byte, 20<<20)
	rand.Read(large)
	got, err := e.order(c, c.with().Identity, bytes.NewReader(large))
	if err != nil || got != string(large) {
		t.Fatal(len(got), err)
	}

	status, text := e.visit("recipes", "/headers", "X-Apps-User-Id", "u1", "Cookie", "mine=1; apps_at=secret; OauthHMAC-x=secret", "Cookie", "RefreshToken=secret; yours=2", "X-Forwarded-For", "192.0.2.1")
	if status != 200 || text != `recipes.apps.example.com|["mine=1; yours=2"]|u1||https` {
		t.Error(status, text)
	}
	if status, text := e.visit("recipes", "/headers", "Cookie", "apps_at=secret"); status != 200 || !strings.Contains(text, "|[]|") {
		t.Error(status, text)
	}
	if status, _ := e.visit("recipes", "/other"); status != 404 {
		t.Error(status)
	}

	// What an app sends arrives at once.
	r, _ := http.NewRequest("GET", e.visits.URL+"/slowly", nil)
	r.Host = "recipes.apps.example.com"
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewReader(resp.Body)
	if s, err := lines.ReadString('\n'); s != "first\n" {
		t.Fatal(s, err)
	}
	close(release)
	if s, err := lines.ReadString('\n'); s != "second\n" {
		t.Fatal(s, err)
	}

	ws := e.socket("recipes")
	defer ws.Close()
	for _, s := range []string{"hello", "again"} {
		if got := ws.says(s); got != s {
			t.Error(got)
		}
	}
}

// socket is a WebSocket, as far as anything between its two ends knows.
type socket struct {
	net.Conn
	r *bufio.Reader
}

func (e *env) socket(app string) *socket {
	e.t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.visits.URL, "http://"))
	if err != nil {
		e.t.Fatal(err)
	}
	fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s.apps.example.com\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", app)
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != 101 {
		e.t.Fatal(resp, err)
	}
	return &socket{conn, r}
}

func (s *socket) says(text string) string {
	s.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(s, text); err != nil {
		return err.Error()
	}
	b := make([]byte, len(text))
	if _, err := io.ReadFull(s.r, b); err != nil {
		return err.Error()
	}
	return string(b)
}

func (s *socket) ends() bool {
	s.SetDeadline(time.Now().Add(5 * time.Second))
	_, err := s.r.ReadByte()
	var late net.Error
	return err != nil && !(errors.As(err, &late) && late.Timeout())
}

var sockets = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") == "" {
		io.WriteString(rw, "here")
		return
	}
	conn, buf, err := http.NewResponseController(rw).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	io.Copy(conn, buf)
})

// knock tries once, and returns what the relay answers.
func (e *env) knock(c *computer, host string) string { return e.knockAs(c, "", host) }

// knockAs says that it reached the relay as at, and signs for host.
func (e *env) knockAs(c *computer, at, host string) string {
	e.t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.computers.URL, "http://"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	real := strings.TrimPrefix(e.computers.URL, "http://")
	if at == "" {
		at = real
	}
	fmt.Fprintf(conn, "GET /v1/connect/orders HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: apps-home\r\nX-Apps-Computer: %s\r\n\r\n", at, c.id)
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != 101 {
		e.t.Fatal(resp, err)
	}
	if host == "" {
		host = real
	}
	conn.Write(ed25519.Sign(c.key, signed("orders", host, c.id, resp.Header.Get("X-Apps-Nonce"))))
	b := make([]byte, 4)
	if _, err := io.ReadFull(r, b); err != nil {
		return err.Error()
	}
	return string(b)
}

func TestWhoIsLetIn(t *testing.T) {
	e := setup(t, Config{})
	attic := e.computer("attic", nobody, sockets)
	_, other, _ := ed25519.GenerateKey(nil)
	thief := &computer{id: attic.id, key: other}
	stranger := &computer{id: newID("nowhere"), key: other}

	// Nobody, until the publisher has told.
	if got := e.knock(attic, ""); got != "wait" {
		t.Error(got)
	}
	if status, _ := e.visit("recipes", "/"); status != 503 {
		t.Error(status)
	}
	in := Table{Computers: map[string]Computer{attic.id: attic.with("recipes")}}
	e.tell(in)
	e.waitFor("the computer", func() bool { return e.connected(attic) })
	for what, got := range map[string]string{
		"another's key":                       e.knock(thief, ""),
		"an unknown computer":                 e.knock(stranger, ""),
		"a signature meant for somebody else": e.knock(attic, "evil.example.com"),
		"the same, passed on with its host":   e.knockAs(attic, "evil.example.com", "evil.example.com"),
		"a computer without an ID":            e.knock(&computer{key: attic.key}, ""),
	} {
		if got != "gone" {
			t.Error(what, ": ", got)
		}
	}
	// They didn't push the real one out.
	ws := e.socket("recipes")
	defer ws.Close()
	if got := ws.says("hello"); got != "hello" {
		t.Fatal(got)
	}

	// Cut off: at once, with what was open, and after a restart too.
	out := Table{Computers: map[string]Computer{}}
	e.tell(out)
	if e.connected(attic) {
		t.Error("still connected")
	}
	if !ws.ends() {
		t.Error("a visit goes on")
	}
	if got := e.knock(attic, ""); got != "gone" {
		t.Error(got)
	}
	e.restart()
	if got := e.knock(attic, ""); got != "wait" {
		t.Error(got)
	}
	e.tell(out)
	if got := e.knock(attic, ""); got != "gone" {
		t.Error(got)
	}
	if _, err := e.order(attic, attic.with().Identity, nil); err == nil {
		t.Error("it got an order")
	}
	// The same does work for one that is let in.
	e.tell(in)
	if got := e.knock(attic, ""); got != "okay" {
		t.Error(got)
	}
}

func TestOnlyThePublisherTells(t *testing.T) {
	e := setup(t, Config{})
	attic := e.computer("attic", nobody, nobody)
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with()}})
	e.waitFor("the computer", func() bool { return e.connected(attic) })
	for _, key := range []string{"", "Bearer ", "Bearer wrong"} {
		for _, r := range [][2]string{{"PUT", "/v1/table"}, {"GET", "/v1/computers/" + attic.id}} {
			req, _ := http.NewRequest(r[0], e.publisher.URL+r[1], strings.NewReader("{}"))
			if key != "" {
				req.Header.Set("Authorization", key)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 401 {
				t.Error(key, r, resp.StatusCode)
			}
		}
	}
	// And not where computers connect.
	resp, err := http.Get(e.computers.URL + "/v1/computers/" + attic.id)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 || !e.connected(attic) {
		t.Error(resp.StatusCode)
	}
	// A table that makes no sense changes nothing.
	for _, bad := range []Table{
		{Computers: map[string]Computer{"../x": attic.with()}},
		{Computers: map[string]Computer{attic.id: {}}},
		{Computers: map[string]Computer{attic.id: attic.with("recipes"), newID("b"): attic.with("recipes")}},
	} {
		if err := e.client.Tell(t.Context(), bad); err == nil || !e.connected(attic) {
			t.Error(bad, err)
		}
	}
}

// The relay has all that it could use here: the connection to the computer, and
// its own memory.
func TestTheRelayCantGiveOrders(t *testing.T) {
	e := setup(t, Config{})
	var orders atomic.Int32
	count := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { orders.Add(1); io.WriteString(rw, "done") })
	attic, cellar := e.computer("attic", count, nobody), e.computer("cellar", nobody, nobody)
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with(), cellar.id: cellar.with()}})
	e.waitFor("the computers", func() bool { return e.connected(attic) && e.connected(cellar) })
	l := e.g.Load().linkTo("orders", attic.id)

	_, own, _ := ed25519.GenerateKey(nil)
	cert, err := certificate(own)
	if err != nil {
		t.Fatal(err)
	}
	for what, cfg := range map[string]*tls.Config{"without TLS": nil, "without a key": {InsecureSkipVerify: true}, "with a key of its own": {InsecureSkipVerify: true, Certificates: []tls.Certificate{*cert}}} {
		conn, err := l.stream(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		if cfg != nil {
			conn = tls.Client(conn, cfg)
		}
		io.WriteString(conn, "GET /v1/apps HTTP/1.1\r\nHost: home\r\n\r\n")
		b, _ := io.ReadAll(conn)
		conn.Close()
		if orders.Load() != 0 || strings.Contains(string(b), "done") {
			t.Errorf("%s: %q", what, b)
		}
	}
	// It joins the publisher with another computer than it says.
	if _, err := e.order(cellar, attic.with().Identity, nil); err == nil || !strings.Contains(err.Error(), "isn't the computer") {
		t.Error(err)
	}
	// The publisher can.
	if got, err := e.order(attic, attic.with().Identity, nil); got != "done" || orders.Load() != 1 {
		t.Error(got, err)
	}
}

func TestVisitsGoOnlyWhereTheAppIs(t *testing.T) {
	e := setup(t, Config{})
	attic, cellar := e.computer("attic", nobody, sockets), e.computer("cellar", nobody, says("cellar"))
	both := func(a, c Computer) Table {
		return Table{Computers: map[string]Computer{attic.id: a, cellar.id: c}}
	}
	e.tell(both(attic.with("recipes"), cellar.with("todo")))
	e.waitFor("the computers", func() bool { return e.connected(attic) && e.connected(cellar) })
	for app, want := range map[string]string{"recipes": "here", "todo": "cellar todo.apps.example.com"} {
		if status, text := e.visit(app, "/"); status != 200 || text != want {
			t.Error(app, status, text)
		}
	}
	for _, app := range []string{"in-the-cloud", "", "x.recipes", "recipes."} {
		if status, text := e.visit(app, "/"); status != 404 {
			t.Error(app, status, text)
		}
	}

	// Stopped by the operator: also for who is there already, while others stay.
	ws, left := e.socket("recipes"), attic.with("recipes", "second")
	defer ws.Close()
	e.tell(both(left, cellar.with("todo")))
	stays := e.socket("second")
	defer stays.Close()
	if got := ws.says("still"); got != "still" {
		t.Fatal(got)
	}
	left.Apps = map[string]bool{"recipes": false, "second": true}
	e.tell(both(left, cellar.with("todo")))
	if !ws.ends() {
		t.Error("a visit goes on")
	}
	if got := stays.says("hello"); got != "hello" {
		t.Error(got)
	}
	if status, text := e.visit("recipes", "/"); status != 503 || !strings.Contains(text, "has to start it again") {
		t.Error(status, text)
	}

	// The access check learns which are at home.
	s := httptest.NewServer(e.g.Load().Status())
	defer s.Close()
	places := check.NewPlaces(s.URL, nolog)
	if err := places.Ask(t.Context()); err != nil || !places.AtHome("recipes") || !places.AtHome("todo") || places.AtHome("in-the-cloud") {
		t.Error(err)
	}
	e.restart()
	empty := httptest.NewServer(e.g.Load().Status())
	defer empty.Close()
	if err := check.NewPlaces(empty.URL, nolog).Ask(t.Context()); err == nil {
		t.Error("a relay that was told nothing says that there is nothing")
	}
}

func TestAComputerThatIsAway(t *testing.T) {
	e := setup(t, Config{})
	attic := e.computer("attic", nobody, sockets)
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("recipes")}})
	e.waitFor("the computer", func() bool { return e.connected(attic) })
	attic.stop()
	e.waitFor("the relay to notice", func() bool { return !e.connected(attic) })
	status, text := e.visit("recipes", "/", "Sec-Fetch-Mode", "navigate")
	if status != 503 || !strings.Contains(text, "<h1>This app is away</h1>") || !strings.Contains(text, "own computer") {
		t.Error(status, text)
	}
	if status, text := e.visit("recipes", "/"); status != 503 || strings.Contains(text, "<") || !strings.Contains(text, "isn't connected right now") {
		t.Error(status, text)
	}
	began := time.Now()
	if _, err := e.order(attic, attic.with().Identity, nil); err == nil || time.Since(began) > 2*time.Second {
		t.Error(err, time.Since(began))
	}
	e.run(attic, nobody, sockets)
	e.waitFor("the computer to be back", func() bool { status, _ := e.visit("recipes", "/"); return status == 200 })
	// It finds a new relay by itself.
	e.restart()
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("recipes")}})
	e.waitFor("the computer to be back", func() bool { status, _ := e.visit("recipes", "/"); return status == 200 })
}

func TestLimitsHoldForOneComputer(t *testing.T) {
	const speed = 1 << 20
	e := setup(t, Config{Visits: 20, Speed: speed})
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	attic := e.computer("attic", nobody, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/waits":
			<-release
		case "/large":
			rw.Write(make([]byte, 4*speed))
		case "/header":
			rw.Header().Set("X-Large", strings.Repeat("x", 20<<10))
		}
	}))
	cellar := e.computer("cellar", nobody, says("cellar"))
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("busy"), cellar.id: cellar.with("todo")}})
	e.waitFor("the computers", func() bool { return e.connected(attic) && e.connected(cellar) })
	other := func() {
		t.Helper()
		began := time.Now()
		if status, _ := e.visit("todo", "/"); status != 200 || time.Since(began) > time.Second {
			t.Error("the other one was slowed: ", status, time.Since(began))
		}
	}
	if status, _ := e.visit("busy", "/header"); status != 503 {
		t.Error("headers that are too large came through: ", status)
	}

	// Its speed.
	began, slow := time.Now(), make(chan time.Duration)
	go func() {
		e.visit("busy", "/large")
		slow <- time.Since(began)
	}()
	time.Sleep(300 * time.Millisecond)
	other()
	if took := <-slow; took < 3*time.Second {
		t.Error("4 seconds' worth took ", took)
	}

	// How many visits at the same time.
	var waiting sync.WaitGroup
	for range 20 {
		waiting.Go(func() { e.visit("busy", "/waits") })
	}
	e.waitFor("the visits", func() bool { return len(e.g.Load().linkTo("visits", attic.id).visits) == 20 })
	if status, text := e.visit("busy", "/"); status != 503 || !strings.Contains(text, "too many visits") {
		t.Error(status, text)
	}
	other()
	free()
	waiting.Wait()
	if status, _ := e.visit("busy", "/"); status != 200 {
		t.Error("it stays full: ", status)
	}
}

func TestVisitsInARow(t *testing.T) {
	e := setup(t, Config{PerSecond: 0.001, Burst: 3})
	attic, cellar := e.computer("attic", nobody, sockets), e.computer("cellar", nobody, sockets)
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("busy"), cellar.id: cellar.with("todo")}})
	e.waitFor("the computers", func() bool { return e.connected(attic) && e.connected(cellar) })
	for i, want := range []int{200, 200, 200, 503} {
		if status, _ := e.visit("busy", "/"); status != want {
			t.Error(i, status)
		}
	}
	if status, _ := e.visit("todo", "/"); status != 200 {
		t.Error("the other one pays for it: ", status)
	}
}

// A computer is its owner's, who can run another program on it.
func TestAComputerThatDoesntSpeakAsItShould(t *testing.T) {
	e := setup(t, Config{})
	_, key, _ := ed25519.GenerateKey(nil)
	attic := &computer{id: newID("attic"), key: key}
	cellar := e.computer("cellar", nobody, says("cellar"))
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("recipes"), cellar.id: cellar.with("todo")}})
	e.waitFor("the other", func() bool { return e.connected(cellar) })
	for what, after := range map[string]string{
		"nonsense":                   strings.Repeat("nonsense ", 1000),
		"settings, and then nothing": "\x00\x00\x00\x04\x00\x00\x00\x00\x00",
	} {
		host := strings.TrimPrefix(e.computers.URL, "http://")
		conn, err := net.Dial("tcp", host)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(conn, "GET /v1/connect/visits HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: apps-home\r\nX-Apps-Computer: %s\r\n\r\n", host, attic.id)
		r := bufio.NewReader(conn)
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatal(err)
		}
		conn.Write(ed25519.Sign(key, signed("visits", host, attic.id, resp.Header.Get("X-Apps-Nonce"))))
		io.WriteString(conn, after)
		time.Sleep(100 * time.Millisecond)
		began := time.Now()
		if status, _ := e.visit("recipes", "/"); status != 503 || time.Since(began) > openIn+5*time.Second {
			t.Error(what, status, time.Since(began))
		}
		if status, _ := e.visit("todo", "/"); status != 200 {
			t.Error(what, ": the other one is hit: ", status)
		}
		conn.Close()
	}
}

// Visits that nobody reads at the other end fill what the connection may hold.
func TestStalledVisitsHoldUpNothingElse(t *testing.T) {
	e := setup(t, Config{Visits: 40})
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	attic := e.computer("attic", says("order for"), http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" { // and never reads it
			<-release
			return
		}
		if r.URL.Path == "/endless" {
			for b := make([]byte, 64<<10); ; {
				if _, err := rw.Write(b); err != nil {
					return
				}
			}
		}
		io.Copy(rw, strings.NewReader(strings.Repeat("x", 1<<20)))
	}))
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("busy")}})
	e.waitFor("the computer", func() bool { return e.connected(attic) })
	works := func(what string) {
		t.Helper()
		done := make(chan string, 1)
		go func() {
			got, err := e.order(attic, attic.with().Identity, bytes.NewReader(make([]byte, 2<<20)))
			if err != nil {
				got = err.Error()
			}
			status, text := e.visit("busy", "/")
			done <- fmt.Sprint(got, " ", status, " ", len(text))
		}()
		select {
		case got := <-done:
			if got != "order for home 200 1048576" {
				t.Error(what, ": ", got)
			}
		case <-time.After(10 * time.Second):
			t.Error(what, " hold up everything")
		}
	}
	for range 15 {
		conn, err := net.Dial("tcp", strings.TrimPrefix(e.visits.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		go func() { // more than all buffers on the way take
			fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: busy.apps.example.com\r\nContent-Length: 99999999\r\n\r\n")
			for b := make([]byte, 64<<10); ; {
				if _, err := conn.Write(b); err != nil {
					return
				}
			}
		}()
	}
	time.Sleep(time.Second)
	works("uploads that an app doesn't read")
	for range 20 {
		conn, err := net.Dial("tcp", strings.TrimPrefix(e.visits.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprintf(conn, "GET /endless HTTP/1.1\r\nHost: busy.apps.example.com\r\n\r\n")
	}
	time.Sleep(time.Second)
	works("visitors who take nothing")
}

func TestAVisitorWhoWaitsLong(t *testing.T) {
	e := setup(t, Config{Patience: 300 * time.Millisecond})
	attic := e.computer("attic", nobody, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, "first ")
		rw.(http.Flusher).Flush()
		time.Sleep(600 * time.Millisecond)
		if r.URL.Path == "/more" {
			io.WriteString(rw, "second")
		}
	}))
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with("recipes")}})
	e.waitFor("the computer", func() bool { return e.connected(attic) })
	for path, want := range map[string]string{"/": "first ", "/more": "first second"} {
		if status, text := e.visit("recipes", path); status != 200 || text != want {
			t.Error(path, status, text)
		}
	}
	// The proxy uses a connection again much later, also for a page of the relay's own.
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.visits.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	for i, app := range []string{"recipes", "nowhere"} {
		fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s.apps.example.com\r\n\r\n", app)
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatal(i, err)
		}
		io.Copy(io.Discard, resp.Body)
		time.Sleep(600 * time.Millisecond)
	}
	// Here something is sent before the app's answer.
	fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: recipes.apps.example.com\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\nhi")
	for _, want := range []int{100, 200} {
		if resp, err := http.ReadResponse(r, nil); err != nil || resp.StatusCode != want {
			t.Fatal(want, resp, err)
		}
	}
}

func TestMetricsShowWhichConnectionIsAway(t *testing.T) {
	e := setup(t, Config{})
	attic := e.computer("attic", nobody, nobody)
	e.tell(Table{Computers: map[string]Computer{attic.id: attic.with()}})
	e.waitFor("the computer", func() bool { return e.connected(attic) })
	want := func(orders, visits int) {
		t.Helper()
		rw := httptest.NewRecorder()
		e.g.Load().Status().ServeHTTP(rw, httptest.NewRequest("GET", "/metrics", nil))
		for kind, n := range map[string]int{"orders": orders, "visits": visits} {
			if line := fmt.Sprintf("\napps_relay_computers_connected{for=%q} %d\n", kind, n); !strings.Contains(rw.Body.String(), line) {
				t.Error("no ", line, rw.Body)
			}
		}
	}
	want(1, 1)
	g := e.g.Load()
	g.mu.Lock()
	away := g.links[way{forVisits, attic.id}]
	delete(g.links, way{forVisits, attic.id})
	g.mu.Unlock()
	defer away.close()
	want(1, 0)
}
