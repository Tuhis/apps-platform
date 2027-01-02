package publisher

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

var carl, erin = as{"id-carl", "carl"}, as{"id-erin", "erin"}

// shared is a publisher where anna is a creator with the invite-only app todo,
// bob its guest, carl a viewer, erin a creator and dave nobody.
func shared(t *testing.T) (*env, *accesstest.Server) {
	t.Helper()
	e, s := enforced(t)
	e.role(carl, access.Viewer)
	e.role(erin, access.Creator)
	e.publish(anna, "todo")
	e.share("todo/invited")
	e.share("todo/add/bob")
	e.wantIn("todo", anna, bob)
	return e, s
}

// share is an operator's command that must work.
func (e *env) share(path string) string {
	e.t.Helper()
	text := e.admin("POST", "/access/"+path)
	wantText(e.t, text, "author: ")
	return text
}

// wantIn asks OpenFGA's other server about everyone: these get in, and no one else.
func (e *env) wantIn(app string, who ...as) {
	e.t.Helper()
	e.in(e.cfg.Access, app, who...)
}

func (e *env) in(cfg access.Config, app string, who ...as) {
	e.t.Helper()
	other := (&accesstest.Server{Config: cfg}).Other(e.t)
	c := access.New(other.Config, slog.New(slog.DiscardHandler))
	for _, u := range []as{anna, bob, carl, dave, erin, juho} {
		if _, ok, err := c.MayOpen(e.t.Context(), u.id, app); err != nil || ok != slices.Contains(who, u) {
			e.t.Fatalf("%s gets into %s: %v %v", u.name, app, ok, err)
		}
	}
}

func (e *env) compare() *found {
	e.t.Helper()
	f, err := e.p.compareAll(e.t.Context(), map[string]int64{})
	if err != nil {
		e.t.Fatal(err)
	}
	return f
}

// same wants nothing left for the operator.
func (e *env) same() {
	e.t.Helper()
	if f := e.compare(); f.count() != 0 {
		e.t.Fatalf("%+v", f)
	}
	if got := e.admin("GET", "/access-compare"); got != "no differences" {
		e.t.Fatal(got)
	}
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.p.db.Exec(q, args...); err != nil {
		e.t.Fatal(q, err)
	}
}

func (e *env) openfga(app string) *access.AppAccess {
	e.t.Helper()
	a, err := e.p.access.App(e.t.Context(), app)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func noWrites(s *accesstest.Server) {
	path := "/write"
	s.DropPath.Store(&path)
	s.Drop.Store(1 << 30)
}

func writes(s *accesstest.Server) { s.Drop.Store(0) }

// backupRecord returns a function that puts the database back as it is now.
func (e *env) backupRecord() (restore func()) {
	e.t.Helper()
	tables := []string{"users", "apps", "guests", "audit", "versions", "uploads", "invites", "joins", "creator_links", "creator_joins"}
	e.exec(`DROP SCHEMA IF EXISTS backup CASCADE`)
	e.exec(`CREATE SCHEMA backup`)
	for _, table := range tables {
		e.exec(`CREATE TABLE backup.` + table + ` AS TABLE ` + table)
	}
	return func() {
		e.t.Helper()
		if err := inTx(e.t.Context(), e.p.db, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`SET LOCAL session_replication_role = replica`); err != nil { // no triggers
				return err
			}
			for _, table := range tables {
				if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
					return err
				}
				var columns string
				if err := tx.QueryRow(`SELECT string_agg(column_name, ', ') FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1`, table).Scan(&columns); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO ` + table + ` (` + columns + `) OVERRIDING SYSTEM VALUE SELECT ` + columns + ` FROM backup.` + table); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			e.t.Fatal(err)
		}
	}
}

// fga talks to OpenFGA itself.
func fga(t *testing.T, cfg access.Config, path string, in, out any) {
	t.Helper()
	key, _ := os.ReadFile(cfg.KeyFile)
	b, _ := json.Marshal(in)
	method := http.MethodPost
	if in == nil {
		method = http.MethodGet
	}
	r, _ := http.NewRequest(method, cfg.URL+path, strings.NewReader(string(b)))
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatal(path, resp.Status)
	}
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
}

func storeOf(t *testing.T, cfg access.Config) string {
	var all struct{ Stores []struct{ ID string } }
	fga(t, cfg, "/stores?name="+cfg.Store, nil, &all)
	return "/stores/" + all.Stores[0].ID
}

// backupOpenFGA returns a function that starts the publisher with an OpenFGA
// that has what this one has now.
func (e *env) backupOpenFGA() (restore func()) {
	e.t.Helper()
	var page struct {
		Tuples []struct{ Key map[string]any }
	}
	fga(e.t, e.cfg.Access, storeOf(e.t, e.cfg.Access)+"/read", args{"page_size": 100}, &page)
	return func() {
		e.t.Helper()
		s := accesstest.New(e.t)
		s.Client(e.t)
		var keys []any
		for _, t := range page.Tuples {
			delete(t.Key, "condition")
			keys = append(keys, t.Key)
		}
		if keys != nil {
			fga(e.t, s.Config, storeOf(e.t, s.Config)+"/write", args{"writes": args{"tuple_keys": keys}}, nil)
		}
		e.cfg.Access = s.Config
		e.start()
	}
}

func TestWhoCanOpenAnApp(t *testing.T) {
	e, _ := enforced(t)
	e.role(carl, access.Viewer)
	e.role(erin, access.Creator)
	e.publish(anna, "todo")
	e.wantIn("todo", anna)
	e.share("todo/everyone")
	e.wantIn("todo", anna, bob, carl, erin)
	e.wantIn("tood")
	wantText(t, e.admin("GET", "/access-ask-all"), "4 times yes, 0 times no")

	wantText(t, e.share("todo/invited"), "todo is invite-only", "author: anna (id-anna)\nThat is in force.")
	e.wantIn("todo", anna)
	wantText(t, e.admin("GET", "/access-ask-all"), "todo: not bob (id-bob)", "1 times yes, 3 times no")
	wantText(t, e.share("todo/add/bob"), "guest: bob (id-bob)\n")
	e.wantIn("todo", anna, bob)
	wantText(t, e.admin("GET", "/list"), "author, 1 guests")
	e.share("todo/everyone")
	e.wantIn("todo", anna, bob, carl, erin)
	wantText(t, e.share("todo/invited"), "guest: bob") // D9
	e.wantIn("todo", anna, bob)
	e.share("todo/remove/id-bob")
	e.wantIn("todo", anna)
	e.share("todo/add/bob") // again
	e.wantIn("todo", anna, bob)

	// Without a role a guest doesn't get in, but stays on the list.
	wantText(t, e.admin("POST", "/role/bob/none"), "still a guest of: todo")
	e.wantIn("todo", anna)
	wantText(t, e.admin("GET", "/access/todo"), "guest: bob (id-bob) — no role")
	e.role(bob, access.Viewer)
	e.wantIn("todo", anna, bob)

	want := []string{"operator: everyone", "operator: invited", "operator: add id-bob", "operator: everyone", "operator: invited", "operator: remove id-bob", "operator: add id-bob"}
	if got := e.audited(accessChanged); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	e.visit(dave)
	for path, say := range map[string]string{
		"todo/add/dave":     "has no role",
		"todo/add/nobody":   "nobody with that name",
		"todo/add/anna":     "theirs already",
		"todo/remove/carl":  "aren't a guest",
		"todo/add":          "say who",
		"todo/open":         "it must be",
		"todo/invited/bob":  "takes no name",
		"nothing/invited":   "no app called",
		"nothing/add/carl":  "no app called",
		"todo/add/a:b":      "nobody with that name",
		"todo/remove/user*": "nobody with that name",
	} {
		wantText(t, e.admin("POST", "/access/"+path), say)
	}
	if got := e.audited(accessChanged); len(got) != len(want) {
		t.Fatal(got)
	}
	e.wantIn("todo", anna, bob)
	e.same()
}

func TestGuestsWithOneName(t *testing.T) {
	e, _ := shared(t)
	e.role(as{"id-carl2", "carl"}, access.Viewer)
	wantText(t, e.admin("POST", "/access/todo/add/carl"), "more than one person", "id-carl or id-carl2")
	e.wantIn("todo", anna, bob)
	e.share("todo/add/id-carl")
	e.wantIn("todo", anna, bob, carl)
}

func TestFortyGuests(t *testing.T) {
	e, _ := shared(t)
	add := func(id string) error {
		return e.p.changeSharing(t.Context(), operator, "todo", func(tx *sql.Tx, s *sharing, rev int64) (string, error) {
			return addGuest(t.Context(), tx, s, id, rev, false)
		})
	}
	for i := range maxGuests - 1 {
		if err := add(fmt.Sprint("id-", i)); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := add("id-carl"); err == nil || !strings.Contains(err.Error(), "40 guests") {
		t.Fatal(err)
	}
	if err := add("id-bob"); err != nil { // is one already
		t.Fatal(err)
	}
	e.wantIn("todo", anna, bob)
	// All of them at once.
	e.exec(`DELETE FROM guests`)
	for i := range maxGuests {
		e.exec(`INSERT INTO guests VALUES ('todo', $1, 1000, 0)`, fmt.Sprint("new-", i))
	}
	e.exec(`UPDATE apps SET access_rev = 1000`)
	e.same()
	if n := len(e.openfga("todo").Grants); n != maxGuests+1 {
		t.Fatal(n)
	}
	e.wantIn("todo", anna)
}

// The rows of "What goes wrong" in docs/02-app-access.md.

func TestAPublisherDiesBeforeTheCopy(t *testing.T) {
	e, _ := shared(t)
	// What changeSharing does first.
	e.exec(`DELETE FROM guests WHERE user_id = 'id-bob'`)
	e.exec(`INSERT INTO guests SELECT 'todo', 'id-carl', access_rev + 1, 0 FROM apps`)
	e.exec(`UPDATE apps SET access_rev = access_rev + 1`)
	e.wantIn("todo", anna, bob)
	ctx, stop := context.WithCancel(t.Context())
	e.p.accessEvery = 10 * time.Millisecond
	ended := make(chan struct{})
	go func() { defer close(ended); e.p.KeepAccess(ctx) }()
	defer func() { stop(); <-ended }()
	e.waitFor("the copy", func() bool { return e.openfga("todo").Grants[access.Guest("id-carl")] })
	e.wantIn("todo", anna, carl)
	// Again, now that it isn't the first comparison that finds it.
	e.exec(`UPDATE apps SET everyone = true, everyone_rev = access_rev + 1, access_rev = access_rev + 1`)
	e.waitFor("the copy", func() bool { return e.openfga("todo").Grants[access.Everyone] })
	e.wantIn("todo", anna, bob, carl, erin)
}

func TestOpenFGACantBeWritten(t *testing.T) {
	e, s := shared(t)
	noWrites(s)
	wantText(t, e.admin("POST", "/access/todo/remove/bob"), "saved, but it isn't in force yet")
	e.wantIn("todo", anna, bob) // known, and told
	wantText(t, e.admin("GET", "/access/todo"), "The last change isn't in force yet")
	id := e.upload(anna, "todo", "Dockerfile", "FROM scratch")
	e.refused(anna, "deploy", args{"app": "todo", "upload_id": id}, "isn't in force yet")
	copied := map[string]int64{}
	if err := e.p.copyWaiting(t.Context(), copied); err == nil || e.p.accessWaiting.Load() != 1 {
		t.Fatal(err, e.p.accessWaiting.Load())
	}
	rw := httptest.NewRecorder()
	e.p.MetricsHandler().ServeHTTP(rw, httptest.NewRequest("GET", "/metrics", nil))
	wantText(t, rw.Body.String(), "\napps_publisher_access_copies_waiting 1\n")
	writes(s)
	if err := e.p.copyWaiting(t.Context(), copied); err != nil || e.p.accessWaiting.Load() != 0 {
		t.Fatal(err, e.p.accessWaiting.Load())
	}
	e.wantIn("todo", anna)
	e.must(anna, "deploy", args{"app": "todo", "upload_id": id})
	e.same()
}

func TestTwoChangesAtOnce(t *testing.T) {
	e, _ := shared(t)
	o := *e
	o.p, o.url, _ = e.another()
	var all sync.WaitGroup
	change := func(i int, path string) {
		// One may wait so long for the others that it leaves the copy to the leader.
		if text := []*env{e, &o}[i%2].admin("POST", "/access/todo/"+path); !strings.Contains(text, "author: ") && !strings.Contains(text, "is saved") {
			t.Error(text)
		}
	}
	for i := range 6 {
		all.Go(func() { change(i, []string{"add/carl", "add/erin"}[i%2]) })
		all.Go(func() { change(i, []string{"everyone", "invited"}[i%2]) })
	}
	all.Wait()
	e.share("todo/invited")
	e.wantIn("todo", anna, bob, carl, erin)
	e.same()
	o.share("todo/remove/erin")
	e.wantIn("todo", anna, bob, carl)
}

func TestDeletionWithoutOpenFGA(t *testing.T) {
	e, s := shared(t)
	before := e.openfga("todo").Revision
	s.Fail("stopped")
	if got := e.admin("POST", "/delete/todo"); got != "done" {
		t.Fatal(got)
	}
	if len(e.worker.apps) != 0 {
		t.Fatal("still on the worker")
	}
	s.Fail("")
	e.wantIn("todo", anna, bob)
	e.same()
	e.wantIn("todo")
	if a := e.openfga("todo"); a.Revision <= before || len(a.Grants) != 0 {
		t.Fatal(a)
	}
}

func TestANameUsedAgainBeforeTheCopy(t *testing.T) {
	e, s := shared(t)
	noWrites(s)
	e.must(anna, "delete_app", args{"app": "todo"})
	e.must(anna, "create_app", args{"name": "todo"})
	id := e.upload(anna, "todo", "Dockerfile", "FROM scratch")
	e.refused(anna, "deploy", args{"app": "todo", "upload_id": id}, "isn't in force yet")
	writes(s)
	e.must(anna, "deploy", args{"app": "todo", "upload_id": id})
	if g := e.openfga("todo").Grants; len(g) != 1 || !g[access.Owner("id-anna")] {
		t.Fatal(g)
	}
	e.share("todo/invited")
	e.wantIn("todo", anna)
	e.same()
}

// The release before knows nothing of guests.
func TestTheReleaseBeforeUsesANameAgain(t *testing.T) {
	e, _ := shared(t)
	e.exec(`UPDATE apps SET deleted = unixepoch(), live = 0, announced = false, stopped = false WHERE name = 'todo'`)
	e.same()
	e.wantIn("todo")
	e.exec(`UPDATE apps SET deleted = NULL, created = 1 WHERE name = 'todo'`)
	e.same()
	e.wantIn("todo", anna)
	// Both, before anything is copied.
	e.share("todo/add/bob")
	e.exec(`UPDATE apps SET deleted = unixepoch() WHERE name = 'todo'`)
	e.exec(`UPDATE apps SET deleted = NULL WHERE name = 'todo'`)
	e.same()
	e.wantIn("todo", anna)
	// And a new one.
	e.exec(`INSERT INTO apps (name, owner, created) VALUES ('new', 'id-erin', 1)`)
	e.same()
	e.wantIn("new", anna, bob, carl, erin)
}

func TestOpenFGAComesBackEmpty(t *testing.T) {
	e, _ := shared(t)
	s := accesstest.New(t)
	s.Client(t)
	e.cfg.Access = s.Config
	e.start()
	c := e.p.access
	for _, u := range []as{anna, bob, carl, erin} { // by hand: see the next test
		if err := c.SetRole(t.Context(), u.id, map[bool]access.Role{true: access.Creator, false: access.Viewer}[u == anna || u == erin]); err != nil {
			t.Fatal(err)
		}
	}
	e.wantIn("todo")
	e.same()
	e.wantIn("todo", anna, bob)
}

func TestOpenFGAIsRestored(t *testing.T) {
	e, _ := shared(t)
	operates := func(who as, on bool) {
		t.Helper()
		if err := e.p.setOperator(t.Context(), operator, who.id, who.name, on); err != nil {
			t.Fatal(err)
		}
	}
	operates(anna, true)
	operates(dave, true)
	e.same()
	restore := e.backupOpenFGA()
	operates(dave, false)
	operates(erin, true)
	e.share("todo/remove/bob")
	e.share("todo/add/erin")
	e.publish(erin, "chess")
	e.share("chess/everyone")
	e.role(carl, access.None)
	restore()
	e.wantIn("todo", anna, bob)
	f := e.compare()
	e.wantIn("todo", anna, erin)
	e.wantIn("chess", anna, bob, carl, erin) // carl has their role again, and that is reported
	if len(f.apps) != 0 || !slices.Equal(f.roles, []roleDifference{{"id-carl", access.Viewer, access.None}}) {
		t.Fatalf("%+v", f)
	}
	// Of the operators, the one removed since is one again, and the new one isn't.
	if !slices.Equal(f.operators, []operatorDifference{{"id-dave", true, false}, {"id-erin", false, true}}) {
		t.Fatalf("%+v", f.operators)
	}
	wantText(t, e.admin("GET", "/access-compare"), "carl  id-carl  viewer   none", "id-dave  operator  not one", "id-erin  not one   operator")
	operates(dave, false)
	operates(erin, true)
	e.role(carl, access.None)
	e.same()
	e.wantIn("chess", anna, bob, erin)
}

func TestTheRecordIsRestored(t *testing.T) {
	e, _ := shared(t)
	restore := e.backupRecord()
	e.share("todo/remove/bob")
	e.share("todo/add/carl")
	e.publish(erin, "chess")
	e.role(erin, access.Viewer)
	restore()
	f := e.compare()
	if len(f.apps) != 1 || f.apps[0] != (difference{"todo", access.Guest("id-bob")}) ||
		!slices.Equal(f.roles, []roleDifference{{"id-erin", access.Viewer, access.Creator}}) {
		t.Fatalf("%+v", f)
	}
	e.wantIn("todo", anna) // bob is reported, and carl isn't in the record any more
	e.wantIn("chess")
	wantText(t, e.admin("GET", "/access-compare"), "todo  guest bob  id-bob", "erin  id-erin  viewer   creator")
	wantText(t, e.admin("GET", "/access/todo"), "guest: bob (id-bob) — not in force", "see `admin access-compare`")

	// Whatever else changes, bob stays out.
	e.share("todo/add/carl")
	e.wantIn("todo", anna, carl)
	e.share("todo/remove/carl")
	e.share("todo/everyone")
	e.share("todo/invited")
	e.compare()
	e.wantIn("todo", anna)
	e.share("todo/add/carl")

	wantText(t, e.admin("POST", "/access-compare/give/todo/carl"), "no such difference")
	wantText(t, e.admin("POST", "/access-compare/give/todo/bob"), "guest: bob (id-bob)\n", "That is in force.")
	e.wantIn("todo", anna, bob, carl)

	restore()
	e.compare()
	e.wantIn("todo", anna, bob) // of the backup, and in OpenFGA
	e.share("todo/remove/bob")
	restore()
	e.compare()
	e.wantIn("todo", anna)
	wantText(t, e.admin("POST", "/access-compare/drop/todo"), "That is in force.")
	e.share("todo/add/carl")
	e.wantIn("todo", anna, carl)
	if got := e.admin("GET", "/access/todo"); strings.Contains(got, "bob") {
		t.Fatal(got)
	}
	e.role(erin, access.Creator)
	e.same()
}

func TestTheRecordIsRestoredFromBetweenChangeAndCopy(t *testing.T) {
	e, s := shared(t)
	noWrites(s)
	wantText(t, e.admin("POST", "/access/todo/add/carl"), "isn't in force yet")
	restore := e.backupRecord() // it has carl, with a revision that OpenFGA doesn't have yet
	writes(s)
	e.compare()
	e.wantIn("todo", anna, bob, carl)
	e.share("todo/remove/carl")
	restore()
	if f := e.compare(); len(f.apps) != 1 || f.apps[0].grant != access.Guest("id-carl") {
		t.Fatalf("%+v", f)
	}
	e.wantIn("todo", anna, bob)
	e.share("todo/add/erin")
	e.wantIn("todo", anna, bob, erin)
	e.admin("POST", "/access-compare/give/todo")
	e.wantIn("todo", anna, bob, carl, erin)
	e.same()
}

func TestOpenToAllIsLeftOutToo(t *testing.T) {
	e, _ := shared(t)
	e.share("todo/everyone")
	restore := e.backupRecord()
	e.share("todo/invited")
	restore()
	if f := e.compare(); len(f.apps) != 1 || f.apps[0].grant != access.Everyone {
		t.Fatalf("%+v", f)
	}
	wantText(t, e.admin("GET", "/access-compare"), "todo  everyone")
	e.wantIn("todo", anna, bob)
	wantText(t, e.admin("POST", "/access-compare/drop/todo/everyone"), "todo is invite-only", "That is in force.")
	e.wantIn("todo", anna, bob)
	restore()
	e.compare()
	e.admin("POST", "/access-compare/give/todo/everyone")
	e.wantIn("todo", anna, bob, carl, erin)
}

// The one case that nothing shows: neither side knows of the removal.
func TestBothAreRestored(t *testing.T) {
	e, _ := shared(t)
	record, copied := e.backupRecord(), e.backupOpenFGA()
	e.share("todo/remove/bob")
	record()
	copied()
	e.same()
	e.wantIn("todo", anna, bob)
}

func TestNamesThatOpenFGAKnowsFromBeforeARestore(t *testing.T) {
	e, _ := shared(t)
	restore := e.backupRecord()
	e.publish(erin, "chess")
	for range 3 {
		e.share("chess/add/bob")
	}
	e.must(anna, "delete_app", args{"app": "todo"})
	e.must(anna, "create_app", args{"name": "todo"})
	for range 3 {
		e.share("todo/add/carl")
	}
	restore()
	e.worker.Lock()
	clear(e.worker.apps)
	e.worker.Unlock()
	// Somebody else takes the name before anything was compared.
	e.publish(anna, "chess")
	e.share("chess/invited")
	e.wantIn("chess", anna)
	// And one that the record knows.
	e.must(anna, "delete_app", args{"app": "todo"})
	e.must(anna, "create_app", args{"name": "todo"})
	e.share("todo/invited")
	e.wantIn("todo", anna)
	e.same()

	// The release before can't look, so its new app is for the operator to settle.
	restore()
	e.compare()
	e.wantIn("chess")
	e.exec(`INSERT INTO apps (name, owner, created) VALUES ('chess', 'id-erin', 1)`)
	if f := e.compare(); len(f.apps) == 0 {
		t.Fatal("nothing reported")
	}
	e.wantIn("chess")
	wantText(t, e.admin("POST", "/access-compare/drop/chess"), "its author's")
	e.admin("POST", "/access-compare/give/chess")
	e.share("chess/invited")
	e.wantIn("chess", erin)
}

func TestWritesThatComeLate(t *testing.T) {
	e, _ := shared(t)
	ctx, c := t.Context(), e.p.access
	late := func(what string, from *access.AppAccess, to int64, add, remove []access.Grant) {
		t.Helper()
		if err := c.ChangeApp(ctx, "todo", from, to, add, remove); err != access.ErrChanged {
			t.Fatal(what, err)
		}
	}
	from := e.openfga("todo")
	e.share("todo/add/carl")
	e.share("todo/remove/carl")
	late("adds a guest who was removed", from, from.Revision+1, []access.Grant{access.Guest("id-carl")}, nil)
	e.wantIn("todo", anna, bob)

	from = e.openfga("todo")
	e.share("todo/remove/bob")
	e.share("todo/add/bob")
	late("removes a guest who was added again", from, from.Revision+1, nil, []access.Grant{access.Guest("id-bob")})
	late("only a revision", from, from.Revision+1, nil, nil)
	e.wantIn("todo", anna, bob)
	e.same()

	// The first ones of all, which nothing holds up. bob is in the record again
	// after a restore, and must not look new by what undoes them.
	restore := e.backupRecord()
	e.share("todo/remove/bob")
	restore()
	lateFirst := func() {
		t.Helper()
		before := e.openfga("todo")
		if err := c.ChangeApp(ctx, "todo", &access.AppAccess{Revision: -1}, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		if a := e.openfga("todo"); a.Revision != before.Revision || !slices.Equal(a.Late, []int64{0}) {
			t.Fatal(a)
		}
	}
	undone := func() {
		t.Helper()
		before := e.openfga("todo")
		e.compare()
		if a := e.openfga("todo"); a.Late != nil || a.Revision <= before.Revision {
			t.Fatal(a)
		}
	}
	first := func() {
		t.Helper()
		if err := c.ChangeApp(ctx, "todo", &access.AppAccess{Revision: 0}, 1, []access.Grant{access.Guest("id-carl")}, nil); err != nil {
			t.Fatal(err)
		}
	}
	lateFirst()
	undone()
	e.wantIn("todo", anna)
	lateFirst()
	first()
	e.wantIn("todo", anna, carl)
	undone()
	e.wantIn("todo", anna)
	if f := e.compare(); len(f.apps) != 1 || f.apps[0].grant != access.Guest("id-bob") {
		t.Fatalf("%+v", f)
	}
	// Also of a deleted app.
	e.must(anna, "delete_app", args{"app": "todo"})
	lateFirst()
	first()
	e.wantIn("todo", carl)
	undone()
	e.wantIn("todo")
	e.same()
}

func TestRolesThatDiffer(t *testing.T) {
	e, _ := enforced(t)
	e.same()
	e.p.access.SetRole(t.Context(), "id-dave", access.Viewer)
	wantText(t, e.admin("GET", "/access-compare"), "id-dave  viewer   never set")
	e.p.access.SetRole(t.Context(), "id-anna", access.None)
	if f := e.compare(); len(f.roles) != 2 || f.roles[0] != (roleDifference{"id-anna", access.None, access.Creator}) {
		t.Fatalf("%+v", f)
	}
}

// The access lock is taken under the app's, so it must not wait for connections
// that others hold who want the same.
func TestManyChangesAtOnce(t *testing.T) {
	e, _ := enforced(t)
	start := time.Now()
	var creating sync.WaitGroup
	for i := range 40 {
		creating.Go(func() {
			err := second(e.p.CreateApp(t.Context(), User{anna.id, anna.name}, fmt.Sprintf("app-%d", i), ""))
			var told *userError
			if err != nil && !errors.As(err, &told) {
				t.Error(err)
			}
		})
	}
	creating.Wait()
	if n := e.count(`SELECT count(*) FROM apps`); n != maxApps {
		t.Fatal(n)
	}
	t.Log(time.Since(start))
}

// Raising a record's revision must make nothing in it look new.
func TestARaisedRevisionLetsNobodyIn(t *testing.T) {
	e, _ := shared(t)
	e.share("todo/everyone")
	restore := e.backupRecord()
	e.share("todo/invited")
	e.share("todo/add/carl")
	restore()
	e.compare()
	e.compare()
	e.wantIn("todo", anna, bob)
}

// A record that is behind catches up, so that what comes later counts.
func TestAReusedNameAfterARestore(t *testing.T) {
	e, _ := shared(t)
	restore := e.backupRecord()
	for range 4 {
		e.share("todo/add/carl")
	}
	restore()
	e.compare()
	e.exec(`UPDATE apps SET deleted = 1, access_set = true WHERE name = 'todo'`) // as the release before does it
	e.compare()
	e.wantIn("todo")
	e.exec(`UPDATE apps SET deleted = NULL WHERE name = 'todo'`)
	if e.count(`SELECT count(*) FROM apps WHERE access_set`) != 0 {
		t.Fatal("a name that is used again counts as set")
	}
	e.compare()
	if have := e.openfga("todo"); !have.Grants[access.Owner(anna.id)] {
		t.Fatal(have)
	}
}

// One app that can't be put right hides nothing.
func TestAComparisonThatFailsInPart(t *testing.T) {
	e, s := shared(t)
	restore := e.backupRecord()
	e.publish(anna, "chess") // which only OpenFGA will know
	e.share("todo/remove/bob")
	restore()
	noWrites(s)
	copied := map[string]int64{}
	f, err := e.p.compareAll(t.Context(), copied)
	if err == nil || f == nil || len(f.apps) != 1 || f.apps[0].app != "todo" {
		t.Fatal(f, err)
	}
	if err := e.p.copyWaiting(t.Context(), copied); err == nil || e.p.accessWaiting.Load() != 1 {
		t.Fatal(err, e.p.accessWaiting.Load())
	}
	wantText(t, e.admin("GET", "/access-compare"), "THIS ISN'T ALL", "todo", "bob")
	writes(s)
	if err := e.p.copyWaiting(t.Context(), copied); err != nil || e.p.accessWaiting.Load() != 0 {
		t.Fatal(err, e.p.accessWaiting.Load())
	}
	if have := e.openfga("chess"); len(have.Grants) != 0 {
		t.Fatal(have)
	}
}

// Giving back what a comparison found is no choice of who may open the app.
func TestGivingIsNotChoosing(t *testing.T) {
	e, _ := shared(t)
	e.share("todo/everyone")
	restore := e.backupRecord()
	e.exec(`UPDATE apps SET access_set = false`)
	e.share("todo/invited")
	restore()
	e.exec(`UPDATE apps SET access_set = false`)
	e.admin("POST", "/access-compare/give/todo")
	e.wantIn("todo", anna, bob, carl, erin)
	if e.count(`SELECT count(*) FROM apps WHERE access_set`) != 0 {
		t.Fatal("it counts as set")
	}
}
