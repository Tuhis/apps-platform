package registrar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/registrar/keycloaktest"
)

func parse(t *testing.T, s string, out any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), out); err != nil {
		t.Fatal(err, s)
	}
}

type log struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *log) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

const testKey = "test-key-of-the-publisher"

// patient is in place of the limits for an answer, so that a busy machine fails
// no test. Those about a slow login set their own.
const patient = time.Minute

type env struct {
	*Registrar
	url string
	log *log
}

// start runs a registrar against a login.
func start(t *testing.T, login, secretFile string) *env {
	t.Helper()
	e := &env{log: &log{}}
	e.Registrar = New(Config{URL: login, Realm: keycloaktest.Realm, ClientID: keycloaktest.ClientID, SecretFile: secretFile,
		Group: keycloaktest.Group, KeyFile: file(t, testKey+"\n")}, slog.New(slog.NewJSONHandler(e.log, nil)))
	e.tokenIn, e.createIn = patient, patient
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := Server("", e.Handler())
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	e.url = "http://" + l.Addr().String()
	return e
}

func file(t *testing.T, content string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func (e *env) client(t *testing.T) *Client {
	c := NewClient(e.url, file(t, testKey))
	c.in = 3 * patient
	return c
}

func (e *env) metric(t *testing.T, want string) {
	t.Helper()
	rw := httptest.NewRecorder()
	e.Status().ServeHTTP(rw, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(rw.Body.String(), "\n"+want+"\n") {
		t.Errorf("no %q in %s", want, rw.Body)
	}
}

// login is a fake one, for the ways to fail that the real one can't be brought to.
type login struct {
	*httptest.Server
	tokens, users atomic.Int64
}

func fake(t *testing.T, token, users http.HandlerFunc) *login {
	l := &login{}
	if token == nil {
		token = func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, `{"access_token":"test-token"}`) }
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /realms/test/protocol/openid-connect/token", func(rw http.ResponseWriter, r *http.Request) {
		l.tokens.Add(1)
		token(rw, r)
	})
	mux.HandleFunc("POST /admin/realms/test/users", func(rw http.ResponseWriter, r *http.Request) {
		l.users.Add(1)
		users(rw, r)
	})
	l.Server = httptest.NewUnstartedServer(mux)
	l.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	l.Start()
	t.Cleanup(l.Close)
	return l
}

func makes(rw http.ResponseWriter, _ *http.Request) {
	rw.Header().Set("Location", "http://login.invalid/admin/realms/test/users/11111111-2222-3333-4444-555555555555")
	rw.WriteHeader(http.StatusCreated)
}

func TestMakesAnAccountThatSignsInOnce(t *testing.T) {
	t.Parallel()
	s := keycloaktest.New(t)
	e := start(t, s.URL, s.SecretFile)
	c := e.client(t)
	name := keycloaktest.Name()
	id, err := c.Create(t.Context(), name, oneTime)
	if err != nil {
		t.Fatal(err, e.log)
	}
	var u struct {
		Username string
		Enabled  bool
	}
	parse(t, s.Do(t, s.Admin(t), "GET", "/users/"+id, nil).Body, &u)
	if u.Username != name || !u.Enabled {
		t.Errorf("%+v", u)
	}
	if b := s.Do(t, s.Admin(t), "GET", "/users/"+id+"/groups", nil).Body; !strings.Contains(b, `"path":"/joined"`) || strings.Count(b, `"path"`) != 1 {
		t.Error("its groups:", b)
	}

	b := s.Open(t)
	b.Send("username", name, "password", oneTime)
	if b.Back || !b.Asks("password-new") {
		t.Fatal("it doesn't ask for a new password")
	}
	const own = "test-password-of-their-own"
	b.Send("password-new", own, "password-confirm", own)
	if b.Back || !b.Asks("email") {
		t.Fatal("it doesn't ask for an email address")
	}
	b.Send("email", name+"@example.com", "firstName", "Test", "lastName", "Person")
	if !b.Back {
		t.Fatal("not back at the app")
	}
	again := s.Open(t)
	again.Send("username", name, "password", oneTime)
	if again.Back || again.Asks("password-new") || !again.Asks("password") {
		t.Fatal("the one-time password works a second time")
	}
	again.Send("username", name, "password", own)
	if !again.Back {
		t.Fatal("their own password doesn't work")
	}

	// The name is taken now, also when the account is disabled.
	for range 2 {
		if _, err := c.Create(t.Context(), name, oneTime); !errors.Is(err, ErrInUse) {
			t.Error(err)
		}
		s.Do(t, s.Admin(t), "PUT", "/users/"+id, map[string]any{"enabled": false})
	}
	e.metric(t, `apps_registrar_orders_total{result="made"} 1`)
	e.metric(t, `apps_registrar_orders_total{result="refused"} 2`)
	if l := e.log.String(); !strings.Contains(l, name) || strings.Contains(l, oneTime) {
		t.Error(l)
	}
}

func TestTwoWantTheSameName(t *testing.T) {
	t.Parallel()
	s := keycloaktest.New(t)
	e := start(t, s.URL, s.SecretFile)
	c := e.client(t)
	for range 3 {
		name := keycloaktest.Name()
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := c.Create(t.Context(), name, oneTime)
				errs <- err
			}()
		}
		a, b := <-errs, <-errs
		if a != nil {
			a, b = b, a
		}
		if a != nil || !errors.Is(b, ErrInUse) {
			t.Error(a, b, e.log)
		}
	}
}

func TestRefusesAnyOtherOrder(t *testing.T) {
	t.Parallel()
	l := fake(t, nil, makes)
	e := start(t, l.URL, file(t, "test-secret"))
	const good = `{"username":"anna","password":"` + oneTime + `"}`
	send := func(method, path, body string, keys ...string) (int, result) {
		t.Helper()
		r, err := http.NewRequest(method, e.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header["Authorization"] = keys
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var res result
		if method != "HEAD" {
			if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, res
	}
	const key = "Bearer " + testKey
	for _, c := range []struct {
		name, method, path, body string
		keys                     []string
		want                     int
	}{
		{"no key", "POST", path, good, nil, 401},
		{"wrong key", "POST", path, good, []string{key + "x"}, 401},
		{"part of the key", "POST", path, good, []string{key[:len(key)-1]}, 401},
		{"empty key", "POST", path, good, []string{"Bearer "}, 401},
		{"not a bearer key", "POST", path, good, []string{testKey}, 401},
		{"two keys", "POST", path, good, []string{key, key}, 401},
		{"no key elsewhere", "GET", "/", "", nil, 401},
		{"GET", "GET", path, "", []string{key}, 405},
		{"HEAD", "HEAD", path, "", []string{key}, 405},
		{"PUT", "PUT", path, good, []string{key}, 405},
		{"DELETE", "DELETE", path, good, []string{key}, 405},
		{"OPTIONS", "OPTIONS", path, "", []string{key}, 405},
		{"root", "POST", "/", good, []string{key}, 404},
		{"below", "POST", path + "/anna", good, []string{key}, 404},
		{"slash", "POST", path + "/", good, []string{key}, 404},
		{"query", "POST", path + "?a=b", good, []string{key}, 404},
		{"metrics", "GET", "/metrics", "", []string{key}, 404},
		{"nothing", "POST", path, "", []string{key}, 400},
		{"not JSON", "POST", path, "anna", []string{key}, 400},
		{"a list", "POST", path, "[" + good + "]", []string{key}, 400},
		{"null", "POST", path, "null", []string{key}, 400},
		{"two orders", "POST", path, good + good, []string{key}, 400},
		{"another group", "POST", path, good[:len(good)-1] + `,"group":"other"}`, []string{key}, 400},
		{"enabled", "POST", path, good[:len(good)-1] + `,"enabled":true}`, []string{key}, 400},
		{"too long", "POST", path, good + strings.Repeat(" ", 8<<10), []string{key}, 400},
		{"bad name", "POST", path, strings.Replace(good, "anna", "Anna", 1), []string{key}, 400},
		{"reserved name", "POST", path, strings.Replace(good, "anna", "admin", 1), []string{key}, 400},
		{"no password", "POST", path, `{"username":"anna"}`, []string{key}, 400},
		{"password of 19", "POST", path, strings.Replace(good, oneTime, oneTime[:19], 1), []string{key}, 400},
		{"password with a quote", "POST", path, strings.Replace(good, oneTime, oneTime+`\"`, 1), []string{key}, 400},
	} {
		status, res := send(c.method, c.path, c.body, c.keys...)
		if status != c.want || c.method != "HEAD" && res.Result != refused {
			t.Errorf("%s: %d %+v", c.name, status, res)
		}
	}
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "OPTIONS * HTTP/1.1\r\nHost: a\r\n\r\n")
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != 401 {
		t.Error(resp, err)
	}
	if n := l.users.Load() + l.tokens.Load(); n != 0 {
		t.Errorf("the login was asked %d times", n)
	}
	// The same order, as it should be. 20 characters are enough.
	if status, res := send("POST", path, strings.Replace(good, oneTime, oneTime[:20], 1), key); status != 201 || res.Result != made || res.ID == "" {
		t.Error(status, res)
	}

	// A key that is empty or away lets nobody in, and a new one counts at once.
	for _, content := range []string{"", "\n"} {
		os.WriteFile(e.cfg.KeyFile, []byte(content), 0o600)
		for _, k := range []string{"Bearer ", key} {
			if status, res := send("POST", path, good, k); status != 500 || res.Result != failed {
				t.Error(status, res)
			}
		}
	}
	os.WriteFile(e.cfg.KeyFile, []byte("test-key-2"), 0o600)
	if status, _ := send("POST", path, good, key); status != 401 {
		t.Error("the old key:", status)
	}
	if status, _ := send("POST", path, good, "Bearer test-key-2"); status != 201 {
		t.Error("the new key:", status)
	}
	if strings.Contains(e.log.String(), oneTime[:19]) {
		t.Error(e.log)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	for _, n := range []string{"anna", "ben-2", "c_d", "bob", "a" + strings.Repeat("b", 29), "administrata", "ioiona-b"} {
		if err := CheckName(n); err != nil {
			t.Error(n, err)
		}
	}
	for _, n := range []string{"", "ab", "a" + strings.Repeat("b", 30), "Anna", "1anna", "-anna", "_anna", "an na", "anna\n", "änna", "anna@example.com", "a/b", "a.b",
		"abcdef01-2345-6789-abcd-ef0123456789", "abcdef0123456789abcdef0123456789", "admin", "admin-1", "a_d_m_i_n", "root", "operator", "service-account-x", "ioio-admin", "support-team", "anna_support", "x-admin2-y"} {
		if CheckName(n) == nil {
			t.Error(n)
		}
	}
}

func TestAHundredInADay(t *testing.T) {
	t.Parallel()
	status := atomic.Int64{}
	status.Store(409)
	goOn := make(chan struct{})
	l := fake(t, nil, func(rw http.ResponseWriter, r *http.Request) {
		if n := int(status.Load()); n != 201 {
			rw.WriteHeader(n)
			return
		}
		select {
		case <-goOn:
		case <-time.After(15 * time.Second): // the limit let too many through
		}
		makes(rw, r)
	})
	e := start(t, l.URL, file(t, "test-secret"))
	now := atomic.Pointer[time.Time]{}
	begin := time.Now()
	now.Store(&begin)
	e.now = func() time.Time { return *now.Load() }
	c := e.client(t)
	// What makes no account doesn't count.
	for range 3 {
		if _, err := c.Create(t.Context(), "anna", oneTime); !errors.Is(err, ErrInUse) {
			t.Fatal(err)
		}
	}
	status.Store(403)
	if _, err := c.Create(t.Context(), "anna", oneTime); !errors.Is(err, ErrNotMade) {
		t.Fatal(err)
	}
	// What may have made one does.
	status.Store(500)
	if _, err := c.Create(t.Context(), "anna", oneTime); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	status.Store(201)
	l.users.Store(0)
	// All at once: no more than 99 get through, and the others are refused while
	// the login still works on those.
	var ok, no atomic.Int64
	var wg sync.WaitGroup
	for range 110 {
		wg.Go(func() {
			switch _, err := c.Create(t.Context(), "anna", oneTime); {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrNotMade) && strings.Contains(err.Error(), "in a day"):
				if no.Add(1) == 11 {
					close(goOn)
				}
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 99 || no.Load() != 11 || l.users.Load() != 99 {
		t.Fatal(ok.Load(), no.Load(), l.users.Load())
	}
	for _, step := range []struct {
		after time.Duration
		want  error
	}{{day - time.Second, ErrNotMade}, {day, nil}} {
		at := begin.Add(step.after)
		now.Store(&at)
		if _, err := c.Create(t.Context(), "anna", oneTime); !errors.Is(err, step.want) {
			t.Error(step.after, err)
		}
	}
}

// Whatever the login does, the publisher learns whether an account may be there,
// nothing is tried twice, and neither the password nor the secret is in a log.
func TestWhenTheLoginFails(t *testing.T) {
	t.Parallel()
	const secret = "test-secret-of-the-client"
	raw := func(answer func(asked string) string) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			conn, _, err := rw.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			io.WriteString(conn, answer(string(b)))
		}
	}
	says := func(status int) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			rw.Header().Set("Location", "/x?"+strings.NewReplacer("\n", "", `"`, "").Replace(string(b)))
			rw.WriteHeader(status)
			rw.Write(b) // the password, or the secret
		}
	}
	slow := func(rw http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // or the end of the connection isn't noticed
		<-r.Context().Done()
	}
	var followed atomic.Int64
	elsewhere := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		followed.Add(1)
		makes(rw, r)
	}))
	t.Cleanup(elsewhere.Close)
	redirect := func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, elsewhere.URL, http.StatusTemporaryRedirect) // the one that sends the body again
	}
	cut := raw(func(string) string { return "" })
	garbage := raw(func(asked string) string { return asked })
	badHeader := raw(func(asked string) string { return "HTTP/1.1 201 Created\r\n" + asked + "\r\n\r\n" })
	for name, c := range map[string]struct {
		token, users http.HandlerFunc
		want         error
	}{
		"token refused":         {says(401), makes, ErrNotMade},
		"token error":           {says(500), makes, ErrNotMade},
		"no token":              {says(200), makes, ErrNotMade},
		"token cut off":         {cut, makes, ErrNotMade},
		"token garbage":         {garbage, makes, ErrNotMade},
		"token slow":            {slow, makes, ErrNotMade},
		"bad request":           {nil, says(400), ErrNotMade},
		"no permission":         {nil, says(403), ErrNotMade},
		"redirect":              {nil, redirect, ErrNotMade},
		"token redirect":        {redirect, makes, ErrNotMade},
		"in use":                {nil, says(409), ErrInUse},
		"error":                 {nil, says(500), ErrUnknown},
		"error of a proxy":      {nil, says(502), ErrUnknown},
		"cut off":               {nil, cut, ErrUnknown},
		"garbage":               {nil, garbage, ErrUnknown},
		"garbage in the header": {nil, badHeader, ErrUnknown},
		"slow":                  {nil, slow, ErrUnknown},
		"made without an ID":    {nil, says(201), ErrUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := fake(t, c.token, c.users)
			e := start(t, l.URL, file(t, secret))
			if name == "slow" {
				e.createIn = 200 * time.Millisecond
			} else if name == "token slow" {
				e.tokenIn = 200 * time.Millisecond
			}
			_, err := e.client(t).Create(t.Context(), "anna", oneTime)
			if !errors.Is(err, c.want) {
				t.Error(err)
			}
			if followed.Load() != 0 {
				t.Error("it followed the redirect")
			}
			if name == "bad request" && !strings.Contains(e.log.String(), "password policy") {
				t.Error("no hint:", e.log)
			}
			users := int64(1)
			if c.token != nil {
				users = 0
			}
			if l.tokens.Load() != 1 || l.users.Load() != users {
				t.Errorf("%d tokens, %d accounts asked for", l.tokens.Load(), l.users.Load())
			}
			for _, s := range []string{e.log.String(), err.Error()} {
				if strings.Contains(s, oneTime) || strings.Contains(s, secret) {
					t.Error("it says:", s)
				}
			}
			if !strings.Contains(e.log.String(), `"name":"anna"`) {
				t.Error("the log doesn't say whose:", e.log)
			}
			e.metric(t, `apps_registrar_orders_total{result="`+map[error]string{ErrNotMade: failed, ErrInUse: refused, ErrUnknown: unknown}[c.want]+`"} 1`)
		})
	}
	t.Run("away", func(t *testing.T) {
		t.Parallel()
		e := start(t, "http://127.0.0.1:1", file(t, secret))
		if _, err := e.client(t).Create(t.Context(), "anna", oneTime); !errors.Is(err, ErrNotMade) {
			t.Error(err)
		}
	})
}

func TestAnAccountIsMadeAlsoIfNobodyWaits(t *testing.T) {
	t.Parallel()
	arrived, goOn := make(chan struct{}), make(chan struct{})
	l := fake(t, nil, func(rw http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(arrived)
		<-goOn
		makes(rw, r)
	})
	e := start(t, l.URL, file(t, "test-secret"))
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-arrived
		cancel()
	}()
	if _, err := e.client(t).Create(ctx, "anna", oneTime); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
	time.Sleep(500 * time.Millisecond) // until the registrar can have noticed
	close(goOn)
	for end := time.Now().Add(10 * time.Second); e.Registrar.made.Load() != 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not made", e.log)
		}
	}
}

// Each waits longer than what it waits for, so that the answer that says what
// happened gets through.
func TestLimitsInProduction(t *testing.T) {
	g, c := New(Config{}, nil), NewClient("", "")
	if all := g.tokenIn + g.createIn; g.tokenIn != 3*time.Second || g.createIn != 5*time.Second || c.in <= all || Server("", nil).WriteTimeout <= all {
		t.Error(g.tokenIn, g.createIn, c.in)
	}
}

func TestTheClientKnowsWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	key := file(t, testKey)
	for name, c := range map[string]struct {
		h    http.HandlerFunc
		want error
	}{
		"a proxy's error":        {func(rw http.ResponseWriter, _ *http.Request) { http.Error(rw, "no upstream", 503) }, ErrUnknown},
		"cut off":                {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, ErrUnknown},
		"nothing in it":          {func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, "{}") }, ErrUnknown},
		"made without an ID":     {func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, `{"result":"made"}`) }, ErrUnknown},
		"in use, whatever else":  {func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, `{"result":"in use","id":"x"}`) }, ErrInUse},
		"refused":                {func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, `{"result":"refused"}`) }, ErrNotMade},
		"made, whatever it says": {func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, `{"result":"made","id":"x"}`) }, nil},
	} {
		var asked atomic.Int64
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			c.h(rw, r)
		}))
		s.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
		s.Start()
		id, err := NewClient(s.URL, key).Create(t.Context(), "anna", oneTime)
		s.Close()
		if !errors.Is(err, c.want) || (err == nil) != (id == "x") || asked.Load() != 1 {
			t.Error(name, id, err, asked.Load())
		}
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []struct {
		ctx      context.Context
		url, key string
	}{{t.Context(), "http://127.0.0.1:1", key}, {t.Context(), "http://127.0.0.1:1", key + "-missing"}, {gone, "http://127.0.0.1:1", key}} {
		if _, err := NewClient(c.url, c.key).Create(c.ctx, "anna", oneTime); !errors.Is(err, ErrNotMade) {
			t.Error(err)
		}
	}
	// Its key is wrong.
	e := start(t, "http://127.0.0.1:1", key)
	if _, err := NewClient(e.url, file(t, "test-other-key")).Create(t.Context(), "anna", oneTime); !errors.Is(err, ErrNotMade) || !strings.Contains(err.Error(), "wrong key") {
		t.Error(err)
	}
}

func TestReadyWhenTheLoginGivesAToken(t *testing.T) {
	t.Parallel()
	s := keycloaktest.New(t)
	ready := func(e *env) int {
		rw := httptest.NewRecorder()
		e.Status().ServeHTTP(rw, httptest.NewRequest("GET", "/ready", nil))
		return rw.Code
	}
	wrong := start(t, s.URL, file(t, "test-wrong-secret"))
	right := start(t, s.URL, s.SecretFile)
	go wrong.Run(t.Context())
	go right.Run(t.Context())
	for end := time.Now().Add(10 * time.Second); ready(right) != 200 || !strings.Contains(wrong.log.String(), "gives no token"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(right.log, wrong.log)
		}
	}
	right.metric(t, "apps_registrar_login_up 1")
	wrong.metric(t, "apps_registrar_login_up 0")
	if ready(wrong) != 503 {
		t.Error("ready with a wrong secret")
	}
	os.WriteFile(right.cfg.KeyFile, nil, 0o600)
	if ready(right) != 503 {
		t.Error("ready without a key")
	}
}
