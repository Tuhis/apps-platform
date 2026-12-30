package publisher

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

func (e *env) post(who as, app string, form ...string) (int, string) {
	e.t.Helper()
	v := url.Values{}
	for i := 0; i < len(form); i += 2 {
		v.Set(form[i], form[i+1])
	}
	return e.browse(who, "POST", "/apps/"+app+"/sharing", v, nil)
}

func (e *env) posted(who as, app string, form ...string) {
	e.t.Helper()
	if status, text := e.post(who, app, form...); status != 200 || !strings.Contains(text, sharingChanged) { // after the redirect
		e.t.Fatal(status, text)
	}
}

// sharers is a publisher where anna and erin are creators, bob and carl
// viewers, and dave nobody. Nobody has an app.
func sharers(t *testing.T) *env {
	t.Helper()
	e, _ := enforced(t)
	e.role(carl, access.Viewer)
	e.role(erin, access.Creator)
	e.visit(dave)
	return e
}

func TestANewAppIsItsAuthorsOnly(t *testing.T) {
	e := sharers(t)
	wantText(t, e.must(anna, "create_app", args{"name": "todo"}), "only the person themself", "https://console.example.com/apps/todo/sharing")
	text := e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	wantText(t, text, "Who can open todo now: only the person themself.", "they can ask you to share it")
	e.wantIn("todo", anna)
	e.posted(anna, "todo", "change", "add", "who", bob.id)
	e.wantIn("todo", anna, bob)
	text = e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch", "a", "b")})
	wantText(t, text, "the person, and these guests: bob.")

	// The name again: whatever it was before.
	e.must(anna, "share_app", args{"app": "todo", "everyone": true})
	e.wantIn("todo", anna, bob, carl, erin)
	e.must(anna, "delete_app", args{"app": "todo"})
	e.wantIn("todo")
	e.publish(anna, "todo")
	e.wantIn("todo", anna)
	e.same()
}

func TestSharingInTheConsole(t *testing.T) {
	e := sharers(t)
	e.publish(anna, "todo")
	page := func() string {
		t.Helper()
		return e.page("/apps/todo/sharing")
	}
	text := page()
	wantText(t, text, "Only its author.", `<option value="id-bob">bob</option>`, `<option value="id-carl">carl</option>`, `<option value="id-erin">erin</option>`)
	for _, not := range []string{"dave", `value="id-anna"`, "not in force", "Make it invite-only"} {
		if strings.Contains(text, not) {
			t.Fatal(not, text)
		}
	}
	e.posted(anna, "todo", "change", "add", "who", bob.id)
	e.wantIn("todo", anna, bob)
	if text = page(); strings.Contains(text, `<option value="id-bob">`) || !strings.Contains(text, "these guests: bob.") {
		t.Fatal(text)
	}
	wantText(t, e.page("/apps/todo/sharing?done="+url.QueryEscape(sharingChanged)), `role="status">Who can open it is changed.`)
	wantText(t, e.page("/apps/todo/sharing/everyone"), "now or later")
	e.wantIn("todo", anna, bob) // only a question
	e.posted(anna, "todo", "change", "everyone")
	e.wantIn("todo", anna, bob, carl, erin)
	wantText(t, page(), "Everyone who has access here", "Make it invite-only", "and the guests below")
	e.posted(anna, "todo", "change", "invited")
	e.wantIn("todo", anna, bob)
	e.posted(anna, "todo", "change", "remove", "who", bob.id)
	e.wantIn("todo", anna)
	want := []string{"id-anna: add id-bob in the console", "id-anna: everyone in the console", "id-anna: invited in the console", "id-anna: remove id-bob in the console"}
	if got := e.audited(accessChanged); !slices.Equal(got, want) {
		t.Fatal(got)
	}

	// Two people with one name are told apart.
	e.role(as{"id-carl2", "carl"}, access.Viewer)
	if text := page(); strings.Count(text, "carl, here since 20") != 2 {
		t.Fatal(text)
	}

	// Also while the operator has stopped the app.
	e.admin("POST", "/stop/todo")
	e.posted(anna, "todo", "change", "add", "who", bob.id)
	e.wantIn("todo", anna, bob)
}

func TestWhoMayShare(t *testing.T) {
	e := sharers(t)
	e.publish(anna, "todo")
	e.posted(anna, "todo", "change", "add", "who", bob.id)
	changes := len(e.audited(accessChanged))
	forms := [][]string{{"change", "everyone"}, {"change", "invited"}, {"change", "add", "who", carl.id}, {"change", "remove", "who", bob.id}}
	tools := map[string][]args{"share_app": {{"app": "todo", "everyone": true}, {"app": "todo", "person": "carl"}}, "restrict_app": {{"app": "todo", "invite_only": true}, {"app": "todo", "person": "bob"}}}
	refused := func(who as) {
		t.Helper()
		for _, form := range forms {
			if status, text := e.post(who, "todo", form...); status < 400 || strings.Contains(text, "bob") && who != bob {
				t.Fatal(who, form, status, text)
			}
		}
		for _, path := range []string{"/apps/todo/sharing", "/apps/todo/sharing/everyone"} {
			if status, text := e.browse(who, "GET", path, nil, nil); status < 400 || strings.Contains(text, "carl") && who != carl {
				t.Fatal(who, path, status, text)
			}
		}
		for tool, all := range tools {
			for _, a := range all {
				if status, code, message := e.raw(who, "tools/call", args{"name": tool, "arguments": a}); who == erin {
					e.refused(who, tool, a, "you have no app called")
				} else if code == 0 {
					t.Fatal(who, tool, status, message)
				}
			}
		}
	}
	refused(erin) // another creator
	refused(bob)  // a viewer, and its guest
	refused(dave)
	e.role(anna, access.Viewer) // a former creator
	refused(anna)
	if _, text := e.browse(anna, "GET", "/apps/todo", nil, nil); !strings.Contains(text, "these guests: bob.") || strings.Contains(text, "Change who can open it") {
		t.Fatal(text)
	}
	e.role(anna, access.Creator)

	// From an app, whose visitor is the author.
	for _, h := range []map[string]string{{"Origin": "https://todo.apps.example.com", "Sec-Fetch-Site": "cross-site"}, {"Origin": "https://todo.apps.example.com", "Sec-Fetch-Site": "same-site"}, {"Origin": "https://todo.apps.example.com", "Sec-Fetch-Site": ""}} {
		if status, _ := e.browse(anna, "POST", "/apps/todo/sharing", url.Values{"change": {"everyone"}}, h); status != 403 {
			t.Fatal(status)
		}
	}
	// Loading a page changes nothing, and neither do the other tools.
	for _, path := range []string{"/apps/todo/sharing?change=everyone", "/apps/todo/sharing/everyone?change=everyone", "/apps/todo?change=everyone"} {
		e.page(path)
	}
	if _, text := e.post(anna, "todo", "change", "add", "who", dave.id); !strings.Contains(text, "can&#39;t be added") {
		t.Fatal(text)
	}
	for _, id := range []string{"", "nobody", "*", "carl", "platform:apps#viewer"} {
		if status, _ := e.post(anna, "todo", "change", "add", "who", id); status != 400 {
			t.Fatal(id, status)
		}
	}
	e.must(anna, "list_apps", nil)
	e.must(anna, "rollback", args{"app": "todo", "version": 1})
	e.must(anna, "get_logs", args{"app": "todo"})
	if got := e.audited(accessChanged); len(got) != changes {
		t.Fatal(got)
	}
	e.wantIn("todo", anna, bob)
	// The same from the console's origin works.
	if status, _ := e.browse(anna, "POST", "/apps/todo/sharing", url.Values{"change": {"everyone"}}, map[string]string{"Origin": e.url, "Sec-Fetch-Site": "same-origin"}); status != 200 {
		t.Fatal(status)
	}
	e.wantIn("todo", anna, bob, carl, erin)
}

func TestSharingThroughAnAgent(t *testing.T) {
	e := sharers(t)
	e.publish(anna, "todo")
	wantText(t, e.must(anna, "share_app", args{"app": "todo", "person": "bob"}), "Who can open todo now: the person, and these guests: bob.")
	e.wantIn("todo", anna, bob)
	wantText(t, e.must(anna, "share_app", args{"app": "todo", "everyone": true}), "everyone who has access to this platform", "still these guests: bob")
	e.wantIn("todo", anna, bob, carl, erin)
	wantText(t, e.must(anna, "list_apps", nil), "Who can open todo now: everyone")
	wantText(t, e.must(anna, "restrict_app", args{"app": "todo", "invite_only": true}), "these guests: bob.")
	wantText(t, e.must(anna, "restrict_app", args{"app": "todo", "person": "bob"}), "only the person themself.")
	e.wantIn("todo", anna)
	if got := e.audited(accessChanged); len(got) != 4 || got[0] != "id-anna: add id-bob by an agent" {
		t.Fatal(got)
	}

	// Nobody learns why someone can't be added.
	e.role(as{"id-twin1", "twin"}, access.Viewer)
	e.role(as{"id-twin2", "twin"}, access.Viewer)
	e.admin("POST", "/role/0b0b0b0b-0000-4000-8000-00000000000b/viewer") // never visited
	var says []string
	for _, name := range []string{"unheard-of", "dave", "twin", "0b0b0b0b-0000-4000-8000-00000000000b", "id-carl"} {
		text, ok := e.call(anna, "share_app", args{"app": "todo", "person": name})
		if ok {
			t.Fatal(name, text)
		}
		says = append(says, text)
	}
	if len(slices.Compact(says)) != 1 || !strings.Contains(says[0], "Nobody with this username can be added") && !strings.Contains(says[0], "nobody with this username can be added") {
		t.Fatal(says)
	}
	for _, a := range []args{{"app": "todo"}, {"app": "todo", "everyone": true, "person": "bob"}} {
		e.refused(anna, "share_app", a, "either everyone or a person")
	}
	for _, a := range []args{{"app": "todo"}, {"app": "todo", "invite_only": true, "person": "bob"}} {
		e.refused(anna, "restrict_app", a, "either invite_only or a person")
	}
	e.refused(anna, "restrict_app", args{"app": "todo", "person": "carl"}, "no guest with this username")
	// Only the console shows who is here.
	for tool, a := range map[string]args{"list_apps": nil, "get_logs": {"app": "todo"}} {
		if text := e.must(anna, tool, a); strings.Contains(text, "carl") || strings.Contains(text, "erin") {
			t.Fatal(tool, text)
		}
	}
	e.wantIn("todo", anna)
}

func TestAChangeThatIsntInForce(t *testing.T) {
	e, s := shared(t)
	noWrites(s)
	wantText(t, e.must(anna, "restrict_app", args{"app": "todo", "person": "bob"}), "SAVED, BUT NOT IN FORCE YET")
	wantText(t, e.must(anna, "list_apps", nil), "NOT IN FORCE YET")
	wantText(t, e.page("/apps/todo/sharing"), "not in force yet")
	e.posted(anna, "todo", "change", "add", "who", carl.id)
	wantText(t, e.page("/apps/todo"), "not in force yet")
	e.wantIn("todo", anna, bob)
	writes(s)
	if err := e.p.copyWaiting(t.Context(), map[string]int64{}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{e.must(anna, "list_apps", nil), e.page("/apps/todo/sharing"), e.page("/apps/todo")} {
		if strings.Contains(strings.ToLower(text), "in force") {
			t.Fatal(text)
		}
	}
	e.wantIn("todo", anna, carl)
}

func TestSharingPerDay(t *testing.T) {
	e := sharers(t)
	e.publish(anna, "todo")
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), 'id-anna', 'todo', $1, 'x' FROM generate_series(1, 199)`, accessChanged)
	e.must(anna, "share_app", args{"app": "todo", "person": "bob"})
	e.refused(anna, "share_app", args{"app": "todo", "person": "carl"}, "that is 200 changes of who can open apps in 24 hours")
	if status, _ := e.post(anna, "todo", "change", "everyone"); status != 400 {
		t.Fatal(status)
	}
	e.wantIn("todo", anna, bob)
	e.must(anna, "restrict_app", args{"app": "todo", "invite_only": true})
	e.must(anna, "restrict_app", args{"app": "todo", "person": "bob"})
	e.wantIn("todo", anna)
	e.publish(erin, "chess")
	e.must(erin, "share_app", args{"app": "chess", "person": "carl"})
}

func TestClosingAllApps(t *testing.T) {
	e := sharers(t)
	for _, app := range []string{"plain", "guest", "opened", "closed", "byop"} {
		e.publish(anna, app)
	}
	e.publish(erin, "former")
	e.publish(erin, "settled")
	e.exec(`UPDATE apps SET everyone = true, access_rev = access_rev + 1, everyone_rev = access_rev + 1`) // as before OA4
	for _, app := range []string{"plain", "guest", "opened", "closed", "byop", "former", "settled"} {
		e.p.copyAccess(t.Context(), app)
		e.wantIn(app, anna, bob, carl, erin)
	}
	e.must(anna, "share_app", args{"app": "guest", "person": "bob"})
	e.must(anna, "share_app", args{"app": "opened", "everyone": true}) // already, but now chosen
	e.must(anna, "restrict_app", args{"app": "closed", "invite_only": true})
	e.share("byop/everyone")
	e.share("settled/everyone")
	e.role(erin, access.Viewer)
	check := func() {
		t.Helper()
		e.wantIn("plain", anna)
		e.wantIn("guest", anna, bob)
		for _, app := range []string{"opened", "byop", "former", "settled"} {
			e.wantIn(app, anna, bob, carl, erin)
		}
		e.wantIn("closed", anna)
	}
	want := "former: SKIPPED, as its author erin (id-erin) can't publish any more. Settle it with `admin access former everyone` or `invited`"
	if got := e.admin("POST", "/access-close-all"); got != want+"\nguest: closed (anna (id-anna))\nplain: closed (anna (id-anna))" {
		t.Fatal(got)
	}
	check()
	if got := e.admin("POST", "/access-close-all"); got != want {
		t.Fatal(got)
	}
	e.share("former/everyone")
	e.share("plain/everyone") // again
	if got := e.admin("POST", "/access-close-all"); got != "nothing to close" {
		t.Fatal(got)
	}
	e.wantIn("plain", anna, bob, carl, erin)
	e.same()
}

func TestTheMostGuestsInTheConsole(t *testing.T) {
	e := sharers(t)
	e.publish(anna, "todo")
	for i := range maxGuests {
		e.exec(`INSERT INTO guests SELECT name, $1, access_rev, 0 FROM apps`, fmt.Sprint("id-", i))
	}
	if text := e.page("/apps/todo/sharing"); !strings.Contains(text, "the most an app can have") || strings.Contains(text, "<select") {
		t.Fatal(text)
	}
	e.refused(anna, "share_app", args{"app": "todo", "person": "bob"}, "40 guests")
}
