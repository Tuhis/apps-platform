package publisher

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

// vouchingRegistrar is the real one, which vouches without asking the login what is
// in use: this says it instead. Its own tests have the real login, and so has
// TestJoiningInABrowser.
type vouchingRegistrar struct {
	t *testing.T
	sync.Mutex
	cfg    registrar.Config
	log    *slog.Logger
	g      *registrar.Registrar
	answer string // to the order for a vouch, instead of the truth
	away   bool
}

func (f *vouchingRegistrar) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	f.Lock()
	g, answer, away := f.g, f.answer, f.away
	f.Unlock()
	switch {
	case away:
		rw.WriteHeader(502)
	case answer != "" && r.URL.Path == "/vouches":
		io.WriteString(rw, answer)
	default:
		g.Handler().ServeHTTP(rw, r)
	}
}

func (f *vouchingRegistrar) set(answer string, away bool) {
	f.Lock()
	defer f.Unlock()
	f.answer, f.away = answer, away
}

// anew is a restart, which forgets everybody.
func (f *vouchingRegistrar) anew() {
	f.Lock()
	defer f.Unlock()
	f.g = registrar.New(f.cfg, f.log)
}

// redeem is what the login does with a code.
func (f *vouchingRegistrar) redeem(code string) bool {
	f.t.Helper()
	rw := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/token", strings.NewReader(url.Values{"client_id": {"login"}, "client_secret": {strings.Repeat("s", 40)}, "grant_type": {"authorization_code"}, "code": {code}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	f.g.LoginHandler().ServeHTTP(rw, r)
	return rw.Code == 200
}

// vouching is invitingCreators with the setting for vouching.
func vouching(t *testing.T) (*env, *vouchingRegistrar) {
	t.Helper()
	e, _, _ := invitingCreators(t)
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &vouchingRegistrar{t: t, log: slog.New(slog.NewJSONHandler(e.logged, nil)),
		cfg: registrar.Config{KeyFile: e.cfg.RegistrarKeyFile, VouchKeyFile: filepath.Join(dir, "sign"), VouchSecretFile: filepath.Join(dir, "secret"), VouchIssuer: e.cfg.PublicURL}}
	for file, b := range map[string][]byte{f.cfg.VouchKeyFile: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), f.cfg.VouchSecretFile: []byte(strings.Repeat("s", 40))} {
		if err := os.WriteFile(file, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.anew()
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	e.cfg.RegistrarURL, e.cfg.JoinClient, e.cfg.JoinProvider = s.URL, "join", "invite"
	e.start()
	return e, f
}

// newcomer is somebody new, with a browser that keeps cookies.
type newcomer struct {
	e       *env
	f       *vouchingRegistrar
	cookies map[string]string
	form    string // the newest page's
	login   *url.URL
}

func (e *env) newcomer(f *vouchingRegistrar) *newcomer {
	return &newcomer{e: e, f: f, cookies: map[string]string{}}
}

func (n *newcomer) send(who as, method, path string, form url.Values) (*http.Response, string) {
	n.e.t.Helper()
	r, _ := http.NewRequest(method, n.e.url+path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for name, v := range n.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	resp, err := (&http.Client{Transport: who, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		n.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite == http.SameSiteNoneMode {
			n.e.t.Error("a bad cookie:", c)
		}
		if n.cookies[c.Name] = c.Value; c.MaxAge < 0 {
			delete(n.cookies, c.Name)
		}
	}
	if m := formIn.FindStringSubmatch(string(b)); m != nil {
		n.form = m[1]
	}
	return resp, string(b)
}

func newPerson(name string) url.Values {
	return url.Values{"username": {name}, "email": {name + "@example.com"}, "first": {"Zoë"}, "last": {"O'Hara-Åberg"}}
}

// fills sends the form that the newest page gave.
func (n *newcomer) fills(link string, p url.Values) (*http.Response, string) {
	n.e.t.Helper()
	p.Set("form", n.form)
	resp, text := n.send(as{}, "POST", link+"/new", p)
	if to, ok := strings.CutPrefix(resp.Header.Get("Refresh"), "0; url="); ok {
		u, err := url.Parse(to)
		if err != nil || !strings.Contains(text, `href="`+html.EscapeString(to)+`"`) {
			n.e.t.Fatal(to, err, text)
		}
		n.login = u
	}
	return resp, text
}

// begins gets somebody from the link to the login.
func (n *newcomer) begins(link, name string) {
	n.e.t.Helper()
	n.send(as{}, "GET", link, nil)
	if resp, text := n.send(as{}, "GET", link+"/new", nil); resp.StatusCode != 200 {
		n.e.t.Fatal(resp.StatusCode, text)
	}
	if resp, text := n.fills(link, newPerson(name)); resp.StatusCode != 200 || n.login == nil {
		n.e.t.Fatal(resp.StatusCode, text)
	}
}

// code is what the login gets when it sends the browser for one.
func (n *newcomer) code() (string, *http.Response, string) {
	n.e.t.Helper()
	resp, text := n.send(as{}, "GET", "/join/vouch?"+url.Values{"client_id": {"login"}, "state": {"the/login+s=state"}, "nonce": {"the-logins-nonce"}, "redirect_uri": {"https://evil.example.org/"}, "response_type": {"code"}}.Encode(), nil)
	to := resp.Header.Get("Location")
	u, _ := url.Parse(to)
	if resp.StatusCode != 303 {
		return "", resp, text
	}
	if q := u.Query(); !strings.HasPrefix(to, n.e.cfg.Issuer+"/broker/invite/endpoint?") || q.Get("state") != "the/login+s=state" || len(q) != 2 {
		n.e.t.Fatal(to)
	}
	return u.Query().Get("code"), resp, text
}

// chooses stands for the login, up to the password.
func (n *newcomer) chooses() {
	n.e.t.Helper()
	code, resp, text := n.code()
	if !n.f.redeem(code) {
		n.e.t.Fatal(resp.StatusCode, text)
	}
}

func (n *newcomer) returns(who as) (*http.Response, string) {
	n.e.t.Helper()
	return n.send(who, "GET", "/joining/new?code=x&state="+n.login.Query().Get("state"), nil)
}

func zoe(name string) as { return as{"id-" + name, name} }

func (n *newcomer) joins(link, name string) {
	n.e.t.Helper()
	n.begins(link, name)
	n.chooses()
	if resp, text := n.returns(zoe(name)); resp.StatusCode != 200 || resp.Header.Get("Refresh") != "0; url=/joining/passkey" || !strings.Contains(text, "You can ") {
		n.e.t.Fatal(resp.StatusCode, resp.Header, text)
	}
}

func (e *env) told(like string) int {
	e.t.Helper()
	var n int
	if err := e.p.db.QueryRow(`SELECT count(*) FROM outbox WHERE message LIKE $1`, like).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestJoiningWithoutAPasswordOfOurs(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	n := e.newcomer(f)
	n.begins(link, "zoe")

	q := n.login.Query()
	if got := n.login.Scheme + "://" + n.login.Host + n.login.Path; got != e.cfg.Issuer+"/protocol/openid-connect/auth" {
		t.Error(got)
	}
	for name, want := range map[string]string{"client_id": "join", "response_type": "code", "scope": "openid", "redirect_uri": "https://console.example.com/joining/new", "kc_idp_hint": "invite", "code_challenge_method": "S256"} {
		if q.Get(name) != want || len(q[name]) != 1 {
			t.Errorf("%s is %q", name, q[name])
		}
	}
	if q.Has("login_hint") || len(q.Get("code_challenge")) != 43 {
		t.Error(q)
	}
	e.wantStates("zoe ordered")
	code, resp, _ := n.code()
	if resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("Cache-Control") != "no-store" || !f.redeem(code) || f.redeem(code) {
		t.Fatal(resp.Header)
	}
	if e.count(`SELECT count(*) FROM guests`) != 0 {
		t.Fatal("they are in before they are back")
	}
	tried := n.cookies[newCookie]
	if resp, text := n.returns(zoe("zoe")); resp.StatusCode != 200 || !strings.Contains(plainText(text), "You can open todo") || strings.Contains(text, "assword") {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantStates("zoe done")
	e.wantIn("todo", anna, zoe("zoe"))
	if e.told("zoe joined todo through anna's link, with a new account. ID id-zoe") != 1 || e.roles()["id-zoe"] != access.Viewer {
		t.Fatal(e.news())
	}
	if n.cookies[newCookie] != "" {
		t.Fatal("the cookie stays")
	}
	// Loaded again, with the cookie and without.
	if resp, _ := n.returns(zoe("zoe")); resp.StatusCode != 303 || resp.Header.Get("Location") != "/joining" {
		t.Fatal(resp.StatusCode)
	}
	n.cookies[newCookie] = tried
	if resp, text := n.returns(zoe("zoe")); resp.StatusCode != 200 || !strings.Contains(text, "You can open") {
		t.Fatal(resp.StatusCode, text)
	}
	if e.told("zoe joined%") != 1 {
		t.Fatal(e.news())
	}
	// Nobody else's tool can change this account, so nobody is told to do anything about it.
	if text := e.admin("POST", "/role/zoe/creator"); strings.Contains(text, "GROUP") {
		t.Fatal(text)
	}
	form, _, _ := strings.Cut(tried, ".")
	key, _ := e.p.inviteKey()
	e.noTrace("zoe@example.com", "O'Hara", form, key.ticket("todo", hashed(form)), code, q.Get("state"), link[strings.LastIndex(link, "/")+1:])
	e.same()
}

func TestANewCreatorWithoutAPasswordOfOurs(t *testing.T) {
	e, f := vouching(t)
	link := e.creatorLink(1)
	n := e.newcomer(f)
	n.joins(link, "zoe")
	if e.roles()["id-zoe"] != access.Creator || e.told("zoe became a creator through olga's link, with a new account. ID id-zoe") != 1 {
		t.Fatal(e.roles(), e.news())
	}
	e.must(zoe("zoe"), "create_app", args{"name": "zoes"})
	e.wantCreatorStates("zoe done")
	if resp, _ := n.send(as{}, "GET", link, nil); resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}

	// And by a creator's invite.
	e.admin("POST", "/creator-invites/anna/1")
	status, text := e.browse(anna, "POST", invitesPage, url.Values{}, nil)
	m := regexp.MustCompile(`https://console\.example\.com(/join/-/[^<]+)<`).FindStringSubmatch(text)
	if m == nil {
		t.Fatal(status, text)
	}
	e.newcomer(f).joins(m[1], "yuri")
	if e.roles()["id-yuri"] != access.Creator || e.told("yuri became a creator through an invite of anna, who can invite 0 more, with a new account. ID id-yuri") != 1 {
		t.Fatal(e.roles(), e.news())
	}
}

// Someone leaves before they have chosen a password.
func TestGoingOn(t *testing.T) {
	e, f := vouching(t)
	for what, link := range map[string]string{"zoe": e.link("todo"), "yuri": e.creatorLink(1)} {
		n := e.newcomer(f)
		n.begins(link, what)
		n.chooses()
		// Also though the link has no other place.
		resp, text := n.send(as{}, "GET", link, nil)
		if resp.StatusCode != 200 || !strings.Contains(plainText(text), "Go on as "+what) || !strings.Contains(text, `href="/join/on"`) {
			t.Fatal(resp.StatusCode, text)
		}
		if _, text := e.newcomer(f).send(as{}, "GET", link, nil); strings.Contains(text, "Go on") {
			t.Fatal("another browser:", text)
		}
		was := n.login
		resp, _ = n.send(as{}, "GET", "/join/on", nil)
		if n.login, _ = url.Parse(resp.Header.Get("Location")); resp.StatusCode != 303 || n.login.Query().Get("client_id") != "join" || n.login.Query().Get("state") == was.Query().Get("state") {
			t.Fatal(resp.StatusCode, n.login)
		}
		n.chooses()
		if resp, text := n.returns(zoe(what)); resp.StatusCode != 200 || !strings.Contains(text, "You can ") {
			t.Fatal(resp.StatusCode, text)
		}
	}

	link := e.link("todo")
	n := e.newcomer(f)
	n.begins(link, "xena")
	e.expire()
	for _, path := range []string{"/join/on", "/join/vouch?client_id=login&state=x&nonce=the-logins-nonce"} {
		if resp, text := n.send(as{}, "GET", path, nil); resp.StatusCode != 400 || !strings.Contains(text, alert(errBegun.(*userError))) {
			t.Fatal(path, resp.StatusCode, text)
		}
	}
	if _, text := n.send(as{}, "GET", link, nil); strings.Contains(text, "Go on") {
		t.Fatal(text)
	}
}

// A form that is sent twice, and one that someone goes back to.
func TestTheSameTryAgain(t *testing.T) {
	e, f := vouching(t)
	link := e.creatorLink(1) // has one place only
	n := e.newcomer(f)
	n.send(as{}, "GET", link+"/new", nil)
	form := n.form
	var tapping sync.WaitGroup
	for range 4 {
		tapping.Go(func() {
			p := newPerson("zoe")
			p.Set("form", form)
			if resp, text := e.newcomer(f).send(as{}, "POST", link+"/new", p); resp.StatusCode != 200 {
				t.Error(resp.StatusCode, text)
			}
		})
	}
	tapping.Wait()
	e.wantCreatorStates("zoe ordered")

	n.form = form
	n.fills(link, newPerson("zoe"))
	// They mend their address, before and after the login has made the account.
	p := newPerson("zoe")
	p.Set("email", "zoe@example.org")
	n.form = form
	if resp, text := n.fills(link, p); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantCreatorStates("zoe lost", "zoe ordered")
	n.chooses()
	p.Set("email", "zoe@example.net")
	if resp, text := n.fills(link, p); resp.StatusCode != 400 || !strings.Contains(text, "You have begun with this username") || !strings.Contains(text, `href="/join/on"`) {
		t.Fatal(resp.StatusCode, text)
	}
	if e.told("zoe began%") != 0 {
		t.Fatal(e.news())
	}
	// Or they want another name.
	if resp, text := n.fills(link, newPerson("yuri")); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantCreatorStates("zoe lost", "zoe lost", "yuri ordered")
	if e.told("zoe began to join creator link 1, and didn't finish.%") != 1 {
		t.Fatal(e.news())
	}
	n.chooses()
	n.returns(zoe("yuri"))
	e.wantCreatorStates("zoe lost", "zoe lost", "yuri done")

	// Somebody else's browser, with the form that has joined.
	link = e.link("todo")
	n.joins(link, "xena")
	n.form = ""
	e.exec(`UPDATE joins SET form = $1`, hashed(form))
	n.form = form
	if resp, text := n.fills(link, newPerson("xena")); resp.StatusCode != 400 || !strings.Contains(text, "joined with this already") {
		t.Fatal(resp.StatusCode, text)
	}
}

func TestSignedInAsSomeoneElse(t *testing.T) {
	e, f := vouching(t)
	for _, link := range []string{e.link("todo"), e.creatorLink(1)} {
		n := e.newcomer(f)
		n.begins(link, "zoe")
		// The login goes on as dave, and never asks for a code.
		before := e.count(`SELECT count(*) FROM audit`)
		resp, text := n.returns(dave)
		if resp.StatusCode != 200 || resp.Header.Get("Refresh") != "" {
			t.Fatal(resp.StatusCode, text)
		}
		wantText(t, plainText(text), "You are signed in as dave", "You filled in the form for zoe", "Join as dave", "To go on as zoe, sign out, then open the link again")
		if e.count(`SELECT count(*) FROM audit`) != before {
			t.Fatal("something changed")
		}
		// They sign out, and go on.
		if _, text := n.send(as{}, "GET", link, nil); !strings.Contains(plainText(text), "Go on as zoe") {
			t.Fatal(text)
		}
		// Or they join as dave, who gets the only place.
		app, _, _ := strings.Cut(strings.TrimPrefix(link, joinPath), "/")
		if resp, text := n.send(dave, "GET", "/joining", nil); resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode, text)
		}
		if resp, text := n.send(dave, "POST", "/joining", url.Values{"app": {app}}); resp.StatusCode != 200 || !strings.Contains(text, "You can ") {
			t.Fatal(resp.StatusCode, text)
		}
	}
	e.wantStates("zoe lost", "dave done")
	e.wantCreatorStates("zoe lost", "dave done")
	if e.told("zoe %") != 0 || e.roles()["id-zoe"] != "" {
		t.Fatal(e.news())
	}
}

func TestWhatSomeoneNewMayBeCalled(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	n := e.newcomer(f)
	n.send(as{}, "GET", link+"/new", nil)
	value := func(text, field string) string {
		m := regexp.MustCompile(`<input id="` + field + `"[^>]* value="([^"]*)"`).FindStringSubmatch(text)
		if m == nil {
			t.Fatal(text)
		}
		return html.UnescapeString(m[1])
	}
	for typed, good := range map[string]string{"Jüho Aalto": "juho-aalto", "1st Robin": "st-robin", "robin@example.com": "robin", "Søren Æbelø": "soren-aebelo", "Łukasz  Żółć": "lukasz-zolc", "a.b.c.d": "abcd", strings.Repeat("ab ", 20): "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab"} {
		if resp, text := n.fills(link, url.Values{"username": {typed}, "email": {"a@example.com"}, "first": {"A"}, "last": {"B"}}); resp.StatusCode != 400 || value(text, "username") != good || !strings.Contains(text, "This one would do") {
			t.Errorf("%q: %d %s", typed, resp.StatusCode, text)
		}
		if value(func() string { _, text := n.fills(link, url.Values{"username": {typed}}); return text }(), "username") != good || registrar.CheckName(good) != nil {
			t.Error(good)
		}
	}
	for typed, want := range map[string]string{"admin": "speaks for the platform", "Support Team": "3 to 30", "ab": "3 to 30", "李小龍": "3 to 30", "": "3 to 30", "<b>x": "3 to 30"} {
		if resp, text := n.fills(link, url.Values{"username": {typed}, "email": {"a@example.com"}, "first": {"A"}, "last": {"B"}}); resp.StatusCode != 400 || !strings.Contains(text, want) || strings.Contains(text, "would do") {
			t.Errorf("%q: %d %s", typed, resp.StatusCode, text)
		}
	}
	// Everything at once, and what was right stays.
	resp, text := n.fills(link, url.Values{"username": {"zoe"}, "email": {"Zoe at home"}, "first": {"<Zoë>"}, "last": {""}})
	if resp.StatusCode != 400 || strings.Count(text, `role="alert"`) != 3 || strings.Count(text, "autofocus") != 1 || !regexp.MustCompile(`id="first"[^>]* autofocus`).MatchString(text) ||
		value(text, "username") != "zoe" || value(text, "email") != "zoe at home" || value(text, "first") != "<Zoë>" {
		t.Error(resp.StatusCode, text)
	}
	e.wantStates()
	// Capitals in both are lowered.
	p := newPerson("Zoe")
	p.Set("email", " Zoe@Example.COM ")
	if resp, text := n.fills(link, p); resp.StatusCode != 200 {
		t.Error(resp.StatusCode, text)
	}
	e.wantStates("zoe ordered")
}

func TestWhenNobodyVouches(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	n := e.newcomer(f)
	n.send(as{}, "GET", link+"/new", nil)
	for answer, want := range map[string]string{`{"result":"in use"}`: "This username is in use. Choose another.", `{"result":"address in use"}`: "There is an account with this email address"} {
		f.set(answer, false)
		if resp, text := n.fills(link, newPerson("zoe")); resp.StatusCode != 400 || !strings.Contains(text, want) || formIn.FindString(text) == "" {
			t.Fatal(resp.StatusCode, text)
		}
	}
	for answer, away := range map[string]bool{`{"result":"failed","why":"away"}`: false, `<html>`: false, "": true} {
		f.set(answer, away)
		if resp, text := n.fills(link, newPerson("zoe")); resp.StatusCode != 503 || !strings.Contains(text, alert(errNewOnly)) {
			t.Fatal(resp.StatusCode, text)
		}
	}
	e.wantStates() // no place is kept
	e.joins(dave, link)

	// It goes away on the way.
	f.set("", false)
	n.begins(link, "zoe")
	f.set("", true)
	if _, resp, text := n.code(); resp.StatusCode != 503 || !strings.Contains(text, alert(errNewOnly)) {
		t.Fatal(resp.StatusCode, text)
	}
	f.set("", false)
	n.chooses()
	// And doesn't say whether it was them: then they are asked, in the same place.
	f.anew()
	if resp, _ := n.returns(zoe("zoe")); resp.StatusCode != 303 || resp.Header.Get("Location") != "/joining" {
		t.Fatal(resp.StatusCode)
	}
	if resp, text := n.send(zoe("zoe"), "POST", "/joining", url.Values{"app": {"todo"}}); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantStates("dave done", "zoe done")

	// Begun anew after a restart: the account may be there, with that name.
	n.begins(link, "yuri")
	n.chooses()
	f.anew()
	if _, resp, text := n.code(); resp.StatusCode != 400 || !strings.Contains(text, alert(errBegun.(*userError))) {
		t.Fatal(resp.StatusCode, text)
	}
	n.send(as{}, "GET", link+"/new", nil)
	for answer, want := range map[string]string{`{"result":"in use"}`: "ask the operator for a password", `{"result":"address in use"}`: "There is an account with this email address"} {
		f.set(answer, false)
		if resp, text := n.fills(link, newPerson("yuri")); resp.StatusCode != 400 || !strings.Contains(text, want) {
			t.Fatal(resp.StatusCode, text)
		}
	}
	f.set("", false)
	n.begins(link, "yuri")
}

// What happens while someone is at the login.
func TestBetweenVouchAndReturn(t *testing.T) {
	z := zoe("zoe")
	for what, c := range map[string]struct {
		do   func(e *env)
		want *userError
	}{
		"ended":    {func(e *env) { e.admin("POST", "/invite-end/todo") }, errLink},
		"replaced": {func(e *env) { e.link("todo", "new") }, errLink},
		"a guest removed": {func(e *env) {
			e.share("todo/add/bob")
			e.share("todo/remove/bob")
		}, errLink},
		"deleted":               {func(e *env) { e.must(anna, "delete_app", args{"app": "todo"}) }, errLink},
		"the author no creator": {func(e *env) { e.role(anna, access.Viewer) }, errLink},
		"none":                  {func(e *env) { e.role(z, access.None) }, errAccount},
		"creator":               {func(e *env) { e.role(z, access.Creator) }, nil},
		"it took too long":      {func(e *env) { e.expire() }, nil},
		"another key":           {func(e *env) { e.key("another-key-for-links-in-tests-0123456789") }, errLink},
	} {
		t.Run(what, func(t *testing.T) {
			e, f := vouching(t)
			n := e.newcomer(f)
			n.begins(e.link("todo"), "zoe")
			n.chooses()
			c.do(e)
			resp, text := n.returns(z)
			if what == "another key" { // so the registrar can't be asked either
				if resp.Header.Get("Location") != "/joining" {
					t.Fatal(resp.StatusCode, text)
				}
				resp, text = n.send(z, "GET", "/joining", nil)
			}
			if c.want == nil {
				if resp.StatusCode != 200 || e.count(`SELECT count(*) FROM guests WHERE user_id = 'id-zoe'`) != 1 {
					t.Fatal(resp.StatusCode, text)
				}
				return
			}
			if resp.StatusCode != c.want.status || !strings.Contains(text, alert(c.want)) || e.count(`SELECT count(*) FROM guests WHERE user_id = 'id-zoe'`) != 0 || e.roles()["id-zoe"] != "" {
				t.Fatal(resp.StatusCode, text, e.roles())
			}
			if what != "another key" && e.told("The account zoe was made for todo, but%") != 1 {
				t.Fatal(e.news())
			}
		})
	}
}

// The role isn't there yet when they are back.
func TestTheRoleComesLater(t *testing.T) {
	e, f := vouching(t)
	n := e.newcomer(f)
	n.begins(e.link("todo"), "zoe")
	n.chooses()
	e.exec(`ALTER TABLE joins ADD CONSTRAINT later CHECK (state <> 'done')`)
	if resp, text := n.returns(zoe("zoe")); resp.StatusCode != 503 || !strings.Contains(text, "Almost there") {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantStates("zoe recorded")
	e.exec(`ALTER TABLE joins DROP CONSTRAINT later`)
	if resp, text := n.returns(zoe("zoe")); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantStates("zoe done")
}

// Each thing that somebody could try on the way.
func TestTheWayIsOnlyForWhoBegan(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	n, other := e.newcomer(f), e.newcomer(f)
	n.begins(link, "zoe")
	other.begins(link, "yuri")
	ask := "/join/vouch?client_id=login&state=x&nonce=the-logins-nonce"
	nobody := e.newcomer(f)
	for what, c := range map[string]string{"none": "", "no state": strings.Split(n.cookies[newCookie], ".")[0], "another form": strings.Replace(n.cookies[newCookie], n.cookies[newCookie][:26], rand.Text(), 1),
		"another link": strings.Replace(n.cookies[newCookie], "todo/", "chess/", 1)} {
		nobody.cookies = map[string]string{newCookie: c}
		for _, path := range []string{ask, "/join/on"} {
			if resp, text := nobody.send(as{}, "GET", path, nil); resp.StatusCode != 400 || resp.Header.Get("Location") != "" {
				t.Error(what, path, resp.StatusCode, text)
			}
		}
	}
	for _, path := range []string{"/join/vouch", strings.Replace(ask, "=login", "=app", 1), strings.Replace(ask, "state=x", "state=", 1), strings.Replace(ask, "the-logins-nonce", "x", 1)} {
		if resp, _ := n.send(as{}, "GET", path, nil); resp.StatusCode < 400 {
			t.Error(path, resp.StatusCode)
		}
	}
	// The code is for who has the cookie, not for who the page says.
	n.chooses()
	for what, state := range map[string]string{"no state": "", "another's": other.login.Query().Get("state")} {
		if resp, _ := n.send(zoe("zoe"), "GET", "/joining/new?state="+state, nil); resp.StatusCode != 303 || resp.Header.Get("Location") != "/joining" {
			t.Error(what, resp.StatusCode)
		}
	}
	if resp, _ := n.send(as{}, "GET", "/joining/new?state="+n.login.Query().Get("state"), nil); resp.StatusCode != 401 {
		t.Error(resp.StatusCode)
	}
	// Somebody with yuri's name whom the login never made, as the code wasn't redeemed.
	if resp, _ := other.returns(zoe("yuri")); resp.StatusCode != 303 || resp.Header.Get("Location") != "/joining" {
		t.Error(resp.StatusCode)
	}
	// From another origin.
	r, _ := http.NewRequest("POST", e.url+link+"/new", strings.NewReader(newPerson("xena").Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if resp, err := http.DefaultClient.Do(r); err != nil || resp.StatusCode != 403 {
		t.Error(resp, err)
	}
	e.wantStates("zoe ordered", "yuri ordered")
	// The login failed.
	if resp, text := n.send(zoe("zoe"), "GET", "/joining/new?error=access_denied&state="+n.login.Query().Get("state"), nil); resp.StatusCode != 400 || !strings.Contains(text, "couldn&#39;t make your account") {
		t.Error(resp.StatusCode, text)
	}
	if resp, text := n.returns(zoe("zoe")); resp.StatusCode != 200 {
		t.Error(resp.StatusCode, text)
	}
	// A link that doesn't work tells nothing, and no account comes of it.
	e.admin("POST", "/invite-end/todo")
	for _, name := range []string{"x y", "anna", "xena"} {
		if resp, text := n.fills(link, newPerson(name)); resp.StatusCode != 404 || !strings.Contains(text, alert(errLink)) {
			t.Error(resp.StatusCode, text)
		}
	}
}

func TestPlacesOfWhoDidNotComeBack(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	e.newcomer(f).begins(link, "zoe")
	n := e.newcomer(f)
	n.begins(link, "yuri")
	n.chooses()
	if left, err := room(t.Context(), e.p.db, "todo"); err != nil || left != maxGuests-2 {
		t.Fatal(left, err)
	}
	e.keep()
	e.wantStates("zoe ordered", "yuri ordered")
	e.expire()
	f.set("", true)
	if err := e.p.keepJoins(t.Context()); err == nil {
		t.Fatal("nobody could say what came of them")
	}
	e.wantStates("zoe ordered", "yuri ordered")
	f.set("", false)
	e.keep()
	e.keep()
	e.wantStates("zoe lost", "yuri lost")
	if e.told("zoe %") != 0 || e.told("yuri began to join todo, and didn't finish. Look in the login%Only if it has no password and no role%") != 1 {
		t.Fatal(e.news())
	}
	// They come back after all.
	if resp, text := n.returns(zoe("yuri")); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, text)
	}
	e.wantStates("zoe lost", "yuri lost", "yuri done")

	// The name is somebody's who is here: the login refused it to this one. But not
	// if they were here before: then the login had it free, as their account is gone.
	for name, c := range map[string]struct{ seen, told int }{"wim": {0, 0}, "vera": {3600, 1}} {
		n = e.newcomer(f)
		n.begins(link, name)
		n.chooses()
		e.exec(`INSERT INTO users (id, name, first_seen) VALUES ('id-' || $1, $1, unixepoch() - $2)`, name, c.seen)
		e.expire()
		e.keep()
		if e.told(name+" began to join todo%") != c.told {
			t.Fatal(name, e.news())
		}
	}

	// Nobody knows after a restart.
	e.newcomer(f).begins(link, "xena")
	f.anew()
	e.expire()
	e.keep()
	if e.told("xena began to join todo%") != 1 {
		t.Fatal(e.news())
	}
}

func TestFortyVouchesInADay(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-anna', 'todo', 'invite.tried', 'x' FROM generate_series(1, 39)`)
	n := e.newcomer(f)
	n.begins(link, "zoe")
	n = e.newcomer(f)
	n.send(as{}, "GET", link+"/new", nil)
	if resp, text := n.fills(link, newPerson("yuri")); resp.StatusCode != 503 || !strings.Contains(text, alert(errNewOnly)) {
		t.Fatal(resp.StatusCode, text)
	}
}

func TestWithoutVouching(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	for _, path := range []string{"/join/on", "/join/vouch"} {
		if status, _ := e.browse(as{}, "GET", path, nil, nil); status != 404 {
			t.Error(path, status)
		}
	}
	for _, path := range []string{"/joining/new", "/joining/passkey"} {
		if resp, _ := e.open(anna, "GET", path, nil); resp.StatusCode != 404 {
			t.Error(path, resp.StatusCode)
		}
	}
	if _, text := e.browse(as{}, "GET", link+"/new", nil, nil); strings.Contains(text, "email") {
		t.Error(text)
	}
	if _, text := e.open(anna, "GET", "/", nil); strings.Contains(text, "passkey") {
		t.Error(text)
	}
	e.cfg.JoinClient = "join"
	if p, err := New(e.cfg, slog.New(slog.DiscardHandler)); err == nil {
		p.Close()
		t.Error("half a setting is taken")
	}
}

func TestNewPagesLoadOnlyWhatIsThere(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	n := e.newcomer(f)
	loads := regexp.MustCompile(`(?:src|<link[^>]* href)="([^"]*)"|<script|url\(|@import`)
	check := func(script bool) func(resp *http.Response, text string) {
		return func(resp *http.Response, text string) {
			t.Helper()
			ours := `<script type="module" src="` + console.Asset("console.js") + `"></script>`
			if script != strings.Contains(text, ours) {
				t.Errorf("%d: the script: %v", resp.StatusCode, !script)
			}
			if got := loads.FindAllStringSubmatch(strings.Replace(text, ours, "", 1), -1); len(got) != 1 || got[0][1] != console.JoinStyles || strings.Contains(text, "<nav") {
				t.Errorf("%d: %q", resp.StatusCode, got)
			}
			if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "strict-origin" {
				t.Error(resp.Header)
			}
		}
	}
	check(false)(n.send(as{}, "GET", link+"/new", nil))
	check(false)(n.fills(link, url.Values{}))
	check(false)(n.fills(link, newPerson("zoe")))
	check(false)(n.send(as{}, "GET", link, nil))
	check(false)(n.send(as{}, "GET", "/join/vouch", nil))
	check(true)(n.returns(dave))
	n.chooses()
	check(false)(n.returns(zoe("zoe")))
	check(true)(n.send(zoe("zoe"), "GET", "/joining/passkey", nil))
	check(false)(n.send(zoe("zoe"), "POST", "/joining/passkey", url.Values{}))
}

func TestBeingAskedForAPasskey(t *testing.T) {
	e, f := vouching(t)
	link, makes := e.link("todo"), e.creatorLink(3)
	const todo, guide = "https://todo.apps.example.com", "https://console.example.com/"
	page := func(n *newcomer, who as) (*http.Response, string) {
		t.Helper()
		return n.send(who, "GET", "/joining/passkey", nil)
	}
	goesTo := func(resp *http.Response, want string) {
		t.Helper()
		if got := resp.Header.Get("Location") + strings.TrimPrefix(resp.Header.Get("Refresh"), "0; url="); got != want {
			t.Error(resp.StatusCode, got)
		}
	}

	// Not now.
	n := e.newcomer(f)
	n.joins(link, "zoe")
	resp, text := page(n, zoe("zoe"))
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, text)
	}
	wantText(t, text, `href="`+todo+`"`, `href="/joining/passkey/add"`, "Your password still works")
	resp, _ = n.send(zoe("zoe"), "POST", "/joining/passkey", url.Values{})
	goesTo(resp, todo)
	resp, _ = page(n, zoe("zoe"))
	goesTo(resp, todo)
	if _, text := e.open(zoe("zoe"), "GET", "/", nil); strings.Contains(text, "Add a passkey") {
		t.Error("asked again:", text)
	}

	// Added, cancelled and failed, for a new creator.
	for name, c := range map[string]struct{ answer, want string }{
		"yuri": {"kc_action_status=success", "Your passkey is ready."}, "xena": {"kc_action_status=cancelled", "Nothing was changed."}, "wim": {"error=server_error", "That didn’t work."}} {
		n := e.newcomer(f)
		n.joins(makes, name)
		if _, text := page(n, zoe(name)); !strings.Contains(text, `href="`+guide+`"`) {
			t.Error(text)
		}
		resp, _ := n.send(zoe(name), "GET", "/joining/passkey/add", nil)
		to, _ := url.Parse(resp.Header.Get("Location"))
		if q := to.Query(); q.Get("kc_action") != "webauthn-register-passwordless" || q.Get("client_id") != "account-actions" || q.Get("redirect_uri") != guide+"account/done" {
			t.Error(q)
		}
		resp, text := n.send(zoe(name), "GET", "/account/done?"+c.answer+"&state="+to.Query().Get("state"), nil)
		if resp.StatusCode != 200 || !strings.Contains(text, c.want) || !strings.Contains(text, `class="button" href="`+guide+`"`) || strings.Contains(text, `href="/joining/passkey/add"`) == (name == "yuri") {
			t.Error(name, resp.StatusCode, text)
		}
		resp, _ = page(n, zoe(name))
		goesTo(resp, guide)
	}

	// Who had an account is asked too, once.
	n = e.newcomer(f)
	n.send(as{}, "GET", link, nil)
	resp, _ = n.send(dave, "POST", "/joining", url.Values{"app": {"todo"}})
	goesTo(resp, "/joining/passkey")
	n.send(dave, "POST", "/joining/passkey", url.Values{})
	resp, _ = n.send(dave, "POST", "/joining", url.Values{"app": {"todo"}})
	goesTo(resp, todo)

	// Nothing in the address, or in a cookie that is none of ours, leads elsewhere.
	n = e.newcomer(f)
	n.joins(link, "vera")
	if _, text := n.send(zoe("vera"), "GET", "/joining/passkey?next=https://evil.example.org/&to=//evil.example.org", nil); strings.Contains(text, "evil") {
		t.Error(text)
	}
	for _, c := range []string{"evil.example.org#/x", "a.b/x", "x@evil/x", "nothing", ""} {
		n.cookies = map[string]string{joinCookie: c}
		if resp, text := page(n, zoe("vera")); resp.StatusCode < 400 || strings.Contains(text, "evil") {
			t.Error(c, resp.StatusCode, text)
		}
		resp, _ := n.send(zoe("vera"), "GET", "/account/passkey", nil)
		to, _ := url.Parse(resp.Header.Get("Location"))
		state := to.Query().Get("state")
		n.cookies[accountCookie] = state + "." + firstPasskey
		if resp, text := n.send(zoe("vera"), "GET", "/account/done?kc_action_status=cancelled&state="+state, nil); resp.StatusCode != 200 || strings.Contains(text, "evil") {
			t.Error(c, resp.StatusCode, text)
		}
	}
}

// People who were here before find a row under Apps, until they say something.
func TestTheRowForAPasskey(t *testing.T) {
	e, _ := vouching(t)
	const row, notNow = `id="passkey"`, "/account/passkey/not-now"
	e.publish(erin, "chess")
	has := func(who as) bool {
		t.Helper()
		_, text := e.open(who, "GET", "/", nil)
		if strings.Contains(text, row) != strings.Contains(text, `action="`+notNow+`"`) {
			t.Fatal(text)
		}
		return strings.Contains(text, row)
	}
	e.share("todo/add/bob") // or they are on the guide
	e.share("chess/add/bob")
	if !has(anna) || !has(erin) || !has(bob) {
		t.Fatal(has(anna), has(erin), has(bob))
	}
	if has(olga) { // has no app yet, and the guide says one thing at a time
		t.Error("on the guide")
	}
	if status, _ := e.browse(anna, "POST", notNow, url.Values{}, map[string]string{"Sec-Fetch-Site": "cross-site"}); status != 403 || !has(anna) {
		t.Error(status)
	}
	if status, text := e.browse(anna, "POST", notNow, url.Values{}, nil); status != 200 || strings.Contains(text, row) || has(anna) {
		t.Error(status, text)
	}
	// Cancelling isn't an answer. Adding one is.
	for answer, still := range map[string]bool{"cancelled": true, "error": true} {
		to, c := e.leave(erin, "passkey")
		if e.comeBack(erin, "kc_action_status="+answer+"&state="+to.Query().Get("state"), c.Value); has(erin) != still {
			t.Error(answer)
		}
	}
	to, c := e.leave(erin, "password")
	if e.comeBack(erin, "kc_action_status=success&state="+to.Query().Get("state"), c.Value); !has(erin) {
		t.Error("a password is no passkey")
	}
	to, c = e.leave(erin, "passkey")
	if e.comeBack(erin, "kc_action_status=success&state="+to.Query().Get("state"), c.Value); has(erin) {
		t.Error("it is still there")
	}
	if !has(bob) {
		t.Error("somebody else's answer counts")
	}
}

func TestTheListSaysThatThereIsOne(t *testing.T) {
	e := setup(t)
	f := e.lists()
	e.cfg.JoinClient, e.cfg.JoinProvider = "join", "invite"
	e.start()
	e.publish(anna, "todo")
	e.visit(bob)
	e.share("todo/add/bob")
	for _, keys := range [][]string{nil, {oneKey}} {
		f.says(keysOf(anna, "true", keys...))
		to, c := e.leave(anna, "passkeys")
		e.list(anna, "code=x&state="+to.Query().Get("state"), c.Value)
		if _, text := e.open(anna, "GET", "/", nil); strings.Contains(text, `id="passkey"`) != (keys == nil) {
			t.Error(len(keys), text)
		}
	}
}

// The link, the form and the address are in none of what is logged when pages fail.
func TestTheLogWhenNewPagesFail(t *testing.T) {
	e, f := vouching(t)
	link := e.link("todo")
	n := e.newcomer(f)
	n.begins(link, "zoe")
	forms := []string{n.form, n.cookies[newCookie][:26]}
	f.set("", true)
	n.code()
	n.fills(link, newPerson("yuri"))
	f.set("", false)
	e.newcomer(f).joins(link, "vera")
	e.exec(`ALTER TABLE joins RENAME TO joins_away`)
	n.send(as{}, "GET", link+"/new", nil)
	n.send(as{}, "GET", "/join/on", nil)
	n.fills(link, newPerson("yuri"))
	n.returns(zoe("zoe"))
	e.exec(`ALTER TABLE joins_away RENAME TO joins`)
	var pages []string
	for line := range strings.Lines(e.logged.String()) {
		var l struct{ Page string }
		json.Unmarshal([]byte(line), &l)
		pages = append(pages, l.Page)
	}
	for _, pattern := range []string{"GET /join/{app}/{secret}/new", "POST /join/{app}/{secret}/new", "GET /join/on", "GET /join/vouch", "GET /joining/new"} {
		if !slices.Contains(pages, pattern) && !strings.Contains(e.logged.String(), `page="`+pattern+`"`) {
			t.Error("didn't fail:", pattern)
		}
	}
	e.noTrace(append(forms, link[strings.LastIndex(link, "/")+1:], "yuri@example.com", "zoe@example.com")...)
}
