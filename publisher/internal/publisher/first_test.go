package publisher

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

const (
	guideStart   = "make your first app."
	guideConnect = "Waiting for your agent."
	guideAsk     = "Waiting for your app."
	guideLive    = "Your first app is live."
)

// settled makes everyone's first app an old one, so that they get the list.
func (e *env) settled() {
	e.t.Helper()
	e.exec(`UPDATE users SET first_seen = first_seen - 2 * 86400`)
	e.exec(`UPDATE audit SET time = time - 2 * 86400 WHERE event = 'app.published'`)
}

func (e *env) first(who as, path string, want ...string) {
	e.t.Helper()
	status, text := e.browse(who, "GET", path, nil, nil)
	if status != 200 {
		e.t.Fatal(path, status)
	}
	has(e.t, text, want...)
}

func TestTheGuideFollowsWhatHappens(t *testing.T) {
	e := setup(t)
	e.first(anna, "/", guideStart, "Which one do you use?", `href="/?agent=opencode#now"`, "-"+guideConnect, "-"+guideAsk, `data-busy`, `data-follow="/state"`)
	e.first(anna, "/?agent=claude-code", theSteps, guideConnect, "claude update", "https://console.example.com</b> there", "-opencode plugin", "-Which one")
	e.first(anna, "/?agent=opencode", "opencode plugin add", guideConnect, "-"+theSteps)
	e.first(anna, "/?agent=new", "Make an account", "Add marketplace", guideConnect, "-You need a computer")
	e.first(anna, "/?agent=claude", "Add marketplace", guideConnect, "-Make an account")
	// An address can't put words on the page, or go past a step.
	e.first(anna, "/?agent=curl+evil.example&idea=evil+words&step=4", "Which one do you use?", "-evil", "-"+guideConnect)

	// The agent gets in, and the page that waits for that notices.
	before := e.stateOf(anna)
	e.first(anna, "/connect", theSteps) // the console isn't an agent
	if e.stateOf(anna) != before {
		t.Fatal("the state changed without an agent")
	}
	e.raw(anna, "tools/list", nil)
	if e.stateOf(anna) == before {
		t.Fatal("the page doesn't notice the agent")
	}
	e.first(anna, "/?agent=claude-code", guideAsk, "Friday’s film", "Publish it on my-apps.", "cd first-app; claude</pre>", "-"+guideConnect)
	e.first(anna, "/?agent=claude&idea=list", guideAsk, "who brings it. Publish", "a new chat", "-Friday’s", "-cd first-app", `href="/?agent=claude&amp;idea=own#now"`)
	e.first(anna, "/?idea=evil", "Friday’s film", "Paste this to your agent", "-evil")
	e.first(bob, "/", "Which one do you use?") // it was anna's

	// The app: reserved, failed, building, live.
	before = e.stateOf(anna)
	e.must(anna, "create_app", args{"name": "film-night"})
	if e.stateOf(anna) == before {
		t.Fatal("the page doesn't notice the app")
	}
	e.first(anna, "/", "film-night", "Nothing published yet", "Waiting for it to start.", "-"+guideAsk)
	e.stop() // or its jobs would find out that the worker has no such version
	e.p.db.Exec(`INSERT INTO versions (app, version, upload, created, state) VALUES ('film-night', 1, 'x', 1, 'failed')`)
	e.first(anna, "/", "No version has worked yet", "fix it and publish it again", `data-busy`)
	e.p.db.Exec(`UPDATE versions SET state = 'building'`)
	e.first(anna, "/", "Building version 1", "Waiting for it to start.", "-publish it again")
	e.p.db.Exec(`DELETE FROM versions`)
	e.start()
	e.must(anna, "deploy", args{"app": "film-night", "upload_id": e.upload(anna, "film-night", "Dockerfile", "FROM scratch")})
	e.first(anna, "/", guideLive, `href="https://film-night.apps.example.com"`, `href="/apps/film-night/sharing"`, "-data-busy", "-"+guideStart)
}

func TestTheGuideEnds(t *testing.T) {
	const list = `class="tiles"`
	for name, end := range map[string]func(*env){
		"a day later":     func(e *env) { e.later(guideStays + time.Minute) },
		"a second app":    func(e *env) { e.must(anna, "create_app", args{"name": "second"}) },
		"shared with one": func(e *env) { e.visit(bob); e.admin("POST", "/access/todo/add/id-bob") },
		"shared with all": func(e *env) { e.admin("POST", "/access/todo/everyone") },
		"it stopped":      func(e *env) { e.admin("POST", "/stop/todo") },
		"it hit a limit": func(e *env) {
			e.worker.enforced = today
			e.app("todo", func(a *fakeApp) { a.use = args{"events": []Event{{time.Now().Unix() + 1, "memory", 512}}} })
			e.measured()
		},
		"shared for a while": func(e *env) {
			e.visit(bob)
			e.admin("POST", "/access/todo/add/id-bob")
			e.admin("POST", "/access/todo/remove/id-bob")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.publish(anna, "todo")
			e.first(anna, "/", guideLive, "-"+list)
			e.first(anna, "/?share=todo", list, "-"+guideLive) // the panel needs the list
			before := e.stateOf(anna)
			end(e)
			e.first(anna, "/", list, "-"+guideLive, "-"+guideStart)
			if name != "a day later" && !strings.HasPrefix(name, "shared") && e.stateOf(anna) == before {
				t.Error("the page doesn't notice")
			}
		})
	}
}

func TestTheGuideEndsWithALink(t *testing.T) {
	e, _, _ := inviting(t)
	e.first(anna, "/", guideLive)
	e.link("todo")
	e.first(anna, "/", `class="tiles"`, "-"+guideLive)
}

func TestTheGuideDoesNotComeBack(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.must(anna, "delete_app", args{"app": "todo"})
	e.first(anna, "/", "Connect your agent,", theSteps, "-"+guideStart, "-"+guideLive)
	e.must(anna, "create_app", args{"name": "other"})
	e.first(anna, "/", `class="tiles"`, "-"+guideStart)
}

func TestTheGuideByRole(t *testing.T) {
	e, _ := enforced(t)
	e.first(anna, "/", guideStart)
	e.first(bob, "/", "-"+guideStart, "-"+guideLive)
	// Whoever is refused hasn't connected anything.
	for _, who := range []as{bob, dave} {
		if _, code, _ := e.raw(who, "tools/list", nil); code == 0 {
			t.Fatal("not refused")
		}
	}
	if n := e.count(`SELECT count(*) FROM users WHERE agent_since IS NOT NULL`); n != 0 {
		t.Fatal(n)
	}
	// Operators see who has none yet, of those who could.
	e.admin("POST", "/operator/id-dave/on")
	const none = "Hasn’t connected an agent yet"
	_, people := e.browse(dave, "GET", "/operator/people", nil, nil)
	if strings.Count(people, none) != 1 {
		t.Error(people)
	}
	e.first(dave, "/operator/people/id-anna", none)
	e.first(dave, "/operator/people/id-bob", "-"+none)
	e.raw(anna, "tools/list", nil)
	e.first(dave, "/operator/people", "-"+none)
	e.p.db.Exec(`UPDATE users SET agent_since = 7 WHERE id = 'id-anna'`)
	e.raw(anna, "tools/list", nil)
	if n := e.count(`SELECT agent_since FROM users WHERE id = 'id-anna'`); n != 7 {
		t.Error("it isn't the first time any more", n)
	}
	e.role(anna, access.Viewer)
	e.first(anna, "/", "-"+guideStart, "-"+guideAsk)
}

func TestAgentsAreToldOfAFirstApp(t *testing.T) {
	e := setup(t)
	tells := func(who as, tool string, a args, want bool) {
		t.Helper()
		if text := e.must(who, tool, a); strings.Contains(text, aFirstApp) != want {
			t.Errorf("%s, %s: %s", who.name, tool, text)
		}
	}
	tells(anna, "list_apps", nil, true)
	tells(anna, "create_app", args{"name": "todo"}, true)
	tells(anna, "list_apps", nil, true)
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	tells(anna, "list_apps", nil, false)
	tells(anna, "create_app", args{"name": "second"}, false)
	tells(bob, "list_apps", nil, true)
	for _, app := range []string{"todo", "second"} {
		e.must(anna, "delete_app", args{"app": app})
	}
	tells(anna, "list_apps", nil, false)
}

// Whoever had an app before the column came is connected, and nobody else is.
func TestAgentsFromBefore(t *testing.T) {
	db, err := sql.Open("pgx", testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE migrated (entries integer NOT NULL)`)
	for i, m := range migrations {
		if strings.Contains(m, "agent_since") {
			break
		}
		exec(m)
		exec(`INSERT INTO migrated VALUES ($1)`, i+1)
	}
	exec(`INSERT INTO users (id, name, first_seen) VALUES ('a', 'a', 1), ('b', 'b', 1)`)
	exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (5, 'a', 'x', 'app.created', ''), (9, 'a', 'y', 'app.created', ''), (3, 'b', '', 'user.first_signin', '')`)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	var a, b sql.NullInt64
	if err := db.QueryRow(`SELECT (SELECT agent_since FROM users WHERE id = 'a'), (SELECT agent_since FROM users WHERE id = 'b')`).Scan(&a, &b); err != nil || a.Int64 != 5 || b.Valid {
		t.Error(a, b, err)
	}
	exec(`INSERT INTO users (id, name, first_seen) VALUES ('c', 'c', 1)`) // as the release before does
}
