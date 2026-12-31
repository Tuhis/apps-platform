package publisher

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

func (e *env) give(who as, n string) {
	e.t.Helper()
	if status, to, text := e.send(olga, "/operator/people/"+who.id+"/invites", url.Values{"invites": {n}}, nil); status != 303 || to != "/operator/people/"+who.id {
		e.t.Fatal(status, to, text)
	}
}

func (e *env) invitesPage(who as) string {
	e.t.Helper()
	status, text := e.browse(who, "GET", invitesPage, nil, nil)
	if status != 200 {
		e.t.Fatal(status, text)
	}
	return text
}

// invites makes a link as a creator, and returns its path.
func (e *env) invites(who as) string {
	e.t.Helper()
	if status, to, text := e.send(who, invitesPage, nil, nil); status != 303 || to != invitesPage {
		e.t.Fatal(status, to, text)
	}
	return creatorLinkIn.FindStringSubmatch(e.invitesPage(who))[1] // the newest is first
}

func (e *env) left(who as, want int) {
	e.t.Helper()
	if n := e.count(`SELECT invites FROM users WHERE id = '` + who.id + `'`); n != want {
		e.t.Fatalf("%s has %d invites left, not %d", who.name, n, want)
	}
}

func (e *env) noInvite(who as) {
	e.t.Helper()
	if status, _, text := e.send(who, invitesPage, nil, nil); status != 400 || !strings.Contains(plainText(text), "no invite left") {
		e.t.Fatal(status, text)
	}
}

func linkNumber(link string) string {
	return fmt.Sprint(creatorLinkID(link[strings.LastIndex(link, "/")+1:]))
}

func TestACreatorInvitesFriends(t *testing.T) {
	e, _, f := invitingCreators(t)
	// anna is a creator, and nobody has given her any.
	if text := e.invitesPage(anna); !strings.Contains(text, "You have no invites.") || strings.Contains(text, "<form") {
		t.Fatal(text)
	}
	e.noInvite(anna)
	e.give(anna, "2")
	if !slices.Contains(e.news(), "olga (id-olga) let anna (id-anna) invite 2 more to be creators, was 0") {
		t.Fatal(e.news())
	}
	first, second := e.invites(anna), e.invites(anna)
	e.noInvite(anna)
	e.left(anna, 2) // only held

	if status, text := e.browse(as{}, "GET", first, nil, nil); status != 200 || !strings.Contains(plainText(text), "anna invites you to make apps here") {
		t.Fatal(status, text)
	}
	form := e.form(first)
	password := e.registers(first, form, "zoe")
	zoe := as{"id-zoe", "zoe"}
	e.must(zoe, "create_app", args{"name": "zoes"})
	e.left(anna, 1)
	if n := e.count(`SELECT count(*) FROM outbox WHERE message LIKE 'zoe became a creator through an invite of anna, who can invite 1 more, with a new account. ID id-zoe. Take the account out of the group%'`); n != 1 {
		t.Fatal(e.news())
	}
	e.registers(first, form, "zoe") // the same form shows the same page, and costs nothing
	e.left(anna, 1)
	e.refuses(first, "yuri", errLink)
	e.staysOut(dave, first, errLink)
	e.noInvite(anna) // the other link holds it
	// She has none to hand on.
	e.left(zoe, 0)
	e.noInvite(zoe)

	e.becomes(erin, second) // is a creator, and uses nothing
	e.left(anna, 1)
	e.becomes(bob, second) // a viewer
	e.left(anna, 0)
	e.staysOut(dave, second, errLink)
	if text := plainText(e.invitesPage(anna)); !strings.Contains(text, "You have no invites left.") || !strings.Contains(text, "bob") || !strings.Contains(text, "zoe") {
		t.Fatal(text)
	}
	if text := plainText(e.invitesPage(erin)); strings.Contains(text, "bob") || strings.Contains(text, "zoe") {
		t.Fatal(text)
	}
	if f.orders != 1 {
		t.Fatal(f.orders)
	}
	e.see("/operator/people", "invited by anna")
	e.see("/operator/people/id-zoe", "Invited by anna")
	e.see("/operator/people/id-anna", "Joined through their links: bob , zoe")
	wantText(t, e.admin("GET", "/creator-invites"), "anna", "id-anna")
	e.role(carl, access.Viewer)
	e.joins(carl, e.link("todo")) // so that noTrace finds the log
	e.noTrace(first[strings.LastIndex(first, "/")+1:], password, form)
}

func TestNoMoreThanWasGiven(t *testing.T) {
	e, _, f := invitingCreators(t)
	e.give(anna, "2")
	made := make(chan int, 6)
	for range 6 {
		go func() { status, _, _ := e.send(anna, invitesPage, nil, nil); made <- status }()
	}
	ok := 0
	for range 6 {
		if <-made == 303 {
			ok++
		}
	}
	if n := e.count(`SELECT count(*) FROM creator_links`); ok != 2 || n != 2 {
		t.Fatal(ok, n)
	}
	// Many want the one place of a link.
	link := creatorLinkIn.FindStringSubmatch(e.invitesPage(anna))[1]
	got := make(chan int, 5)
	for i := range 4 {
		go func() { status, _ := e.register(link, rand.Text(), fmt.Sprintf("zoe-%d", i)); got <- status }()
	}
	go func() { status, _ := e.joining(dave, "POST", link); got <- status }()
	in := 0
	for range 5 {
		if <-got == 200 {
			in++
		}
	}
	if in != 1 || f.orders > 1 {
		t.Fatal(in, f.orders)
	}
	e.left(anna, 1)

	for _, n := range []string{"11", "-1", "", "x", "1.5", "99999999999999999999"} {
		if status, _, text := e.send(olga, "/operator/people/id-anna/invites", url.Values{"invites": {n}}, nil); status != 400 || !strings.Contains(text, "from 0 to 10") {
			t.Fatal(n, status, text)
		}
	}
	e.left(anna, 1)
	for _, who := range []as{bob, dave} { // no creators
		if status, _, _ := e.send(olga, "/operator/people/"+who.id+"/invites", url.Values{"invites": {"1"}}, nil); status != 400 {
			t.Fatal(who, status)
		}
	}
	if n := e.count(`SELECT count(*) FROM users WHERE invites > 0`); n != 1 {
		t.Fatal(n)
	}
	// The limit for a day holds here too.
	e.give(anna, "10")
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-anna', '', $1, 'x' FROM generate_series(1, 20)`, creatorLinkMade)
	if status, _, text := e.send(anna, invitesPage, nil, nil); status != 400 || !strings.Contains(text, "the most for one person") {
		t.Fatal(status, text)
	}
}

func TestAnInviteComesBack(t *testing.T) {
	e, _, f := invitingCreators(t)
	e.give(anna, "1")
	link := e.invites(anna)
	page := invitesPage + "/" + linkNumber(link) + "/end"
	if status, text := e.browse(anna, "GET", page, nil, nil); status != 200 || !strings.Contains(text, "End this invite link?") {
		t.Fatal(status, text)
	}
	// Neither another creator nor an operator's own page for invites can.
	for _, who := range []as{erin, olga} {
		if status, _ := e.browse(who, "GET", page, nil, nil); status == 200 {
			t.Fatal(who, status)
		}
		if status, _, _ := e.send(who, page, nil, nil); status == 303 {
			t.Fatal(who, status)
		}
	}
	if status, _, _ := e.send(anna, page, nil, map[string]string{"Sec-Fetch-Site": "same-site"}); status != 403 {
		t.Fatal(status)
	}
	if status, _ := e.browse(as{}, "GET", link, nil, nil); status != 200 {
		t.Fatal(status)
	}
	if status, _, text := e.send(anna, page, nil, nil); status != 303 {
		t.Fatal(status, text)
	}
	e.refuses(link, "zoe", errLink)

	link = e.invites(anna)
	e.exec(`UPDATE creator_links SET until = unixepoch()`)
	e.refuses(link, "zoe", errLink)

	// The registrar refuses, so the same link still works.
	link = e.invites(anna)
	f.Lock()
	f.answer = `{"result":"failed","why":"the login is away"}`
	f.Unlock()
	if status, _ := e.register(link, e.form(link), "zoe"); status == 200 {
		t.Fatal(status)
	}
	f.Lock()
	f.answer = ""
	f.Unlock()
	e.left(anna, 1)
	e.registers(link, e.form(link), "zoe")
	e.left(anna, 0)
}

func TestInvitesTakenAway(t *testing.T) {
	e, _, _ := invitingCreators(t)
	open := func(link string) {
		t.Helper()
		if status, text := e.browse(as{}, "GET", link, nil, nil); status != 200 {
			t.Fatal(status, text)
		}
	}
	closed := func(link string) {
		t.Helper()
		e.refuses(link, "yuri", errLink)
		e.staysOut(dave, link, errLink)
	}
	e.give(anna, "3")
	one, two := e.invites(anna), e.invites(anna)
	e.see("/operator/people/id-anna/invites", "Now 3, and 2 have an open link", "Below 2, all their open links end.")
	e.give(anna, "2")
	open(one)
	open(two)
	e.give(anna, "1")
	closed(one)
	closed(two)
	e.left(anna, 1)
	link := e.invites(anna)
	wantText(t, e.admin("POST", "/creator-invites/anna/0"), "anna (id-anna) may still invite 0, was 1", "these have ended: 1")
	closed(link)

	// Whoever is no creator any more has neither, also when they are one again.
	for _, role := range []access.Role{access.Viewer, access.None} {
		e.give(anna, "2")
		link = e.invites(anna)
		open(link)
		e.see("/operator/people/id-anna/role", "they also lose their invites")
		e.role(anna, role)
		closed(link)
		if status, _, _ := e.send(anna, invitesPage, nil, nil); status == 303 {
			t.Fatal(status)
		}
		e.role(anna, access.Creator)
		closed(link)
		e.left(anna, 0)
	}
	e.give(anna, "1")
	link = e.invites(anna)
	// Only OpenFGA knows, as after a restore.
	if err := e.p.access.SetRole(t.Context(), anna.id, access.Viewer); err != nil {
		t.Fatal(err)
	}
	closed(link)
	if err := e.p.access.SetRole(t.Context(), anna.id, access.Creator); err != nil {
		t.Fatal(err)
	}
	open(link)
	// Being an operator has nothing to do with it.
	e.admin("POST", "/operator/id-anna/on")
	e.admin("POST", "/operator/id-anna/off")
	open(link)
	// An operator can end any link.
	if status, _, _ := e.send(olga, creatorLinksPage+"/"+linkNumber(link)+"/end", nil, nil); status != 303 {
		t.Fatal(status)
	}
	closed(link)
	e.left(anna, 1)
}

func TestTheInviterKeepsTheirInvites(t *testing.T) {
	e, _, _ := invitingCreators(t)
	e.give(anna, "3")
	e.becomes(bob, e.invites(anna))
	link := e.invites(anna)
	e.see("/operator/people/id-bob/role", "anna invited them, and can still invite 2.")
	e.role(bob, access.None)
	e.left(anna, 2)
	e.staysOut(bob, link, errAccount)
	e.becomes(dave, link)
	e.left(anna, 1)
	e.give(anna, "0")
	e.see("/operator/people/id-dave/role", "anna invited them, and has no invites left.")

	// An operator's own link needs no invites, and still ends with a role.
	mine := e.creatorLink(2)
	e.becomes(carl, mine)
	e.role(carl, access.Viewer)
	e.refuses(mine, "yuri", errLink)
}

func TestBetweenInviteAndCreator(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(e *env)
	}{
		{"the number is set to 0", func(e *env) { e.give(anna, "0") }},
		{"the inviter becomes a viewer", func(e *env) { e.role(anna, access.Viewer) }},
		{"the inviter loses every role", func(e *env) { e.role(anna, access.None) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, f := invitingCreators(t)
			e.give(anna, "2")
			link := e.invites(anna)
			form := e.form(link)
			f.Lock()
			f.before = func() { c.do(e) }
			f.Unlock()
			if status, text := e.register(link, form, "zoe"); status != errLink.status {
				t.Fatal(status, text)
			}
			if r := e.roles()["id-zoe"]; r != "" {
				t.Fatal(r)
			}
			e.wantCreatorStates("zoe lost")
			e.left(anna, 0)
		})
	}
}

func TestWhoSeesTheRowForInvites(t *testing.T) {
	e, _, _ := invitingCreators(t)
	row := func(who as, want ...string) {
		t.Helper()
		status, text := e.browse(who, "GET", "/", nil, nil)
		if status != 200 || strings.Contains(text, `href="/invites"`) != (want != nil) {
			t.Fatal(who, status, text)
		}
		for _, w := range want {
			if !strings.Contains(plainText(text), w) {
				t.Fatal(who, w, plainText(text))
			}
		}
	}
	e.publish(anna, "poll")
	row(anna)
	row(erin) // has no app
	row(bob)
	e.give(anna, "2")
	e.give(erin, "1")
	row(anna, "Invite a friend", "You can invite 2")
	row(erin, "Invite a friend", "You can invite 1")
	link := e.invites(anna)
	row(anna, "You can invite 1 more")
	e.invites(anna)
	row(anna, "Your invites", "2 links wait for a friend")
	e.give(anna, "0")
	row(anna) // nobody joined
	e.give(anna, "1")
	link = e.invites(anna)
	row(anna, "1 link waits for a friend")
	e.becomes(dave, link)
	row(anna, "Your invites", "None left. 1 friend joined")
	row(dave)
	e.role(anna, access.Viewer)
	row(anna)

	// Who may not publish gets nothing there, nor makes a link.
	for _, who := range []as{bob, carl, anna} {
		if status, _ := e.browse(who, "GET", invitesPage, nil, nil); status == 200 {
			t.Fatal(who, status)
		}
		if status, _, _ := e.send(who, invitesPage, nil, nil); status == 303 {
			t.Fatal(who, status)
		}
	}
}

func TestInvitesWithoutTheKey(t *testing.T) {
	e, _, _ := invitingCreators(t)
	e.give(anna, "1")
	link := e.invites(anna)
	secret := link[strings.LastIndex(link, "/")+1:]
	// Nobody else is shown it: not an operator, nor an agent.
	if _, text := e.browse(olga, "GET", creatorLinksPage, nil, nil); strings.Contains(text, secret) || !strings.Contains(plainText(text), "from a creator’s invite") || !strings.Contains(plainText(text), "one more person") {
		t.Fatal(plainText(text))
	}
	if text := e.admin("GET", "/creator-links"); strings.Contains(text, secret) || !strings.Contains(text, "from an invite") {
		t.Fatal(text)
	}
	if text := e.must(anna, "list_apps", args{}); strings.Contains(strings.ToLower(text), "invite") && strings.Contains(text, "/join/-/") {
		t.Fatal(text)
	}
	if status, _, _ := e.send(anna, invitesPage, nil, map[string]string{"Sec-Fetch-Site": "same-site"}); status != 403 {
		t.Fatal(status)
	}
	e.key("")
	if text := e.invitesPage(anna); !strings.Contains(text, "Invite links are switched off.") || strings.Contains(text, "/join/-/") {
		t.Fatal(text)
	}
	if status, _, _ := e.send(anna, invitesPage, nil, nil); status != 503 {
		t.Fatal(status)
	}
	// A link of another key holds nothing.
	e.key("another-key-for-links-in-tests-0123456789")
	e.refuses(link, "zoe", errLink)
	link1 := link
	link = e.invites(anna)
	e.becomes(dave, link)
	e.left(anna, 0)
	// Should the old key come back, its link has no invite any more.
	e.key(testInviteKey)
	e.refuses(link1, "yuri", errLink)
	e.wantCreatorStates("dave done")
	e.left(anna, 0)
}
