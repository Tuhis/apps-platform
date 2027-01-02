package registrar

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/registrar/keycloaktest"
)

// Against the real login, in the version in use: what its locks let through. If
// an update of the login opens one, it shows here.

const ownPassword = "several words of my own"

func newKey(t *testing.T) []byte {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})
}

// clock can be moved.
type clock struct{ ahead atomic.Int64 }

func (c *clock) now() time.Time        { return time.Now().Add(time.Duration(c.ahead.Load())) }
func (c *clock) move(by time.Duration) { c.ahead.Add(int64(by)) }

// voucher is a registrar that vouches, with its address for the login.
type voucher struct {
	*env
	*clock
	login string
	cfg   Config
	stop  func()
}

func vouches(t *testing.T, cfg Config) *voucher {
	t.Helper()
	cfg.Realm, cfg.KeyFile, cfg.VouchSecretFile, cfg.VouchIssuer = keycloaktest.Realm, file(t, testKey), file(t, keycloaktest.VouchSecret+"\n"), keycloaktest.VouchIssuer
	if cfg.VouchKeyFile == "" {
		cfg.VouchKeyFile = file(t, string(newKey(t)))
	}
	v := &voucher{env: &env{log: &log{}}, clock: &clock{}, cfg: cfg}
	v.again(t)
	return v
}

// again is a new start, which forgets everything.
func (v *voucher) again(t *testing.T) {
	t.Helper()
	v.Registrar = New(v.cfg, slog.New(slog.NewJSONHandler(v.log, nil)))
	v.Registrar.now = v.clock.now
	v.tokenIn, v.peopleIn = patient, patient
	var all []*http.Server
	v.stop = func() {
		for _, s := range all {
			s.Close()
		}
	}
	t.Cleanup(v.stop)
	for to, h := range map[*string]http.Handler{&v.url: v.Handler(), &v.login: v.LoginHandler()} {
		at := "127.0.0.1:0"
		if *to != "" { // where it was
			at = strings.TrimPrefix(*to, "http://")
		}
		l, err := net.Listen("tcp", at)
		if err != nil {
			t.Fatal(err)
		}
		s := Server("", h)
		go s.Serve(l)
		all = append(all, s)
		*to = "http://" + l.Addr().String()
	}
}

func newTicket() string { return (rand.Text() + rand.Text())[:43] }

func someone() NewPerson {
	name := keycloaktest.Name()
	return NewPerson{Username: name, Email: name + "@example.com", First: "Robin", Last: "Example"}
}

// way is the whole way between a registrar and the real login. The publisher's part
// is a page that gives the browser a code for the ticket.
type way struct {
	*voucher
	t        *testing.T
	kc       *keycloaktest.Server
	provider string
	ticket   atomic.Value
}

func newWay(t *testing.T, kc *keycloaktest.Server) *way {
	t.Helper()
	w := &way{voucher: vouches(t, Config{URL: kc.URL, PeopleClient: keycloaktest.PeopleClient, PeopleSecretFile: kc.PeopleFile}), t: t, kc: kc}
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code, err := w.client(t).VouchCode(r.Context(), w.ticket.Load().(string), q.Get("nonce"))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusTeapot)
			return
		}
		http.Redirect(rw, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	}))
	t.Cleanup(s.Close)
	w.provider = kc.Provider(t, w.login, s.URL)
	return w
}

func (w *way) vouch(n NewPerson) string {
	w.t.Helper()
	ticket := newTicket()
	if err := w.client(w.t).Vouch(w.t.Context(), ticket, n); err != nil {
		w.t.Fatal(err)
	}
	w.ticket.Store(ticket)
	return ticket
}

// force vouches without looking, as a registrar would that was broken into.
func (w *way) force(n NewPerson, id string) {
	ticket := newTicket()
	w.mu.Lock()
	w.vouches[ticket] = &vouch{person: n, id: id, made: w.clock.now()}
	w.mu.Unlock()
	w.ticket.Store(ticket)
}

func (w *way) identityOf(ticket string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.vouches[ticket].id
}

func (w *way) account(name string) map[string]any {
	w.t.Helper()
	var found []map[string]any
	parse(w.t, w.kc.Do(w.t, w.kc.Admin(w.t), "GET", "/users?exact=true&username="+name, nil).Body, &found)
	if len(found) != 1 {
		return nil
	}
	return found[0]
}

func (w *way) links(name string) (all []map[string]any) {
	w.t.Helper()
	parse(w.t, w.kc.Do(w.t, w.kc.Admin(w.t), "GET", "/users/"+w.account(name)["id"].(string)+"/federated-identity", nil).Body, &all)
	return all
}

// out fails if this browser is signed in anywhere.
func (w *way) out(what string, b *keycloaktest.Browser) {
	w.t.Helper()
	if b.Back {
		w.t.Errorf("%s: it got in", what)
	}
	if b.Visit(w.kc); b.Back {
		w.t.Errorf("%s: another app lets them in", what)
	}
}

// joins takes somebody new the whole way.
func (w *way) joins(n NewPerson) *keycloaktest.Browser {
	w.t.Helper()
	b := w.kc.OpenJoining(w.t, w.provider)
	if b.Back || !b.Asks("password-new") || b.Asks("username") || b.Asks("email") {
		w.t.Fatal(b.Page())
	}
	b.Send("password-new", ownPassword, "password-confirm", ownPassword)
	if !b.Back {
		w.t.Fatal(b.Page())
	}
	return b
}

// old has an account that has nothing to do with any of this.
func (w *way) old() NewPerson {
	w.t.Helper()
	n := someone()
	a := w.kc.Do(w.t, w.kc.Admin(w.t), "POST", "/users", map[string]any{"username": n.Username, "enabled": true, "email": n.Email, "firstName": "Kim", "lastName": "Old",
		"credentials": []any{map[string]any{"type": "password", "value": ownPassword, "temporary": false}}})
	if a.Status != 201 {
		w.t.Fatal(a)
	}
	return n
}

func TestSomebodyNewChoosesAPassword(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	n := someone()
	n.First, n.Last = "Jüho-Pekka", "O’Example Ääkkönen"
	ticket := w.vouch(n)
	if yes, err := w.client(t).Redeemed(t.Context(), ticket); err != nil || yes {
		t.Fatal(yes, err)
	}
	b := w.joins(n)
	if b.Visit(kc); !b.Back {
		t.Fatal("another app asks again", b.Page())
	}
	a := w.account(n.Username)
	if a["email"] != n.Email || a["firstName"] != n.First || a["lastName"] != n.Last || a["emailVerified"] != false || a["enabled"] != true {
		t.Fatal(a)
	}
	if yes, err := w.client(t).Redeemed(t.Context(), ticket); err != nil || !yes {
		t.Fatal(yes, err)
	}
	if b = kc.Open(t); b.Back {
		t.Fatal("a new browser is signed in")
	}
	if b.Send("username", n.Username, "password", ownPassword); !b.Back {
		t.Fatal(b.Page())
	}
	for _, s := range []string{n.Email, n.First, ticket, w.identityOf(ticket)} {
		if strings.Contains(w.log.String(), s) {
			t.Errorf("%q is in the log", s)
		}
	}
	if !strings.Contains(w.log.String(), n.Username) {
		t.Error("the log isn't there")
	}
}

// A vouch makes an account, and never opens one that is finished.
func TestAVouchOpensNoFinishedAccount(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	n := someone()
	w.vouch(n)
	w.joins(n)

	b := kc.OpenJoining(t, w.provider)
	if b.Back || !b.Asks("password") || b.Asks("password-new") {
		t.Fatal(b.Page())
	}
	w.out("vouched again", b)
	b = kc.OpenJoining(t, w.provider)
	b.Send("password", "not the password")
	w.out("a wrong password", b)

	// The same gets in without the lock: so it is the lock that holds.
	admin := kc.Admin(t)
	lock := func(flow string) {
		t.Helper()
		var p map[string]any
		parse(t, kc.Do(t, admin, "GET", "/identity-provider/instances/"+w.provider, nil).Body, &p)
		p["postBrokerLoginFlowAlias"] = flow
		if a := kc.Do(t, admin, "PUT", "/identity-provider/instances/"+w.provider, p); a.Status != 204 {
			t.Fatal(a)
		}
	}
	lock("")
	if b = kc.OpenJoining(t, w.provider); !b.Back {
		t.Fatal("without the lock it should get in", b.Page())
	}
	lock(keycloaktest.EachTime)
	w.out("with the lock again", kc.OpenJoining(t, w.provider))

	id := w.account(n.Username)["id"].(string)
	if a := kc.Do(t, admin, "PUT", "/users/"+id, map[string]any{"enabled": false}); a.Status != 204 {
		t.Fatal(a)
	}
	b = kc.OpenJoining(t, w.provider)
	if b.Asks("password") {
		t.Error("a disabled account is asked for its password")
	}
	w.out("disabled", b)
}

func TestAVouchFindsNoExistingAccount(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	old := w.old()
	for what, n := range map[string]NewPerson{
		"the username":             {old.Username, someone().Email, "A", "B"},
		"the username in capitals": {strings.ToUpper(old.Username), someone().Email, "A", "B"},
		"the address":              {someone().Username, old.Email, "A", "B"},
		"the address in capitals":  {someone().Username, strings.ToUpper(old.Email), "A", "B"},
	} {
		w.force(n, rand.Text()+rand.Text())
		b := kc.OpenJoining(t, w.provider)
		if b.Asks("password") || b.Asks("password-new") || !strings.Contains(b.Page(), "already") {
			t.Error(what, b.Page())
		}
		w.out(what, b)
	}
	a := w.account(old.Username)
	if l := w.links(old.Username); len(l) != 0 || a["email"] != old.Email || a["firstName"] != "Kim" {
		t.Fatal(l, a)
	}
	// The registrar says it sooner.
	for want, n := range map[error]NewPerson{ErrInUse: {old.Username, someone().Email, "A", "B"}, ErrAddressInUse: {someone().Username, old.Email, "A", "B"}} {
		if err := w.client(t).Vouch(t.Context(), newTicket(), n); !errors.Is(err, want) {
			t.Error(err, want)
		}
	}
}

func TestNobodyLinksTheProvider(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	old, n := w.old(), someone()
	b := kc.Open(t)
	if b.Send("username", old.Username, "password", ownPassword); !b.Back {
		t.Fatal(b.Page())
	}
	w.vouch(n)
	b.Link(kc, w.provider)
	if l := w.links(old.Username); len(l) != 0 {
		t.Fatal(l)
	}
	// Were it linked all the same, the other lock would hold.
	w.force(n, "an-identity-of-theirs")
	if a := kc.Do(t, kc.Admin(t), "POST", "/users/"+w.account(old.Username)["id"].(string)+"/federated-identity/"+w.provider,
		map[string]any{"userId": "an-identity-of-theirs", "userName": n.Username}); a.Status != 204 {
		t.Fatal(a)
	}
	if b = kc.OpenJoining(t, w.provider); !b.Asks("password") {
		t.Fatal(b.Page())
	}
	w.out("linked", b)
}

func TestGoingOnForTenMinutes(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	n := someone()
	w.vouch(n)
	b := kc.OpenJoining(t, w.provider)
	if !b.Asks("password-new") {
		t.Fatal(b.Page())
	}
	w.out("left at the password", b)
	w.move(VouchFor - time.Minute)
	if b = kc.OpenJoining(t, w.provider); !b.Asks("password-new") {
		t.Fatal("not for ten minutes", b.Page())
	}
	w.move(time.Minute)
	if b = kc.OpenJoining(t, w.provider); !strings.Contains(b.Page(), ErrGone.Error()) {
		t.Fatal("for longer than ten minutes", b.Page())
	}
	w.out("too late", b)
}

// Who is signed in as somebody else goes on as them, and no account is made.
func TestSignedInAsSomebodyElse(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	old, n := w.old(), someone()
	b := kc.Open(t)
	b.Send("username", old.Username, "password", ownPassword)
	ticket := w.vouch(n)
	if b.Join(kc, w.provider); !b.Back {
		t.Fatal(b.Page())
	}
	if yes, err := w.client(t).Redeemed(t.Context(), ticket); err != nil || yes || w.account(n.Username) != nil {
		t.Fatal(yes, err)
	}
}

// With the same key after a new start, the login still believes it.
func TestTheKeyStays(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	w := newWay(t, kc)
	n := someone()
	w.vouch(n)
	w.joins(n)
	w.stop()
	w.again(t)
	n = someone()
	w.vouch(n)
	w.joins(n)
}

// What follows needs no real login.

func redeem(t *testing.T, at string, form url.Values) (int, string) {
	t.Helper()
	resp, err := http.PostForm(at+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func right(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "client_id": {LoginID}, "client_secret": {keycloaktest.VouchSecret}, "code": {code}}
}

func TestACodeWorksOnceAndForTheLogin(t *testing.T) {
	t.Parallel()
	v := vouches(t, Config{})
	c, ticket := v.client(t), newTicket()
	if err := c.Vouch(t.Context(), ticket, someone()); err != nil {
		t.Fatal(err)
	}
	next := func() string {
		t.Helper()
		code, err := c.VouchCode(t.Context(), ticket, "a-nonce-of-the-login")
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	code := next()
	for what, change := range map[string]func(url.Values){
		"no secret":     func(f url.Values) { f.Del("client_secret") },
		"wrong secret":  func(f url.Values) { f.Set("client_secret", testKey) },
		"other client":  func(f url.Values) { f.Set("client_id", "somebody") },
		"other grant":   func(f url.Values) { f.Set("grant_type", "password") },
		"no code":       func(f url.Values) { f.Del("code") },
		"another code":  func(f url.Values) { f.Set("code", code+"A") },
		"ticket for it": func(f url.Values) { f.Set("code", ticket) },
	} {
		f := right(code)
		change(f)
		if status, text := redeem(t, v.login, f); status < 400 || strings.Contains(text, "id_token") {
			t.Error(what, status, text)
		}
	}
	if status, text := redeem(t, v.login, right(code)); status != 200 || !strings.Contains(text, "id_token") {
		t.Fatal(status, text)
	}
	if status, _ := redeem(t, v.login, right(code)); status != 400 {
		t.Error("a second time", status)
	}
	first := next()
	code = next()
	if status, _ := redeem(t, v.login, right(first)); status != 400 {
		t.Error("one that was replaced", status)
	}
	v.move(codeFor)
	if status, _ := redeem(t, v.login, right(code)); status != 400 {
		t.Error("after a minute", status)
	}
	if status, _ := redeem(t, v.login, right(next())); status != 200 {
		t.Error("a new one", status)
	}
	for _, s := range []string{code, first, ticket} {
		if strings.Contains(v.log.String(), s) {
			t.Error("it is in the log")
		}
	}
}

// The two addresses do nothing of each other's.
func TestTheLoginGivesNoOrders(t *testing.T) {
	t.Parallel()
	v := vouches(t, Config{})
	order, _ := json.Marshal(vouchOrder{newTicket(), someone()})
	post := func(at, path, body string) int {
		t.Helper()
		r, _ := http.NewRequest("POST", at+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+testKey)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, path := range []string{vouchPath, codePath, redeemedPath, path, keysPath, peoplePath} {
		if s := post(v.login, path, string(order)); s != 404 {
			t.Error(path, s)
		}
	}
	if s := post(v.url, vouchPath, string(order)); s != 200 {
		t.Fatal(s)
	}
	for _, path := range []string{"/token", "/certs"} {
		if s := post(v.url, path, ""); s != 404 {
			t.Error(path, s)
		}
	}
	if err := NewClient(v.url, file(t, "another-key")).Vouch(t.Context(), newTicket(), someone()); err == nil {
		t.Error("with a wrong key")
	}
	// Without the setting there is no such order.
	e := start(t, "http://127.0.0.1:1", file(t, "x"))
	if s := post(e.url, vouchPath, string(order)); s != 404 {
		t.Error(s)
	}
}

func TestWhomItVouchesFor(t *testing.T) {
	t.Parallel()
	v := vouches(t, Config{})
	c := v.client(t)
	for what, n := range map[string]NewPerson{
		"a reserved name":    {"admin-1", "a@example.com", "A", "B"},
		"an ID":              {"11111111-2222-3333-4444-555555555555", "a@example.com", "A", "B"},
		"no address":         {"robin", "", "A", "B"},
		"no domain":          {"robin", "a@localhost", "A", "B"},
		"two addresses":      {"robin", "a@example.com,b@example.com", "A", "B"},
		"an address in caps": {"robin", "A@example.com", "A", "B"},
		"no first name":      {"robin", "a@example.com", "", "B"},
		"only a space":       {"robin", "a@example.com", "A", " "},
		"markup":             {"robin", "a@example.com", "<b>", "B"},
		"a line break":       {"robin", "a@example.com", "A\nB", "B"},
		"turned around":      {"robin", "a@example.com", "A", "B\u202e"},
		"too long":           {"robin", "a@example.com", "A", strings.Repeat("b", 101)},
	} {
		if err := c.Vouch(t.Context(), newTicket(), n); !errors.Is(err, ErrNotMade) {
			t.Error(what, err)
		}
	}
	ticket, n := newTicket(), someone()
	for range 3 { // a form that was sent twice
		if err := c.Vouch(t.Context(), ticket, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Vouch(t.Context(), ticket, someone()); err == nil {
		t.Error("one ticket for two people")
	}
	if len(v.recent) != 1 {
		t.Error("counted", len(v.recent))
	}
	ids := map[string]bool{}
	for range perDay - 1 {
		if err := c.Vouch(t.Context(), newTicket(), n); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range v.vouches {
		ids[v.id] = true
	}
	if len(ids) != perDay {
		t.Error("an identity was used twice", len(ids))
	}
	if err := c.Vouch(t.Context(), newTicket(), n); !errors.Is(err, ErrNotMade) {
		t.Error("the 101st", err)
	}
	if _, err := c.VouchCode(t.Context(), newTicket(), "a-nonce-of-the-login"); !errors.Is(err, ErrGone) {
		t.Error(err)
	}
	if _, err := c.Redeemed(t.Context(), newTicket()); !errors.Is(err, ErrGone) {
		t.Error(err)
	}
}

// Names and addresses are forgotten when one can't go on any more, also if nobody
// else comes. Whether the login was told outlasts them.
func TestWhoItWasIsForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(Config{}, slog.New(slog.DiscardHandler))
		o := vouchOrder{newTicket(), someone()}
		if status, res := g.vouch(t.Context(), o); status != http.StatusOK {
			t.Fatal(status, res)
		}
		look := func() vouch {
			synctest.Wait()
			g.mu.Lock()
			defer g.mu.Unlock()
			if v := g.vouches[o.Ticket]; v != nil {
				return *v
			}
			return vouch{}
		}
		code := "a code"
		g.mu.Lock()
		v := g.vouches[o.Ticket]
		v.redeemed, v.code, v.codeMade = true, sha256.Sum256([]byte(code)), time.Now().Add(VouchFor-time.Second)
		g.mu.Unlock()
		time.Sleep(VouchFor - time.Second)
		if look().person != o.Person {
			t.Error("forgotten too early")
		}
		time.Sleep(time.Second)
		if v := look(); v.person != (NewPerson{}) || !v.redeemed {
			t.Errorf("after ten minutes: %+v", v)
		}
		if _, ok := g.redeem(code); ok {
			t.Error("a code for nobody was redeemed")
		}
		if _, res := g.vouch(t.Context(), o); res.Result != gone {
			t.Error("the same order, too late:", res)
		}
		time.Sleep(rememberIt - VouchFor)
		synctest.Wait()
		if len(g.vouches) != 0 {
			t.Error("still there after an hour")
		}
	})
}

func TestNobodyIsVouchedForIfTheLoginDoesNotSay(t *testing.T) {
	t.Parallel()
	l := fake(t, nil, makes) // which has no list of accounts
	v := vouches(t, Config{URL: l.URL, PeopleClient: "people", PeopleSecretFile: file(t, "x")})
	n := someone()
	if err := v.client(t).Vouch(t.Context(), newTicket(), n); !errors.Is(err, ErrNotMade) || len(v.vouches) != 0 {
		t.Fatal(err)
	}
	v.cfg.URL = "http://127.0.0.1:1"
	v.Registrar.cfg.URL = v.cfg.URL
	if err := v.client(t).Vouch(context.WithoutCancel(t.Context()), newTicket(), n); !errors.Is(err, ErrNotMade) {
		t.Fatal(err)
	}
	if strings.Contains(v.log.String(), n.Email) {
		t.Error("the address is in the log")
	}
}

func TestKeysThatSign(t *testing.T) {
	t.Parallel()
	a, b := newKey(t), newKey(t)
	v := vouches(t, Config{VouchKeyFile: file(t, string(a)+string(b))})
	resp, err := http.Get(v.login + "/certs")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var all struct{ Keys []map[string]string }
	if json.NewDecoder(resp.Body).Decode(&all); len(all.Keys) != 2 || all.Keys[0]["kid"] == all.Keys[1]["kid"] || all.Keys[0]["d"] != "" {
		t.Fatal(all)
	}
	for what, f := range map[string]string{"nothing": "", "no key": "x", "another kind": string(other(t))} {
		if _, err := signKeys(file(t, f)); err == nil {
			t.Error(what)
		}
	}
}

func other(t *testing.T) []byte {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})
}
