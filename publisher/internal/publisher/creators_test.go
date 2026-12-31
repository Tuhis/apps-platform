package publisher

import (
	"crypto/rand"
	"fmt"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

// invitingCreators is inviting, with olga as an operator.
func invitingCreators(t *testing.T) (*env, *accesstest.Server, *fakeRegistrar) {
	t.Helper()
	e, s, f := inviting(t)
	e.visit(olga)
	e.admin("POST", "/operator/id-olga/on")
	return e, s, f
}

var creatorLinkIn = regexp.MustCompile(`<pre data-copy>https://console\.example\.com(/join/-/[^<]+)</pre>`)

// creatorLink makes one as olga, and returns its path.
func (e *env) creatorLink(places int) string {
	e.t.Helper()
	status, to, text := e.send(olga, creatorLinksPage, url.Values{"places": {fmt.Sprint(places)}}, nil)
	if status != 303 || to != creatorLinksPage {
		e.t.Fatal(status, to, text)
	}
	_, text = e.browse(olga, "GET", creatorLinksPage, nil, nil)
	all := creatorLinkIn.FindAllStringSubmatch(text, -1)
	if all == nil {
		e.t.Fatal(text)
	}
	return all[len(all)-1][1]
}

func (e *env) becomes(who as, link string) {
	e.t.Helper()
	if status, text := e.joining(who, "GET", link); status != 200 || !strings.Contains(plainText(text), "Join as "+who.name) {
		e.t.Fatal(status, text)
	}
	if status, text := e.joining(who, "POST", link); status != 200 || !strings.Contains(text, "You can publish apps") || !strings.Contains(text, `href="https://console.example.com/connect"`) {
		e.t.Fatal(status, text)
	}
	if e.roles()[who.id] != access.Creator {
		e.t.Fatal(e.roles())
	}
}

func (e *env) wantCreatorStates(want ...string) {
	e.t.Helper()
	var got []string
	rows, err := e.p.db.Query(`SELECT name || ' ' || state FROM creator_joins ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		got = append(got, s)
	}
	if !slices.Equal(got, want) {
		e.t.Fatal(got)
	}
}

func TestANewCreator(t *testing.T) {
	e, _, f := invitingCreators(t)
	e.see("/operator/people", "Invite creators")
	if _, text := e.browse(olga, "GET", creatorLinksPage, nil, nil); !strings.Contains(text, `name="places" type="number" inputmode="numeric" min="1" max="10" value="1"`) {
		t.Fatal(text)
	}
	link := e.creatorLink(1)
	before := e.count(`SELECT count(*) FROM audit`)
	if status, text := e.browse(as{}, "GET", link, nil, nil); status != 200 || !strings.Contains(plainText(text), "olga invites you to make apps here") {
		t.Fatal(status, text)
	}
	form := e.form(link)
	if e.count(`SELECT count(*) FROM audit`) != before || e.count(`SELECT count(*) FROM creator_joins`) != 0 {
		t.Fatal("looking changed something")
	}
	password := e.registers(link, form, "zoe")
	zoe := as{"id-zoe", "zoe"}
	if f.made["zoe"] != password || e.roles()[zoe.id] != access.Creator {
		t.Fatal(f.made, e.roles())
	}
	e.must(zoe, "create_app", args{"name": "zoes"})
	if n := e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'zoe became a creator through olga''s link, with a new account. ID id-zoe. Take the account out of the group%'`); n != 1 {
		t.Fatal(e.news())
	}
	// The same form again, though the link is used up. Nobody else gets in.
	if again := e.registers(link, form, "zoe"); again != password || f.orders != 1 {
		t.Fatal(again, f.orders)
	}
	e.refuses(link, "yuri", errLink)
	e.staysOut(dave, link, errLink)
	e.see(creatorLinksPage, "1 of 1 used")
	wantText(t, e.admin("GET", "/creator-links"), "id-olga", "1 of 1")
	e.exec(`UPDATE creator_joins SET taken = taken - 601`)
	if status, text := e.register(link, form, "zoe"); status != errOver.status || strings.Contains(text, password) {
		t.Fatal(status, text)
	}
	e.wantCreatorStates("zoe done")
	e.role(erin, access.Viewer)
	e.joins(erin, e.link("todo")) // so that noTrace finds the log
	e.noTrace(link[strings.LastIndex(link, "/")+1:], password, form)
}

func TestCreatorsWhoHaveAnAccount(t *testing.T) {
	e, _, _ := invitingCreators(t)
	link := e.creatorLink(3)
	e.becomes(anna, link) // is one, and uses no place
	e.wantCreatorStates()
	e.becomes(dave, link) // had no role
	e.becomes(bob, link)  // a viewer
	e.becomes(dave, link) // again
	e.wantCreatorStates("dave done", "bob done")
	e.see(creatorLinksPage, "2 of 3 used")
	if text := strings.Join(e.news(), "; "); !strings.Contains(text, "bob became a creator through olga's link, with the account they had. ID id-bob") || strings.Contains(text, "out of the group") {
		t.Fatal(text)
	}
	// One whom an app's link brought.
	todo := e.link("todo")
	e.registers(todo, e.form(todo), "zoe")
	e.becomes(as{"id-zoe", "zoe"}, link)
	if text := strings.Join(e.news(), "; "); !strings.Contains(text, "ID id-zoe. Take the account out of the group") {
		t.Fatal(text)
	}

	// Whom the operator took something from.
	link = e.creatorLink(3)
	e.role(carl, access.Viewer)
	e.role(carl, access.None)
	e.staysOut(carl, link, errAccount)
	e.role(erin, access.Viewer)
	e.staysOut(erin, link, errAccount)
	if status, _ := e.joining(erin, "GET", link); status != 403 {
		t.Fatal(status)
	}
	if r := e.roles(); r[carl.id] != "" || r[erin.id] != access.Viewer {
		t.Fatal(r)
	}
}

func TestAsManyCreatorsAsItIsFor(t *testing.T) {
	e, _, f := invitingCreators(t)
	link := e.creatorLink(3)
	got := make(chan int, 8)
	for i := range 6 {
		go func() { status, _ := e.register(link, rand.Text(), fmt.Sprintf("zoe-%d", i)); got <- status }()
	}
	for _, who := range []as{dave, carl} {
		go func() { status, _ := e.joining(who, "POST", link); got <- status }()
	}
	in := 0
	for range 8 {
		if <-got == 200 {
			in++
		}
	}
	creators := 0
	for _, r := range e.roles() {
		if r == access.Creator {
			creators++
		}
	}
	if in != 3 || creators != 5 || f.orders > 3 { // with anna and erin
		t.Fatal(in, creators, f.orders)
	}

	for _, places := range []string{"0", "11", "-1", "", "x", "1.5", "99999999999999999999"} {
		if status, _, text := e.send(olga, creatorLinksPage, url.Values{"places": {places}}, nil); status != 400 || !strings.Contains(text, "1 to 10 accounts") {
			t.Fatal(places, status, text)
		}
	}
	if n := e.count(`SELECT count(*) FROM creator_links`); n != 1 {
		t.Fatal(n)
	}
	e.creatorLink(10)
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-olga', '', $1, 'x' FROM generate_series(1, 20)`, creatorLinkMade)
	if status, _, text := e.send(olga, creatorLinksPage, url.Values{"places": {"1"}}, nil); status != 400 || !strings.Contains(text, "the most for one person") {
		t.Fatal(status, text)
	}
}

func TestCreatorLinksThatDoNotWork(t *testing.T) {
	e, s, f := invitingCreators(t)
	_, dead := e.browse(as{}, "GET", "/join/todo/x", nil, nil)
	broken := func(what, link string) {
		t.Helper()
		for _, path := range []string{link, link + "/new"} {
			if status, text := e.browse(as{}, "GET", path, nil, nil); status != 404 || text != dead {
				t.Fatal(what, path, status, text)
			}
		}
		e.refuses(link, "yuri", errLink)
		e.refuses(link, "x y", errLink)
		e.staysOut(carl, link, errLink)
	}
	next := func() string {
		t.Helper()
		link := e.creatorLink(2)
		if status, text := e.browse(as{}, "GET", link, nil, nil); status != 200 {
			t.Fatal(status, text)
		}
		return link
	}
	id := func(link string) string { return fmt.Sprint(creatorLinkID(link[strings.LastIndex(link, "/")+1:])) }

	link, other := next(), next()
	last := "A"
	if strings.HasSuffix(link, "A") {
		last = "E"
	}
	broken("one character", link[:len(link)-1]+last)
	broken("another ID", strings.Replace(link, "/"+id(link)+".", "/"+id(other)+".", 1))
	broken("no such ID", strings.Replace(link, "/"+id(link)+".", "/999.", 1))
	broken("a high ID", "/join/-/9999999999.x")
	broken("no ID", "/join/-/x")
	broken("as an app's", strings.Replace(link, "/-/", "/todo/", 1))
	broken("an app's", strings.Replace(e.link("todo"), "/todo/", "/-/", 1))

	if status, to, text := e.send(olga, creatorLinksPage+"/"+id(link)+"/end", nil, nil); status != 303 || to != creatorLinksPage {
		t.Fatal(status, to, text)
	}
	broken("ended", link)
	if status, _, _ := e.send(olga, creatorLinksPage+"/"+id(link)+"/end", nil, nil); status != 400 {
		t.Fatal(status)
	}
	wantText(t, e.admin("POST", "/creator-link-end/"+id(other)), "done")
	broken("ended by command", other)

	link = next()
	if n := e.count(`SELECT count(*) FROM creator_links WHERE until - made BETWEEN 7*86400 - 7200 AND 7*86400 + 7200 AND made > $1`, time.Now().Add(-time.Hour).Unix()); n != 3 {
		t.Fatal("not for 7 days:", n)
	}
	e.exec(`UPDATE creator_links SET until = unixepoch()`)
	broken("run out", link)

	link = next()
	e.becomes(dave, link)
	e.see("/operator/people/id-dave/role", "through a link that is still open")
	wantText(t, e.admin("POST", "/role/dave/viewer"), "The link through which they became a creator has ended too.")
	broken("the role of one who joined taken away", link)
	link = next()
	e.becomes(bob, link)
	e.role(bob, access.None)
	broken("all taken away", link)

	link = next()
	e.admin("POST", "/operator/id-olga/off")
	broken("no operator", link)
	e.admin("POST", "/operator/id-olga/on")
	broken("an operator again", link)

	link = next()
	// Only OpenFGA knows, as after a restore.
	if err := e.p.access.SetOperator(t.Context(), olga.id, false); err != nil {
		t.Fatal(err)
	}
	broken("no operator for OpenFGA", link)
	if err := e.p.access.SetOperator(t.Context(), olga.id, true); err != nil {
		t.Fatal(err)
	}

	e.key("")
	e.refuses(link, "yuri", errNoJoins)
	e.staysOut(carl, link, errNoJoins)
	e.see(creatorLinksPage, "Invite links are switched off.")
	if status, _, _ := e.send(olga, creatorLinksPage, url.Values{"places": {"1"}}, nil); status != 503 {
		t.Fatal(status)
	}
	e.key("another-key-for-links-in-tests-0123456789")
	broken("a new key", link)
	e.see(creatorLinksPage, "It is of another key")
	link = next()
	all := "/"
	s.DropPath.Store(&all)
	s.Drop.Store(1 << 30)
	if status, _ := e.browse(as{}, "GET", link, nil, nil); status != 503 {
		t.Fatal(status)
	}
	writes(s)
	if f.orders != 0 {
		t.Fatal(f.orders)
	}
}

func TestOnlyItsMakerSeesACreatorLink(t *testing.T) {
	e, _, _ := invitingCreators(t)
	link := e.creatorLink(2)
	secret := link[strings.LastIndex(link, "/")+1:]
	e.admin("POST", "/operator/id-anna/on")
	status, text := e.browse(anna, "GET", creatorLinksPage, nil, nil)
	if status != 200 || strings.Contains(text, secret) || !strings.Contains(plainText(text), "by olga") {
		t.Fatal(status, text)
	}
	if text := e.admin("GET", "/creator-links"); strings.Contains(text, secret) || !strings.Contains(text, "0 of 2") {
		t.Fatal(text)
	}
	for _, who := range []as{erin, bob} {
		if status, _, _ := e.send(who, creatorLinksPage, url.Values{"places": {"1"}}, nil); status != 404 {
			t.Fatal(who, status)
		}
	}
	if status, _, _ := e.send(olga, creatorLinksPage, url.Values{"places": {"1"}}, map[string]string{"Sec-Fetch-Site": "same-site"}); status != 403 {
		t.Fatal(status)
	}
	if n := e.count(`SELECT count(*) FROM creator_links`); n != 1 {
		t.Fatal(n)
	}
	if got := e.news(); !slices.Contains(got, "olga (id-olga) made a link for two creators. It is creator link 1") {
		t.Fatal(got)
	}
	// Any operator can end it.
	if status, _, _ := e.send(anna, creatorLinksPage+"/1/end", nil, nil); status != 303 {
		t.Fatal(status)
	}
	e.refuses(link, "zoe", errLink)
}

// What happens while the account is being made.
func TestBetweenOrderAndCreator(t *testing.T) {
	zoe := as{"id-zoe", "zoe"}
	for what, c := range map[string]struct {
		do   func(e *env)
		want *userError
	}{
		"ended":        {func(e *env) { e.admin("POST", "/creator-link-end/1") }, errLink},
		"no operator":  {func(e *env) { e.admin("POST", "/operator/id-olga/off") }, errLink},
		"none":         {func(e *env) { e.role(zoe, access.None) }, errNoJoins},
		"viewer":       {func(e *env) { e.role(zoe, access.Viewer) }, errNoJoins},
		"took so long": {func(e *env) { e.exec(`UPDATE creator_joins SET taken = taken - 601`) }, errNoJoins},
	} {
		t.Run(what, func(t *testing.T) {
			e, _, f := invitingCreators(t)
			link := e.creatorLink(1)
			f.before = func() { c.do(e) }
			e.refuses(link, "zoe", c.want)
			e.wantCreatorStates("zoe lost")
			if r := e.roles()[zoe.id]; r == access.Creator {
				t.Fatal(r)
			}
			if n := e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'The account zoe was made for creator link 1%'`); n != 1 {
				t.Fatal(e.news())
			}
			e.visit(zoe)
			wantText(t, e.admin("POST", "/role/id-zoe/creator"), "TAKE IT OUT OF THE GROUP")
		})
	}
}

func TestACreatorsPlaceComesBack(t *testing.T) {
	e, _, f := invitingCreators(t)
	link := e.creatorLink(1)
	f.answer = `{"result":"failed","why":"the login is away"}`
	e.refuses(link, "zoe", errNewOnly)
	f.answer = ""
	if status, text := e.register(link, e.form(link), "anna"); status != 400 || !strings.Contains(text, "in use") {
		t.Fatal(status, text)
	}
	e.wantCreatorStates()
	f.answer = "<html>" // lost
	form := e.form(link)
	if status, _ := e.register(link, form, "yuri"); status != 503 {
		t.Fatal(status)
	}
	e.refuses(link, "zoe", errLink) // it is held
	e.see(creatorLinksPage, "yuri joins as a creator", "Their account is being made")
	wantText(t, e.admin("GET", "/creator-links"), "creator link 1", "yuri", "an account is being made")
	e.exec(`UPDATE creator_joins SET taken = taken - 601`)
	e.keep()
	e.wantCreatorStates("yuri lost")
	f.answer = ""
	e.registers(link, e.form(link), "zoe")

	// The limit is the one of all links of a person.
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-olga', '', $1, 'x' FROM generate_series(1, 40)`, inviteTried)
	e.refuses(e.creatorLink(1), "xena", errNewOnly)
}

// It is recorded that they are a creator, and OpenFGA doesn't know yet.
func TestBetweenRecordAndCreator(t *testing.T) {
	e, s, _ := invitingCreators(t)
	link := e.creatorLink(5)
	todo := e.link("todo")
	noWrites(s)
	for _, who := range []as{dave, bob, carl} {
		e.staysOut(who, link, errAlmost)
	}
	e.staysOut(dave, link, errAlmost)
	writes(s)
	e.staysOut(dave, todo, errAlmost) // nor does another link come between
	e.wantCreatorStates("dave recorded", "bob recorded", "carl recorded")
	e.role(carl, access.None)
	e.start() // another copy finishes it
	e.keep()
	e.wantCreatorStates("dave done", "bob done", "carl closed")
	if r := e.roles(); r[dave.id] != access.Creator || r[bob.id] != access.Creator || r[carl.id] != "" {
		t.Fatal(r)
	}
	e.refuses(link, "zoe", errLink) // it ended with carl's role

	// After a restore, only the operator knows whether they should have it.
	link = e.creatorLink(5)
	x := as{"id-x", "xena"}
	noWrites(s)
	e.staysOut(x, link, errAlmost)
	writes(s)
	e.key("another-key-for-links-in-tests-0123456789")
	e.keep()
	if n := e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'xena joined creator link 2, but the key%admin role id-x creator'`); n != 1 || e.roles()[x.id] != "" {
		t.Fatal(e.news(), e.roles())
	}
}

func TestTheSameCreatorFormAtOnce(t *testing.T) {
	e, _, f := invitingCreators(t)
	link := e.creatorLink(1)
	form := e.form(link)
	done := make(chan string, 4)
	for range 4 {
		go func() {
			status, text := e.register(link, form, "zoe")
			if status == 200 || strings.Contains(text, "Almost there") {
				text = ""
			}
			done <- text
		}()
	}
	for range 4 {
		if text := <-done; text != "" {
			t.Error(text)
		}
	}
	e.registers(link, form, "zoe")
	if status, _ := e.register(link, form, "yuri"); status != 400 {
		t.Fatal(status)
	}
	if f.orders != 1 {
		t.Fatal(f.orders)
	}

	// Someone who has an account taps twice.
	link = e.creatorLink(1)
	for range 4 {
		go func() {
			status, text := e.joining(dave, "POST", link)
			if status == 200 || strings.Contains(text, "Almost there") {
				text = ""
			}
			done <- text
		}()
	}
	for range 4 {
		if text := <-done; text != "" {
			t.Error(text)
		}
	}
	e.becomes(dave, link)
	e.wantCreatorStates("zoe done", "dave done")
}

// What the command says about links is true, and a failure is one for a script.
func TestAFailedRoleSaysWhatEnded(t *testing.T) {
	e, s, _ := invitingCreators(t)
	link := e.creatorLink(5)
	e.becomes(dave, link)
	e.joins(dave, e.link("todo"))
	none := func() (int, string) {
		rw := httptest.NewRecorder()
		e.p.AdminHandler().ServeHTTP(rw, httptest.NewRequest("POST", "/role/dave/none", nil))
		return rw.Code, rw.Body.String()
	}
	unlock, err := e.p.roleLock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	status, text := none()
	unlock()
	if status != 400 || !strings.Contains(text, "under way") || strings.Contains(text, "ended") {
		t.Fatal(status, text)
	}
	if status, text := e.browse(as{}, "GET", link, nil, nil); status != 200 {
		t.Fatal(status, text)
	}

	// Recorded, but OpenFGA doesn't take it: the links have ended.
	noWrites(s)
	status, text = none()
	writes(s)
	if status != 400 || !strings.Contains(text, "may not have become none") || !strings.Contains(text, "became a creator has ended") || !strings.Contains(text, "links of these apps have ended") {
		t.Fatal(status, text)
	}
	e.refuses(link, "zoe", errLink)
	if status, text := none(); status != 200 || strings.Contains(text, "ended") {
		t.Fatal(status, text)
	}
}
