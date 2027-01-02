package publisher

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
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
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar/keycloaktest"
)

const testInviteKey = "the-first-key-for-links-in-tests-0123456789"

// fakeRegistrar answers like the registrar, whose own tests have a real login.
type fakeRegistrar struct {
	sync.Mutex
	made   map[string]string // passwords by name
	orders int
	before func() // while an account is being made
	answer string // instead of the truth
}

func (f *fakeRegistrar) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	var o struct{ Username, Password string }
	json.NewDecoder(r.Body).Decode(&o)
	f.Lock()
	defer f.Unlock()
	f.orders++
	if f.before != nil {
		f.before()
	}
	switch {
	case f.answer != "":
		io.WriteString(rw, f.answer)
	case f.made[o.Username] != "" || o.Username == "anna":
		io.WriteString(rw, `{"result":"in use"}`)
	default:
		f.made[o.Username] = o.Password
		fmt.Fprintf(rw, `{"result":"made","id":"id-%s"}`, o.Username)
	}
}

// inviting is a publisher where anna and erin are creators, bob is a viewer, and
// dave and carl have accounts without a role. anna has the app todo.
func inviting(t *testing.T) (*env, *accesstest.Server, *fakeRegistrar) {
	t.Helper()
	e, s := setupRoles(t)
	f := &fakeRegistrar{made: map[string]string{}}
	rs := httptest.NewServer(f)
	t.Cleanup(rs.Close)
	e.cfg.InviteKeyFile, e.cfg.RegistrarURL, e.cfg.RegistrarKeyFile = filepath.Join(e.cfg.DataDir, "invite-key"), rs.URL, filepath.Join(e.cfg.DataDir, "registrar-key")
	e.key(testInviteKey)
	if err := os.WriteFile(e.cfg.RegistrarKeyFile, []byte(strings.Repeat("r", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	e.start()
	e.role(anna, access.Creator)
	e.role(erin, access.Creator)
	e.role(bob, access.Viewer)
	e.publish(anna, "todo")
	return e, s, f
}

// key replaces the key for links, or takes it away.
func (e *env) key(k string) {
	e.t.Helper()
	if k == "" {
		os.Remove(e.cfg.InviteKeyFile)
	} else if err := os.WriteFile(e.cfg.InviteKeyFile, []byte(k+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// link makes the app's link, or gets it, and returns its path.
func (e *env) link(app string, form ...string) string {
	e.t.Helper()
	change := "make"
	if form != nil {
		change = form[0]
	}
	status, text := e.browse(anna, "POST", "/apps/"+app+"/invite", url.Values{"change": {change}}, nil)
	m := regexp.MustCompile(`<pre data-copy="Copy link">https://console\.example\.com(/join/[^<]+)</pre>`).FindStringSubmatch(text)
	if status != 200 || m == nil {
		e.t.Fatal(status, text)
	}
	return m[1]
}

// as someone with an account, through the login. It doesn't open the link first.
func (e *env) joining(who as, method, link string) (int, string) {
	e.t.Helper()
	app, _, _ := strings.Cut(strings.TrimPrefix(link, joinPath), "/")
	var form url.Values
	if method == "POST" {
		form = url.Values{"app": {app}}
	}
	return e.browse(who, method, joiningPath, form, map[string]string{"Cookie": joinCookie + "=" + strings.TrimPrefix(link, joinPath)})
}

func (e *env) joins(who as, link string) {
	e.t.Helper()
	if status, text := e.joining(who, "GET", link); status != 200 || !strings.Contains(plainText(text), "Join as "+who.name) {
		e.t.Fatal(status, text)
	}
	if status, text := e.joining(who, "POST", link); status != 200 || !strings.Contains(text, "You can open ") {
		e.t.Fatal(status, text)
	}
}

func (e *env) staysOut(who as, link string, want *userError) {
	e.t.Helper()
	if status, text := e.joining(who, "POST", link); status != want.status || !strings.Contains(text, alert(want)) {
		e.t.Fatal(who, status, text)
	}
}

func alert(err *userError) string {
	return strings.ReplaceAll(capital(err.text), "'", "&#39;") + "."
}

var formIn = regexp.MustCompile(`name="form" value="([A-Z2-7]{26})"`)

// form is what the page for new people gives.
func (e *env) form(link string) string {
	e.t.Helper()
	status, text := e.browse(as{}, "GET", link+"/new", nil, nil)
	m := formIn.FindStringSubmatch(text)
	if status != 200 || m == nil {
		e.t.Fatal(status, text)
	}
	return m[1]
}

func (e *env) register(link, form, name string) (int, string) {
	e.t.Helper()
	return e.browse(as{}, "POST", link+"/new", url.Values{"form": {form}, "username": {name}}, nil)
}

var passwordIn = regexp.MustCompile(`<code>([A-Za-z0-9_-]{24})</code>`)

func (e *env) registers(link, form, name string) (password string) {
	e.t.Helper()
	status, text := e.register(link, form, name)
	m := passwordIn.FindStringSubmatch(text)
	if status != 200 || m == nil {
		e.t.Fatal(status, text)
	}
	return m[1]
}

func (e *env) refuses(link, name string, want *userError) {
	e.t.Helper()
	// Not through the page, which may refuse already.
	if status, text := e.register(link, rand.Text(), name); status != want.status || !strings.Contains(text, alert(want)) {
		e.t.Fatal(name, status, text)
	}
}

// expire lets the places that are held run out.
func (e *env) expire() {
	e.t.Helper()
	e.exec(`UPDATE joins SET taken = taken - 601`)
}

func (e *env) keep() {
	e.t.Helper()
	if err := e.p.keepJoins(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) states() (all []string) {
	e.t.Helper()
	rows, err := e.p.db.Query(`SELECT name || ' ' || state FROM joins ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		all = append(all, s)
	}
	return all
}

func (e *env) wantStates(want ...string) {
	e.t.Helper()
	if got := e.states(); !slices.Equal(got, want) {
		e.t.Fatal(got)
	}
}

// guests fills an app up to n guests.
func (e *env) guests(app string, n int) {
	e.t.Helper()
	e.exec(`INSERT INTO guests (app, user_id, rev, added) SELECT $1, 'id-many-' || g, 1, 1 FROM generate_series((SELECT count(*) + 1 FROM guests WHERE app = $1), $2::int) g`, app, n)
}

func TestJoiningWithAnAccount(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	if again := e.link("todo"); again != link {
		t.Fatal("another link")
	}

	// Looking changes nothing.
	before := e.count(`SELECT count(*) FROM audit`)
	resp, err := http.Get(e.url + link)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	c := resp.Cookies()
	if resp.StatusCode != 200 || len(c) != 1 || !c[0].HttpOnly || !c[0].Secure || c[0].SameSite != http.SameSiteLaxMode || c[0].Path != "/" || !strings.HasPrefix(c[0].Name, "__Host-") ||
		c[0].Value != strings.TrimPrefix(link, joinPath) || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "strict-origin" {
		t.Fatal(resp.StatusCode, c, resp.Header)
	}
	wantText(t, string(b), "anna invites you to todo", `href="/joining"`, `href="`+link+`/new"`)
	wantText(t, func() string { _, text := e.joining(dave, "GET", link); return plainText(text) }(), "Join as dave")
	if e.count(`SELECT count(*) FROM audit`) != before || e.count(`SELECT count(*) FROM joins`)+e.count(`SELECT count(*) FROM users WHERE id = 'id-dave'`) != 0 {
		t.Fatal("something changed")
	}
	e.wantIn("todo", anna)

	e.joins(dave, link) // had no role
	e.joins(bob, link)  // a viewer
	e.joins(erin, link) // a creator
	e.joins(dave, link) // again
	e.joins(anna, link) // its author
	e.wantIn("todo", anna, bob, dave, erin)
	if r := e.roles(); r[dave.id] != access.Viewer || r[bob.id] != access.Viewer || r[erin.id] != access.Creator {
		t.Fatal(r)
	}
	e.wantStates("dave done", "bob done", "erin done")
	if got := e.audited(inviteJoined); len(got) != 3 {
		t.Fatal(got)
	}
	if n := e.count(`SELECT count(*) FROM outbox WHERE message = 'dave joined todo through anna''s link, with the account they had. ID id-dave'`); n != 1 {
		t.Fatal(n)
	}
	e.same()

	wantText(t, e.page("/apps/todo/sharing"), "Joined through the link, ", "37 more people can join")
	wantText(t, e.must(anna, "list_apps", nil), "open invite link: 37 more")
	wantText(t, e.admin("GET", "/invites"), "todo", "anna", "id-anna")

	// carl is let in by hand, so nothing says that he came through the link.
	e.role(carl, access.Viewer)
	e.posted(anna, "todo", "change", "add", "who", carl.id)
	if text := e.page("/apps/todo/sharing"); strings.Count(text, "Joined through the link") != 3 {
		t.Fatal(text)
	}

	// Neither the database nor a log has the link.
	secret := link[strings.LastIndex(link, "/")+1:]
	e.noTrace(secret)
}

// noTrace looks through every table and the log.
func (e *env) noTrace(secrets ...string) {
	e.t.Helper()
	rows, err := e.p.db.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		tables = append(tables, s)
	}
	if !slices.Contains(tables, "joins") {
		e.t.Fatal(tables)
	}
	all := e.logged.String()
	if !strings.Contains(all, inviteJoined) {
		e.t.Fatal("the log isn't there")
	}
	for _, table := range tables {
		var text sql.NullString
		if err := e.p.db.QueryRow(`SELECT string_agg(x::text, ' ') FROM ` + table + ` x`).Scan(&text); err != nil {
			e.t.Fatal(err)
		}
		all += text.String
	}
	for _, s := range secrets {
		if s == "" || strings.Contains(all, s) {
			e.t.Fatalf("%q was kept", s)
		}
	}
}

func TestLinksThatDoNotWork(t *testing.T) {
	e, s, f := inviting(t)
	e.publish(erin, "chess")
	link := e.link("todo")
	e.joins(dave, link)

	var answer string
	broken := func(what, link string) {
		t.Helper()
		for _, path := range []string{link, link + "/new"} {
			status, text := e.browse(as{}, "GET", path, nil, nil)
			if answer == "" {
				answer = text
			}
			if status != 404 || text != answer || !strings.Contains(text, alert(errLink)) {
				t.Fatal(what, path, status, text)
			}
		}
		e.refuses(link, "zoe", errLink)
		e.staysOut(carl, link, errLink)
		if status, text := e.joining(carl, "GET", link); status != 404 {
			t.Fatal(what, status, text)
		}
	}
	works := func(link string) {
		t.Helper()
		if status, text := e.browse(as{}, "GET", link, nil, nil); status != 200 {
			t.Fatal(status, text)
		}
	}
	last := "A"
	if strings.HasSuffix(link, "A") {
		last = "E"
	}
	broken("one character", link[:len(link)-1]+last)
	broken("another app", strings.Replace(link, "todo", "chess", 1))
	broken("no app", strings.Replace(link, "todo", "nothing-here", 1))
	broken("not a name", strings.Replace(link, "todo", "%00", 1))
	broken("nothing", "/join/todo/x")
	works(link)

	next := func() string { t.Helper(); l := e.link("todo"); works(l); return l }
	was := link
	link = e.link("todo", "new")
	broken("replaced", was)
	works(link)
	e.browse(anna, "POST", "/apps/todo/invite", url.Values{"change": {"end"}}, nil)
	broken("ended", link)
	wantText(t, e.page("/apps/todo/sharing"), `name="change" value="make"><button class="button">Copy link</button>`)

	link = next()
	e.posted(anna, "todo", "change", "remove", "who", dave.id)
	broken("a guest removed", link)
	wantText(t, e.page("/apps/todo/sharing"), "The link has ended, because a guest was removed")
	wantText(t, e.must(anna, "list_apps", nil), "its invite link has ended, because a guest was removed")

	link = next()
	e.share("todo/add/bob")
	e.share("todo/remove/bob")
	broken("a guest removed by the operator", link)

	link = next()
	e.share("todo/add/bob")
	wantText(t, e.admin("POST", "/role/bob/none"), "links of these apps have ended", "todo")
	broken("the role of a guest taken away", link)
	wantText(t, e.page("/apps/todo/sharing"), "because the operator took the access of one of the guests away")

	link = next()
	wantText(t, e.admin("POST", "/invite-end/todo"), "done")
	broken("ended by the operator", link)

	link = next()
	e.posted(anna, "todo", "change", "everyone")
	e.posted(anna, "todo", "change", "invited")
	works(link) // that leaves it alone

	e.role(anna, access.Viewer)
	broken("the author is no creator", link)
	e.role(anna, access.Creator)
	works(link)

	e.guests("todo", maxGuests)
	broken("full", link)
	e.exec(`ALTER TABLE guests DISABLE TRIGGER guests_removed`)
	e.exec(`DELETE FROM guests WHERE user_id = 'id-many-40'`)
	e.exec(`ALTER TABLE guests ENABLE TRIGGER guests_removed`)
	works(link)

	e.must(anna, "delete_app", args{"app": "todo"})
	broken("deleted", link)
	e.publish(anna, "todo")
	broken("the name again", link)
	link = next()

	e.key("")
	for _, path := range []string{link, link + "/new"} {
		if status, text := e.browse(as{}, "GET", path, nil, nil); status != 503 || !strings.Contains(text, alert(errNoJoins)) {
			t.Fatal(status, text)
		}
	}
	e.staysOut(carl, link, errNoJoins)
	if text := e.page("/apps/todo/sharing"); strings.Contains(text, "nvite link") {
		t.Fatal(text)
	}
	e.refused(anna, "invite_link", args{"app": "todo"}, "switched off")
	e.key(testInviteKey)
	works(link)
	e.key("another-key-for-links-in-tests-0123456789")
	broken("a new key", link)
	link = next()

	all := "/"
	s.DropPath.Store(&all)
	s.Drop.Store(1 << 30)
	if status, text := e.browse(as{}, "GET", link, nil, nil); status != 503 || !strings.Contains(text, alert(errNoJoins)) {
		t.Fatal(status, text)
	}
	writes(s)
	if f.orders != 0 || e.count(`SELECT count(*) FROM joins WHERE user_id <> 'id-dave'`) != 0 {
		t.Fatal(f.orders, e.states())
	}
}

func TestWhoCannotJoin(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	e.role(bob, access.None)
	e.staysOut(bob, link, errAccount)
	// OpenFGA and the audit log disagree.
	if err := e.p.access.SetRole(t.Context(), carl.id, access.Viewer); err != nil {
		t.Fatal(err)
	}
	e.staysOut(carl, link, errAccount)
	e.role(carl, access.Viewer)
	e.joins(carl, link)

	// Whom the proxy didn't say.
	if status, _ := e.joining(as{}, "POST", link); status != 401 {
		t.Fatal(status)
	}
	// From another origin.
	for _, h := range []map[string]string{{"Origin": "https://evil.example.org", "Sec-Fetch-Site": "cross-site"}, {"Origin": "https://todo.apps.example.com", "Sec-Fetch-Site": ""}} {
		h["Cookie"] = joinCookie + "=" + strings.TrimPrefix(link, joinPath)
		if status, _ := e.browse(dave, "POST", joiningPath, url.Values{"app": {"todo"}}, h); status != 403 {
			t.Fatal(status)
		}
		if status, _ := e.browse(as{}, "POST", link+"/new", url.Values{"form": {e.form(link)}, "username": {"zoe"}}, h); status != 403 {
			t.Fatal(status)
		}
	}
	// The page was about another app than the link that was opened last.
	if status, _ := e.browse(dave, "POST", joiningPath, url.Values{"app": {"chess"}}, map[string]string{"Cookie": joinCookie + "=" + strings.TrimPrefix(link, joinPath)}); status != 400 {
		t.Fatal(status)
	}
	// Who the headers say one is counts for nothing without a login: a new account is still a new person's.
	status, text := e.browse(anna, "POST", link+"/new", url.Values{"form": {e.form(link)}, "username": {"zoe"}}, nil)
	if status != 200 {
		t.Fatal(status, text)
	}
	e.wantIn("todo", anna, carl)
	if r := e.roles(); r["id-zoe"] != access.Viewer || r[bob.id] != "" || r[dave.id] != "" {
		t.Fatal(r)
	}
}

func TestTheLastPlace(t *testing.T) {
	e, _, f := inviting(t)
	link := e.link("todo")
	e.guests("todo", maxGuests-1)
	forms := []string{e.form(link), e.form(link)}
	got := make(chan int, 4)
	for i, name := range []string{"zoe", "yuri"} {
		go func() { status, _ := e.register(link, forms[i], name); got <- status }()
	}
	for _, who := range []as{dave, carl} {
		go func() { status, _ := e.joining(who, "POST", link); got <- status }()
	}
	in := 0
	for range 4 {
		if <-got == 200 {
			in++
		}
	}
	if n := e.count(`SELECT count(*) FROM guests`); in != 1 || n != maxGuests || f.orders > 1 {
		t.Fatal(in, n, f.orders)
	}
}

func TestNewPeople(t *testing.T) {
	e, _, f := inviting(t)
	link := e.link("todo")
	form := e.form(link)
	password := e.registers(link, form, "Zoe ")
	if f.made["zoe"] != password || len(password) != 24 {
		t.Fatal(f.made)
	}
	zoe := as{"id-zoe", "zoe"}
	if _, ok, err := e.p.access.MayOpen(t.Context(), zoe.id, "todo"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n := e.count(`SELECT count(*) FROM outbox WHERE message = 'zoe joined todo through anna''s link, with a new account. ID id-zoe'`); n != 1 {
		t.Fatal(n)
	}

	// Again, as by a reload: the same page.
	if again := e.registers(link, form, "zoe"); again != password || f.orders != 1 {
		t.Fatal(again, f.orders)
	}
	e.wantStates("zoe done")
	if status, _ := e.register(link, form, "yuri"); status != 400 {
		t.Fatal(status)
	}
	// Someone else who wants the name.
	status, text := e.register(link, e.form(link), "zoe")
	if status != 400 || !strings.Contains(text, "in use") || strings.Contains(text, password) || formIn.FindString(text) == "" {
		t.Fatal(status, text)
	}
	e.wantStates("zoe done")
	for _, name := range []string{"admin", "ab", "1st", "0b5d2c1e-1111-4222-8333-444455556666", "a b", "zoë", "<b>x</b>"} {
		if status, text := e.register(link, e.form(link), name); status != 400 || strings.Contains(text, "<b>x") || formIn.FindString(text) == "" {
			t.Fatal(name, status, text)
		}
	}
	if f.orders != 2 {
		t.Fatal(f.orders)
	}
	e.registers(link, e.form(link), "yuri")

	e.exec(`UPDATE joins SET taken = taken - 601`)
	if status, text := e.register(link, form, "zoe"); status != errOver.status || strings.Contains(text, password) {
		t.Fatal(status, text)
	}
	secret := link[strings.LastIndex(link, "/")+1:]
	e.noTrace(secret, password, form)
	wantText(t, e.admin("POST", "/role/zoe/creator"), "TAKE IT OUT OF THE GROUP")
	if text := e.admin("POST", "/role/bob/creator"); strings.Contains(text, "GROUP") {
		t.Fatal(text)
	}
	e.same()
}

func TestTheSameFormAtOnce(t *testing.T) {
	e, _, f := inviting(t)
	link := e.link("todo")
	form := e.form(link)
	var tapping sync.WaitGroup
	for range 4 {
		tapping.Go(func() {
			if status, text := e.register(link, form, "zoe"); status != 200 && !strings.Contains(text, "Almost there") {
				t.Error(status, text)
			}
		})
	}
	tapping.Wait()
	e.registers(link, form, "zoe")
	if f.orders != 1 || e.count(`SELECT count(*) FROM guests`) != 1 {
		t.Fatal(f.orders)
	}
}

func TestFortyInADay(t *testing.T) {
	e, _, f := inviting(t)
	e.publish(anna, "chess")
	links := []string{e.link("todo"), e.link("chess")}
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-anna', 'todo', 'invite.tried', 'x' FROM generate_series(1, 37)`)
	got := make(chan int, 6)
	for i := range 6 {
		go func() {
			status, _ := e.register(links[i%2], rand.Text(), fmt.Sprintf("zoe-%d", i))
			got <- status
		}()
	}
	in := 0
	for range 6 {
		if <-got == 200 {
			in++
		}
	}
	if in != 3 || f.orders != 3 {
		t.Fatal(in, f.orders)
	}
	status, text := e.register(links[0], e.form(links[0]), "yuri")
	if status != 503 || !strings.Contains(text, alert(errNewOnly)) {
		t.Fatal(status, text)
	}
	if n := e.count(`SELECT count(*) FROM outbox WHERE message = 'anna reached a limit: new accounts through invite links'`); n != 1 {
		t.Fatal(n)
	}
	e.joins(dave, links[0]) // has an account
	// It is the author's, so deleting the app doesn't help.
	e.must(anna, "delete_app", args{"app": "chess"})
	e.publish(anna, "chess")
	e.refuses(e.link("chess"), "yuri", errNewOnly)
}

func TestWhenTheRegistrarFails(t *testing.T) {
	e, _, f := inviting(t)
	link := e.link("todo")
	places := func(want int) {
		t.Helper()
		if n, err := room(t.Context(), e.p.db, "todo"); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	f.answer = `{"result":"failed","why":"the login is away"}`
	form := e.form(link)
	if status, text := e.register(link, form, "zoe"); status != 503 || !strings.Contains(text, alert(errNewOnly)) {
		t.Fatal(status, text)
	}
	places(40)
	e.wantStates()
	f.answer = ""
	e.registers(link, form, "zoe") // the same form
	places(39)

	// The answer is lost.
	f.answer = `<html>bad gateway</html>`
	form = e.form(link)
	if status, _ := e.register(link, form, "yuri"); status != 503 {
		t.Fatal(status)
	}
	places(38)
	e.keep()
	e.wantStates("zoe done", "yuri ordered")
	wantText(t, e.admin("GET", "/invites"), "yuri", "an account is being made")
	if status, text := e.register(link, form, "yuri"); status != 503 || !strings.Contains(text, "Almost there") {
		t.Fatal(status, text)
	}
	e.expire()
	places(39)
	e.keep()
	e.keep()
	e.wantStates("zoe done", "yuri lost")
	if n := e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'Making the account yuri for todo%'`); n != 1 {
		t.Fatal(n)
	}
	if status, _ := e.register(link, form, "yuri"); status != 400 {
		t.Fatal(status)
	}

	// It takes too long.
	f.answer = ""
	f.before = func() { e.expire() }
	e.refuses(link, "xena", errNoJoins)
	e.wantStates("zoe done", "yuri lost", "xena lost")
	if r := e.roles(); r["id-xena"] != "" {
		t.Fatal(r)
	}
	places(39)

	// There is none. People with an account still join.
	f.before = nil
	e.cfg.RegistrarURL = ""
	e.start()
	wantText(t, func() string { _, text := e.browse(as{}, "GET", link, nil, nil); return text }(), "can’t be made right now")
	e.refuses(link, "wim", errNewOnly)
	e.joins(dave, link)
}

// What happens while the account is being made.
func TestBetweenOrderAndAccount(t *testing.T) {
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
		"deleted": {func(e *env) { e.must(anna, "delete_app", args{"app": "todo"}) }, errLink},
		"the name again": {func(e *env) {
			e.must(anna, "delete_app", args{"app": "todo"})
			e.publish(anna, "todo")
			e.link("todo")
		}, errLink},
		"the author no creator":     {func(e *env) { e.role(anna, access.Viewer) }, errLink},
		"the author without a role": {func(e *env) { e.role(anna, access.None) }, errLink},
		"none":                      {func(e *env) { e.role(as{"id-zoe", "zoe"}, access.None) }, errNoJoins},
		"creator":                   {func(e *env) { e.role(as{"id-zoe", "zoe"}, access.Creator) }, errNoJoins},
	} {
		t.Run(what, func(t *testing.T) {
			e, _, f := inviting(t)
			link := e.link("todo")
			f.before = func() { c.do(e) }
			e.refuses(link, "zoe", c.want)
			if e.count(`SELECT count(*) FROM guests`) != 0 || e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'The account zoe was made%'`) != 1 {
				t.Fatal(e.states())
			}
			e.wantStates("zoe lost")
			want := map[string]access.Role{"creator": access.Creator}[what]
			if r := e.roles(); r["id-zoe"] != want {
				t.Fatal(r)
			}
		})
	}
}

// Someone who has an account, and what happened since their role was looked up.
func TestTheRoleChangesWhileJoining(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	app, secret, _ := strings.Cut(strings.TrimPrefix(link, joinPath), "/")
	_, l, err := e.p.findLink(t.Context(), app, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []access.Role{access.None, access.Creator} {
		who := as{"id-" + string(r), string(r)}
		s, err := e.p.mayJoin(t.Context(), who.id)
		if err != nil || !s.needs {
			t.Fatal(s, err)
		}
		e.role(who, r)
		if err := e.p.join(t.Context(), l, User{who.id, who.name}, s, 0); err != error(errNoJoins) {
			t.Fatal(err)
		}
		if got := e.roles()[who.id]; got != r && !(r == access.None && got == "") {
			t.Fatal(got)
		}
	}
	e.wantIn("todo", anna)
}

// Being a guest is recorded, and the role isn't there yet.
func TestBetweenRecordAndRole(t *testing.T) {
	e, s, _ := inviting(t)
	e.publish(erin, "chess")
	link := e.link("todo")
	wait := func(who ...as) {
		t.Helper()
		noWrites(s)
		for _, w := range who {
			e.staysOut(w, link, errAlmost)
			e.staysOut(w, link, errAlmost)
		}
		writes(s)
	}
	wait(dave)
	e.wantStates("dave recorded")
	e.wantIn("todo", anna)
	wantText(t, e.admin("GET", "/invites"), "waits for the role")
	e.keep()
	if _, _, err := e.p.copyAccess(t.Context(), "todo"); err != nil {
		t.Fatal(err)
	}
	e.wantStates("dave done")
	e.wantIn("todo", anna, dave)

	x, y := as{"id-x", "xena"}, as{"id-y", "yuri"}
	wait(x, y)
	e.role(x, access.None)
	e.role(y, access.Creator)
	link = e.link("todo") // x was a guest, so theirs has ended
	e.keep()
	e.wantStates("dave done", "xena closed", "yuri closed")
	if r := e.roles(); r[x.id] != "" || r[y.id] != access.Creator {
		t.Fatal(r)
	}
	e.staysOut(x, link, errAccount)
	e.joins(y, link)
	if r := e.roles(); r[y.id] != access.Creator {
		t.Fatal(r)
	}

	// Another copy finishes it, and nobody needs to come back for it.
	z := as{"id-z", "zoe"}
	wait(z)
	e.start()
	e.keep()
	if _, ok, err := e.p.access.MayOpen(t.Context(), z.id, "todo"); err != nil || !ok {
		if _, _, err := e.p.copyAccess(t.Context(), "todo"); err != nil {
			t.Fatal(err)
		}
		if _, ok, err = e.p.access.MayOpen(t.Context(), z.id, "todo"); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	e.same()
}

func TestLinksAfterARestore(t *testing.T) {
	e, s, _ := inviting(t)
	link := e.link("todo")
	noWrites(s)
	e.staysOut(dave, link, errAlmost)
	writes(s)
	restore := e.backupRecord()
	e.role(dave, access.None) // which the backup doesn't know
	e.browse(anna, "POST", "/apps/todo/invite", url.Values{"change": {"end"}}, nil)

	e.key("") // before the publisher starts
	restore()
	e.start()
	e.keep()
	e.wantStates("dave recorded")
	e.staysOut(carl, link, errNoJoins)
	e.role(dave, access.None)
	e.key("another-key-for-links-in-tests-0123456789")
	e.keep()
	e.wantStates("dave lost")
	if n := e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'dave joined todo, but the key%'`); n != 1 {
		t.Fatal(n)
	}
	e.staysOut(carl, link, errLink)
	link = e.link("todo")
	e.staysOut(dave, link, errAccount)
	e.joins(carl, link)
	if r := e.roles(); r[dave.id] != "" || r[carl.id] != access.Viewer {
		t.Fatal(r)
	}
}

// The registrar made an account, whatever came of joining.
func TestTheRegistrarsAccountsAreKnown(t *testing.T) {
	e, _, f := inviting(t)
	link := e.link("todo")
	f.before = func() { e.admin("POST", "/invite-end/todo") }
	e.refuses(link, "zoe", errLink)
	f.before, f.answer = nil, "<html>" // the login's answer was lost
	e.refuses(e.link("todo"), "yuri", errNewOnly)
	for _, name := range []string{"zoe", "yuri"} {
		// The operator gives them a password, and they join with their account.
		e.joins(as{"id-" + name, name}, e.link("todo"))
		wantText(t, e.admin("POST", "/role/id-"+name+"/creator"), "TAKE IT OUT OF THE GROUP")
	}
	e.joins(dave, e.link("todo"))
	if text := e.admin("POST", "/role/"+dave.id+"/creator"); strings.Contains(text, "GROUP") {
		t.Fatal(text)
	}
}

func TestSharingLeavesHeldPlaces(t *testing.T) {
	e, _, f := inviting(t)
	link := e.link("todo")
	e.guests("todo", maxGuests-1)
	f.before = func() {
		if _, err := e.p.Share(t.Context(), User{anna.id, anna.name}, "todo", false, bob.id, byConsole); err == nil || !strings.Contains(err.Error(), "held for people") {
			t.Error(err)
		}
	}
	e.registers(link, e.form(link), "zoe")
}

func TestJoiningTwiceAtOnce(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if status, text := e.joining(bob, "POST", link); status != 200 {
				t.Error(status, text)
			}
		})
	}
	wg.Wait()
	e.wantStates("bob done")
	if n := e.count(`SELECT count(*) FROM outbox WHERE event = 'invite.joined'`); n != 1 {
		t.Fatal(n)
	}
}

// A release from before there were links only writes this into the audit log.
func TestNoneByAnOlderRelease(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	e.joins(dave, link)
	if err := inTx(t.Context(), e.p.db, func(tx *sql.Tx) error {
		if err := e.p.audit(t.Context(), tx, operator, "", roleChanged, bob.id+" none", ""); err != nil { // no guest
			return err
		}
		return e.p.audit(t.Context(), tx, operator, "", roleChanged, dave.id+" viewer", "")
	}); err != nil {
		t.Fatal(err)
	}
	if e.link("todo") != link {
		t.Fatal("ended")
	}
	if err := inTx(t.Context(), e.p.db, func(tx *sql.Tx) error {
		return e.p.audit(t.Context(), tx, operator, "", roleChanged, dave.id+" none", "")
	}); err != nil {
		t.Fatal(err)
	}
	e.staysOut(carl, link, errLink)
}

// Each reason why a page fails: the link is in none of what is logged.
func TestTheLogWhenPagesFail(t *testing.T) {
	e, s, f := inviting(t)
	link := e.link("todo")
	forms := []string{e.form(link), e.form(link)}
	f.answer = `{"result":"failed","why":"away"}`
	e.register(link, forms[0], "zoe")
	f.answer = "<html>"
	e.register(link, forms[1], "yuri")
	noWrites(s)
	e.joining(carl, "POST", link)
	writes(s)
	e.exec(`ALTER TABLE invites RENAME TO invites_away`)
	e.browse(as{}, "GET", link, nil, nil)
	e.browse(as{}, "GET", link+"/new", nil, nil)
	e.joining(dave, "GET", link)
	e.joining(dave, "POST", link)
	e.exec(`ALTER TABLE invites_away RENAME TO invites`)
	for _, pattern := range []string{"GET /join/{app}/{secret}", "GET /join/{app}/{secret}/new", "POST /join/{app}/{secret}/new", "GET /joining", "POST /joining"} {
		if !strings.Contains(e.logged.String(), `"page":"`+pattern+`"`) && !strings.Contains(e.logged.String(), `page="`+pattern+`"`) {
			t.Error("didn't fail:", pattern)
		}
	}
	e.noTrace(link[strings.LastIndex(link, "/")+1:], forms[0], forms[1])
}

// Whether a name could be had isn't told to who has no link that works.
func TestABadNameOnADeadLink(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	e.admin("POST", "/invite-end/todo")
	for _, name := range []string{"x y", "anna", "zoe"} {
		e.refuses(link, name, errLink)
	}
}

// The account is being made when the browser goes away.
func TestTheBrowserLeaves(t *testing.T) {
	e, _, f := inviting(t)
	app, secret, _ := strings.Cut(strings.TrimPrefix(e.link("todo"), joinPath), "/")
	ctx, cancel := context.WithCancel(t.Context())
	f.before = cancel
	if _, soon, err := e.p.JoinNew(ctx, app, secret, rand.Text(), "zoe"); err != nil || soon {
		t.Fatal(soon, err)
	}
	e.wantStates("zoe done")
}

func TestAnotherKeyMeanwhile(t *testing.T) {
	e, s, f := inviting(t)
	link := e.link("todo")
	form := e.form(link)
	e.registers(link, form, "zoe")
	noWrites(s)
	e.staysOut(dave, link, errAlmost)
	writes(s)
	e.key("another-key-for-links-in-tests-0123456789")
	if status, text := e.register(link, form, "zoe"); status != errOver.status || passwordIn.MatchString(text) {
		t.Fatal(status, text)
	}
	if err := e.p.finish(t.Context(), guestJoins, int64(e.count(`SELECT id FROM joins WHERE state = 'recorded'`))); err == nil || e.roles()[dave.id] != "" {
		t.Fatal(err, e.roles())
	}
	if status, _ := e.register(e.link("todo"), "not-one-of-ours", "yuri"); status != 400 || f.made["yuri"] != "" {
		t.Fatal(status)
	}
}

func TestInviteLinkTool(t *testing.T) {
	e, _, _ := inviting(t)
	text := e.must(anna, "invite_link", args{"app": "todo"})
	wantText(t, text, "https://console.example.com"+e.link("todo"), "Whoever has this link can join todo", "40 more people")
	if other := e.must(anna, "invite_link", args{"app": "todo", "new": true}); other == text {
		t.Fatal("the same")
	}
	if text := e.must(anna, "list_apps", nil); strings.Contains(text, joinPath) {
		t.Fatal(text)
	}
	e.joins(bob, e.link("todo"))
	wantText(t, e.must(anna, "restrict_app", args{"app": "todo", "person": "bob"}), "Its invite link has ended, because a guest was removed")
	if text := e.must(anna, "restrict_app", args{"app": "todo", "invite_only": true}); strings.Contains(text, "has ended") {
		t.Fatal("old news: ", text)
	}
	e.refused(anna, "invite_link", args{"app": "todo", "end": true}, "no invite link")
	e.must(anna, "invite_link", args{"app": "todo"})
	wantText(t, e.must(anna, "invite_link", args{"app": "todo", "end": true}), "has ended")
	e.refused(erin, "invite_link", args{"app": "todo"}, "you have no app called")
	for _, change := range []string{"make", "new", "end"} {
		for _, who := range []as{erin, bob, dave} {
			if status, _ := e.browse(who, "POST", "/apps/todo/invite", url.Values{"change": {change}}, nil); status < 400 {
				t.Fatal(who, change, status)
			}
		}
	}
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-anna', 'todo', 'invite.made', 'x' FROM generate_series(1, 50)`)
	e.refused(anna, "invite_link", args{"app": "todo"}, "the most for one person")
}

// The whole way, with the registrar and a real login.
func TestFromTheLinkToAnAccount(t *testing.T) {
	kc := keycloaktest.New(t)
	e, _, _ := inviting(t)
	r := registrar.New(registrar.Config{URL: kc.URL, Realm: keycloaktest.Realm, ClientID: keycloaktest.ClientID, SecretFile: kc.SecretFile,
		Group: keycloaktest.Group, KeyFile: e.cfg.RegistrarKeyFile}, slog.New(slog.NewJSONHandler(e.logged, nil)))
	rs := httptest.NewServer(r.Handler())
	t.Cleanup(rs.Close)
	e.cfg.RegistrarURL = rs.URL
	e.start()
	link := e.link("todo")
	name := keycloaktest.Name()
	password := e.registers(link, e.form(link), name)
	id := ""
	if err := e.p.db.QueryRow(`SELECT user_id FROM joins`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.p.access.MayOpen(t.Context(), id, "todo"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	b := kc.Open(t)
	b.Send("username", name, "password", password)
	if !b.Asks("password-new") {
		t.Fatal("the one-time password doesn't lead to choosing one")
	}

	// The operator disables it instead of deleting it, so the name stays theirs.
	kc.Do(t, kc.Admin(t), "PUT", "/users/"+id, map[string]any{"enabled": false})
	status, text := e.register(link, e.form(link), name)
	if status != 400 || !strings.Contains(text, "in use") {
		t.Fatal(status, text)
	}
	e.noTrace(password, link[strings.LastIndex(link, "/")+1:])
}

// Without a login the proxy lets nothing through for these pages but their own
// addresses and /console.css.
func TestThePagesOfALinkLoadOnlyWhatIsThere(t *testing.T) {
	e, _, _ := inviting(t)
	link := e.link("todo")
	loads := regexp.MustCompile(`(?:src|<link[^>]* href)="([^"]*)"|<script|url\(|@import`)
	check := func(status int, text string) {
		t.Helper()
		if got := loads.FindAllStringSubmatch(text, -1); len(got) != 1 || got[0][1] != console.JoinStyles {
			t.Errorf("%d: %q", status, got)
		}
		for _, menu := range []string{"/connect", "/operator", "<nav"} {
			if strings.Contains(text, menu) {
				t.Errorf("%d has %q", status, menu)
			}
		}
	}
	check(e.browse(as{}, "GET", link, nil, nil))
	check(e.browse(as{}, "GET", link+"/new", nil, nil))
	check(e.register(link, e.form(link), "x"))
	check(e.browse(as{}, "GET", link+"x", nil, nil))
	// This one needs the login, so it can load the script as well.
	status, text := e.joining(dave, "GET", link)
	ours := `<script type="module" src="` + console.Asset("console.js") + `"></script>`
	if strings.Count(text, ours) != 1 {
		t.Error("the page of someone who has an account doesn't load the script")
	}
	check(status, strings.Replace(text, ours, "", 1))
	check(e.joining(dave, "POST", link))
	check(e.register(link, e.form(link), "zoe"))
	status, styles := e.browse(as{}, "GET", console.JoinStyles, nil, nil)
	if status != 200 || !strings.Contains(styles, ".button") || loads.MatchString(styles) {
		t.Error(status, loads.FindAllString(styles, -1))
	}
}
