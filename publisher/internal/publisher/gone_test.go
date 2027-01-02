package publisher

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
)

const aDay = 24 * time.Hour

// loses removes someone's account from the login.
func (f *fakeLogin) loses(who ...as) {
	f.Lock()
	defer f.Unlock()
	for _, u := range who {
		delete(f.people, u.id)
	}
}

// later moves the clock, by moving into the past what is counted from.
func (e *env) later(d time.Duration) {
	e.t.Helper()
	for _, q := range []string{
		`UPDATE pauses SET since = since - $1, gone = CASE WHEN gone > 0 THEN gone - $1 ELSE 0 END, reminded = CASE WHEN reminded > 0 THEN reminded - $1 ELSE 0 END`,
		`UPDATE login_people SET missing_since = missing_since - $1 WHERE missing > 0`,
		`UPDATE login_state SET answered = answered - $1, tried = tried - $1`,
		`UPDATE audit SET time = time - $1`,
	} {
		if _, err := e.p.db.Exec(q, int64(d/time.Second)); err != nil {
			e.t.Fatal(err)
		}
	}
}

// hearsThrice is three answers in a row, five minutes apart.
func (e *env) hearsThrice() {
	e.t.Helper()
	e.hears()
	for range 2 {
		e.later(5 * time.Minute)
		e.hears()
	}
}

// heard is whether the operator got a notification that has all of these.
func (e *env) heard(want ...string) bool {
	return slices.ContainsFunc(e.news(), func(s string) bool {
		return !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(s, w) })
	})
}

func (e *env) wantHeard(want ...string) {
	e.t.Helper()
	if !e.heard(want...) {
		e.t.Fatal(want, e.news())
	}
}

// wantThere checks whether apps are there, for the publisher and for the worker.
func (e *env) wantThere(want bool, apps ...string) {
	e.t.Helper()
	for _, app := range apps {
		recorded := e.count(`SELECT count(*) FROM apps WHERE name = $1 AND deleted IS NULL`, app) == 1
		e.worker.Lock()
		has := e.worker.apps[app] != nil
		e.worker.Unlock()
		if recorded != want || has != want {
			e.t.Fatal(app, recorded, has)
		}
	}
}

func TestWhoeverIsGoneIsPausedAndDeletedAfterAWeek(t *testing.T) {
	e, _, f := knowing(t)
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	f.has(olga, "", "", "")
	e.publish(anna, "notes")
	e.publish(erin, "poll")
	e.publish(erin, "quiz")
	for _, app := range []string{"todo", "poll"} {
		e.admin("POST", "/access/"+app+"/add/"+bob.id)
	}
	e.admin("POST", "/access/poll/add/"+anna.id)
	e.admin("POST", "/operator/"+anna.id+"/on")
	e.give(anna, "2")
	e.must(anna, "send_feedback", note("It failed."))
	e.exec(`UPDATE users SET passkey_asked = 7 WHERE id = 'id-anna'`)
	creators, hers, erins := e.invites(anna), e.link("todo"), e.linkOf(erin, "poll")
	quiz := e.linkOf(erin, "quiz")
	e.hears()

	// Three answers, over ten minutes.
	f.loses(anna)
	e.hears()
	e.later(5 * time.Minute)
	e.hears()
	e.wantPaused()
	e.wantIn("todo", anna, bob)
	e.later(5 * time.Minute)
	e.hears()
	e.wantPaused(anna)
	e.wantIn("todo", bob)
	e.wantIn("poll", erin, bob)
	e.runs("todo", false)
	e.runs("poll", true)
	day := time.Now().Add(7 * aDay).UTC().Format(time.DateOnly)
	e.wantHeard("anna (id-anna) has no account in the login any more", "On "+day+" they are deleted, with these apps and their data: notes, todo", "/publisher admin hold id-anna")
	e.see("/operator/people", "Gone from the login.")
	e.see("/operator/people/id-anna", "Gone from the login", "They are deleted, with their apps and the data, about", "Don’t delete them", "Delete them now")
	wantText(t, e.admin("GET", "/users"), "(paused, gone)")

	// The day before, all is still there.
	e.later(5*aDay + 23*time.Hour)
	e.hears()
	if e.heard("Tomorrow anna") {
		t.Fatal(e.news())
	}
	e.later(2 * time.Hour)
	e.hears()
	e.hears()
	e.wantHeard("Tomorrow anna (id-anna) is deleted, with these apps and their data: notes, todo", "/publisher admin hold id-anna")
	if got := e.audited("person.reminded"); len(got) != 1 {
		t.Fatal(got)
	}
	e.later(23 * time.Hour)
	e.hears()
	e.wantThere(true, "todo", "notes", "poll")
	e.wantPaused(anna)

	e.later(2 * time.Hour)
	e.hears()
	e.wantThere(false, "todo", "notes")
	e.wantThere(true, "poll", "quiz")
	e.runs("poll", true)
	e.wantPaused()
	e.wantIn("poll", erin, bob)
	e.wantHeard("anna (id-anna) is deleted, with their apps and the data")
	for _, table := range []string{"login_people", "guests", "pauses"} {
		if n := e.count(`SELECT count(*) FROM ` + table + ` WHERE user_id = 'id-anna'`); n != 0 {
			t.Error(table, n)
		}
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = 'id-anna' AND name = '' AND full_name = '' AND invites = 0 AND passkey_asked IS NULL AND removed IS NOT NULL`); n != 1 {
		t.Error("the name is still there")
	}
	if n := e.count(`SELECT count(*) FROM versions JOIN apps ON name = app WHERE owner = 'id-anna'`); n != 0 {
		t.Error(n, "versions")
	}
	if now, err := e.p.access.Standing(t.Context()); err != nil || now.Knows(anna.id) {
		t.Error(now, err)
	}
	// Links: hers, and those that she may know. Not one of an app that she wasn't on.
	for link, want := range map[string]int{hers: 404, creators: 404, erins: 404, quiz: 200} {
		if status, _ := e.browse(as{}, "GET", link, nil, nil); status != want {
			t.Error(link, status)
		}
	}
	if found := e.compare(); found.count() != 0 {
		t.Errorf("%+v", found)
	}
	if len(e.audited(personGone)) != 1 || len(e.audited(personDeleted)) != 1 {
		t.Error("the audit log")
	}
	e.see("/operator/notes", "someone who was deleted")
	wantText(t, e.admin("GET", "/feedback"), "someone who was deleted")
	if text := e.see("/operator/people"); strings.Contains(text, "anna") {
		t.Error(text)
	}
	// Nobody gets the name of an app, nor finds her.
	e.refused(erin, "create_app", args{"name": "todo"}, "")
	e.refused(erin, "share_app", args{"app": "poll", "person": "anna"}, "obody with this name can be added")
	// Nor is the login asked about her.
	e.hears()
	f.Lock()
	last := f.asked[len(f.asked)-1]
	f.Unlock()
	if slices.Contains(last, anna.id) {
		t.Error(last)
	}

	// If they come back after all, it is their first visit, without anything.
	before := len(e.news())
	e.visit(anna)
	if all := e.news()[before:]; len(all) != 1 || !strings.Contains(all[0], "anna signed in for the first time") {
		t.Error(all)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = 'id-anna' AND name = 'anna' AND removed IS NULL`); n != 1 {
		t.Error("not back")
	}
	if e.roles()[anna.id] != "" || e.operates(anna) {
		t.Error("a role came back")
	}
}

// What doesn't count, or not yet.
func TestNobodyIsGoneWithoutThreeWholeAnswers(t *testing.T) {
	e, _, f := knowing(t)
	e.hears()
	f.loses(anna)

	// Three within a moment.
	e.hears()
	e.hears()
	e.hears()
	e.wantPaused()
	// An account that comes back begins anew.
	f.has(anna, "", "", "")
	e.hears()
	f.loses(anna)
	e.hears()
	e.later(20 * time.Minute)
	e.hears()
	e.wantPaused()
	// Errors, and answers where nobody is found, count for nothing.
	e.later(20 * time.Minute)
	f.Lock()
	all := f.people
	f.people = map[string]registrar.Person{}
	f.Unlock()
	for range 4 {
		if err := e.p.askLogin(t.Context()); err == nil || !strings.Contains(err.Error(), "counts for nothing") {
			t.Fatal(err)
		}
		if err := e.p.keepPauses(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.Lock()
	f.people, f.fails = all, true
	f.Unlock()
	if err := e.p.askLogin(t.Context()); err == nil {
		t.Fatal("no error")
	}
	// Nor do answers that somebody waits for.
	f.Lock()
	f.fails = false
	f.Unlock()
	e.aMinuteLater()
	if !e.p.lookAgain(t.Context()) {
		t.Fatal("not asked")
	}
	if err := e.p.keepPauses(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.wantPaused()
	e.wantIn("todo", anna)
	if n := e.count(`SELECT missing FROM login_people WHERE user_id = 'id-anna'`); n != 2 {
		t.Fatal(n)
	}
	e.hears()
	e.wantPaused(anna)
}

func TestManyAtOnceAreTheOperatorsToDecide(t *testing.T) {
	e, _, f := knowing(t)
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	f.has(olga, "", "", "")
	e.hears()
	f.loses(anna, bob, erin, juho)
	e.hearsThrice()
	e.hears()
	e.wantPaused()
	e.wantIn("todo", anna)
	e.runs("todo", true)
	e.wantHeard("The login doesn't know 4 people any more", "anna (id-anna)", "So nothing was done", "/publisher admin gone <ID>")
	if got := e.audited(peopleAsked); len(got) != 1 {
		t.Fatal(got)
	}
	if n := e.p.goneWaiting.Load(); n != 4 {
		t.Fatal(n)
	}
	e.see("/operator/people", "Gone from the login?")
	e.see("/operator/people/id-anna", "Is the account gone?", "It is gone")
	e.see("/operator/people/id-anna/gone", "really gone?", "with these apps and their data: todo")
	if text := e.see("/operator/people/id-olga"); strings.Contains(text, "account gone") {
		t.Fatal(text)
	}

	// Also about who was paused already.
	f.has(juho, "", "", "")
	f.enables(juho, false)
	e.hears()
	e.wantPaused(juho)
	f.loses(juho)
	e.hearsThrice()
	e.see("/operator/people/"+juho.id, "Is the account gone?", "Paused since")
	wantText(t, e.see("/operator/people"), "Gone from the login?")
	if text := e.see("/operator/people"); strings.Contains(text, "Paused.") {
		t.Fatal(text)
	}
	f.has(juho, "", "", "")
	e.hears()
	f.loses(juho)
	e.hearsThrice()

	// Only those of whom it is said.
	if status, to, text := e.send(olga, "/operator/people/id-anna/gone", nil, nil); status != 303 {
		t.Fatal(status, to, text)
	}
	e.hears()
	e.wantPaused(anna)
	wantText(t, e.admin("POST", "/gone/"+bob.id), "is paused now")
	e.hears()
	e.wantPaused(anna, bob)
	// The rest came back.
	f.has(erin, "", "", "")
	f.has(juho, "", "", "")
	e.hears()
	e.wantPaused(anna, bob)
	if n := e.p.goneWaiting.Load(); n != 0 {
		t.Fatal(n)
	}
	// One after another is as many, within a day.
	f.loses(erin)
	e.hearsThrice()
	e.wantPaused(anna, bob, erin)
	f.loses(juho)
	e.hearsThrice()
	e.wantPaused(anna, bob, erin)
	e.later(aDay) // whoever was asked about waits for the answer
	e.hears()
	e.wantPaused(anna, bob, erin)
	e.admin("POST", "/gone/"+juho.id)
	e.hears()
	e.wantPaused(anna, bob, erin, juho)
}

func TestADeletionWaits(t *testing.T) {
	e, _, f := knowing(t)
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	f.has(olga, "", "", "")
	e.hears()
	f.loses(anna)
	e.hearsThrice()
	tick := func() {
		t.Helper()
		if err := e.p.keepPauses(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	// If nobody was there on day 6, the day after the notification still counts.
	e.later(30 * aDay)
	e.hears()
	e.wantThere(true, "todo")
	e.wantHeard("Tomorrow anna")

	// For a fresh answer.
	e.later(2 * aDay)
	tick()
	tick()
	e.wantThere(true, "todo")

	// Because an operator wants it.
	e.see("/operator/people/id-anna/hold", "nothing of theirs is deleted until you say so")
	if status, to, text := e.send(olga, "/operator/people/id-anna/hold", nil, nil); status != 303 || to != "/operator/people/id-anna" {
		t.Fatal(status, to, text)
	}
	e.hears()
	e.later(30 * aDay)
	e.hears()
	e.wantThere(true, "todo")
	e.wantPaused(anna)
	e.see("/operator/people/id-anna", "An operator stopped that they are deleted", "Let them be deleted")
	// After that, there is a notification again, and a day.
	wantText(t, e.admin("POST", "/unhold/anna"), "not sooner than a day after another notification")
	e.hears()
	e.wantThere(true, "todo")
	if got := e.audited("person.reminded"); len(got) != 2 {
		t.Fatal(got)
	}

	// For the worker, and then goes on.
	e.later(25 * time.Hour)
	e.worker.Lock()
	e.worker.down = true
	e.worker.Unlock()
	e.asks()
	if err := e.p.keepPauses(t.Context()); err == nil {
		t.Fatal("no error")
	}
	e.wantPaused(anna)
	if n := e.count(`SELECT count(*) FROM users WHERE id = 'id-anna' AND name = 'anna'`); n != 1 {
		t.Fatal("half deleted")
	}
	e.worker.Lock()
	e.worker.down = false
	e.worker.Unlock()
	tick()
	e.wantThere(false, "todo")
	e.wantPaused()
}

// For a restore of the login.
func TestAnIDThatComesBackIsAsBefore(t *testing.T) {
	e, _, f := knowing(t)
	e.publish(erin, "poll")
	e.admin("POST", "/access/poll/add/"+anna.id)
	link := e.link("todo")
	e.hears()
	before := e.roles()
	f.loses(anna)
	e.hearsThrice()
	e.later(6*aDay + time.Hour)
	e.hears()
	e.later(aDay + time.Hour)
	f.has(anna, "", "", "")
	e.hears()
	e.wantPaused()
	e.wantThere(true, "todo")
	e.runs("todo", true)
	e.wantIn("todo", anna)
	e.wantIn("poll", anna, erin)
	if got := e.roles(); !reflect.DeepEqual(got, before) {
		t.Fatal(got, before)
	}
	if e.link("todo", "make") != link {
		t.Fatal("another link")
	}

	// Back, but disabled, is paused and nothing more.
	f.loses(anna)
	e.hearsThrice()
	f.has(anna, "", "", "")
	f.enables(anna, false)
	e.hears()
	e.later(30 * aDay)
	e.hears()
	e.wantPaused(anna)
	e.wantThere(true, "todo")
	if text := e.admin("GET", "/users"); !strings.Contains(text, "(paused, disabled)") {
		t.Fatal(text)
	}
	// Disabled first and then deleted, the week begins when the account is gone.
	f.loses(anna)
	e.hearsThrice()
	e.wantPaused(anna)
	e.wantThere(true, "todo")
	wantText(t, e.admin("GET", "/users"), "(paused, gone)")
	e.later(5 * aDay)
	e.hears()
	e.wantThere(true, "todo")
	if got := e.audited("person.reminded"); len(got) != 1 {
		t.Fatal(got)
	}
	f.has(anna, "", "", "")
	e.hears()
	if got := e.roles(); !reflect.DeepEqual(got, before) {
		t.Fatal(got, before)
	}
}

// The pause can't end while OpenFGA is away, and that deletes nobody.
func TestWhoeverIsBackIsntDeletedEvenAtOnce(t *testing.T) {
	e, s, f := knowing(t)
	e.hears()
	f.loses(anna)
	e.hearsThrice()
	e.admin("POST", "/delete-person/id-anna")
	f.has(anna, "", "", "")
	e.asks()
	s.Fail("error")
	if err := e.p.keepPauses(t.Context()); err == nil {
		t.Fatal("no error")
	}
	s.Fail("")
	e.wantPaused(anna)
	e.wantThere(true, "todo")
	if err := e.p.keepPauses(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.wantPaused()
	e.runs("todo", true)
}

// Each thing is deleted only if it still has to be.
func TestADeletionStopsInTheMiddle(t *testing.T) {
	for name, stop := range map[string]func(e *env, f *fakeLogin) error{
		"held": func(e *env, _ *fakeLogin) error {
			return e.p.decideGone(e.t.Context(), operator, holdGone, anna.id, "anna")
		},
		"back": func(e *env, f *fakeLogin) error {
			f.has(anna, "", "", "")
			return e.p.askLogin(e.t.Context())
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, f := knowing(t)
			e.publish(anna, "zoo")
			e.publish(erin, "poll")
			e.admin("POST", "/access/poll/add/"+anna.id)
			e.admin("POST", "/access/poll/add/"+bob.id)
			link := e.linkOf(erin, "poll")
			e.hears()
			f.loses(anna, bob)
			e.hearsThrice()
			e.admin("POST", "/delete-person/id-anna")
			e.worker.Lock()
			e.worker.before = func(r *http.Request) {
				if r.Method == "DELETE" && strings.Contains(r.URL.Path, "todo") {
					if err := stop(e, f); err != nil {
						t.Error(err)
					}
				}
			}
			e.worker.Unlock()
			if err := e.p.keepPauses(t.Context()); err != nil {
				t.Fatal(err)
			}
			e.wantPaused(anna, bob) // in this round
			e.wantThere(false, "todo")
			e.wantThere(true, "zoo", "poll")

			// Of someone without apps too: here bob, who was held just before.
			if err := e.p.decideGone(t.Context(), operator, holdGone, bob.id, "bob"); err != nil {
				t.Fatal(err)
			}
			if err := e.p.deletePerson(t.Context(), bob.id); err != nil {
				t.Fatal(err)
			}
			if n := e.count(`SELECT count(*) FROM guests WHERE app = 'poll'`); n != 2 {
				t.Fatal(n)
			}
			if status, _ := e.browse(as{}, "GET", link, nil, nil); status != 200 {
				t.Fatal("the link ended", status)
			}
			if n := e.count(`SELECT count(*) FROM users WHERE name IN ('anna', 'bob')`); n != 2 {
				t.Fatal(n)
			}
		})
	}
}

// An app's record may be gone and its source not yet.
func TestADeletionFindsTheSourcesThatWereLeft(t *testing.T) {
	e, _, f := knowing(t)
	e.hears()
	f.loses(anna)
	e.hearsThrice()
	if files, err := filepath.Glob(filepath.Join(e.cfg.DataDir, "sources", "todo", "*")); err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	if _, err := e.p.db.Exec(`UPDATE apps SET deleted = 1, live = 0 WHERE name = 'todo'`); err != nil {
		t.Fatal(err)
	}
	e.admin("POST", "/delete-person/id-anna")
	e.hears()
	e.wantPaused()
	if files, err := filepath.Glob(filepath.Join(e.cfg.DataDir, "sources", "todo", "*")); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestANewAccountWithTheOldNameGetsNothing(t *testing.T) {
	e, _, f := knowing(t)
	e.hears()
	f.loses(anna)
	e.hearsThrice()
	other := as{"id-other", "anna"}
	f.has(other, "", "", "")
	e.visit(other)
	e.hears()
	e.wantPaused(anna)
	e.wantIn("todo")
	if e.roles()[other.id] != "" {
		t.Fatal("a role")
	}
	if status, _ := e.browse(other, "GET", "/apps/todo", nil, nil); status == http.StatusOK {
		t.Fatal(status)
	}
	e.admin("POST", "/role/"+other.id+"/creator")
	e.refused(other, "delete_app", args{"app": "todo"}, "")
	// The deletion leaves them alone.
	e.admin("POST", "/delete-person/id-anna")
	e.hears()
	e.wantThere(false, "todo")
	if e.roles()[other.id] != access.Creator || e.count(`SELECT count(*) FROM users WHERE id = 'id-other' AND name = 'anna'`) != 1 {
		t.Fatal(e.roles())
	}
}

func TestAnOperatorDeletesAtOnce(t *testing.T) {
	e, _, f := knowing(t)
	e.visit(olga)
	e.admin("POST", "/operator/"+olga.id+"/on")
	f.has(olga, "", "", "")
	e.hears()
	// Only who is gone.
	for _, what := range []string{"hold", "unhold", "delete-person", "gone"} {
		if status, _, text := e.send(olga, "/operator/people/id-anna/"+what, url.Values{"typed": {"anna"}}, nil); status == 303 {
			t.Fatal(what, text)
		}
	}
	f.enables(anna, false)
	e.hears()
	if status, _, text := e.send(olga, "/operator/people/id-anna/delete-person", url.Values{"typed": {"anna"}}, nil); status == 303 {
		t.Fatal(text)
	}
	e.hears()
	e.wantThere(true, "todo")
	f.loses(anna)
	e.hearsThrice()
	e.admin("POST", "/hold/id-anna")
	for _, typed := range []string{"", "bob"} {
		if status, _, text := e.send(olga, "/operator/people/id-anna/delete-person", url.Values{"typed": {typed}}, nil); status == 303 {
			t.Fatal(typed, text)
		}
	}
	e.hears()
	e.wantThere(true, "todo")
	if status, to, text := e.send(olga, "/operator/people/id-anna/delete-person", url.Values{"typed": {"anna"}}, nil); status != 303 {
		t.Fatal(status, to, text)
	}
	e.see("/operator/people/id-anna", "They are being deleted now")
	e.hears()
	e.wantThere(false, "todo")
	e.wantPaused()
	if got := e.audited("person.at_once"); !slices.Equal(got, []string{fmt.Sprintf("%s: id-anna", olga.id)}) {
		t.Fatal(got)
	}
}
