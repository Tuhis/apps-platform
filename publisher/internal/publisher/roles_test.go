package publisher

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

func (e *env) roles() map[string]access.Role {
	e.t.Helper()
	all, err := e.p.access.Roles(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return all
}

func (e *env) audited(event string) []string {
	e.t.Helper()
	rows, err := e.p.db.Query(`SELECT user_id || ': ' || detail FROM audit WHERE event = $1 ORDER BY id`, event)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		all = append(all, s)
	}
	return all
}

func wantText(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("no %q in %q", w, got)
		}
	}
}

// visit is any request, whether it is refused or not.
func (e *env) visit(who as) { e.raw(who, "tools/list", nil) }

func TestOperatorSetsRoles(t *testing.T) {
	e, s := setupRoles(t)
	e.visit(anna)
	if got := e.admin("POST", "/role/id-anna/creator"); got != "anna (id-anna): creator, was none" {
		t.Fatal(got)
	}
	e.publish(anna, "todo")
	// Bob has never been here.
	bob := as{"0b0b0b0b-0000-4000-8000-00000000000b", "bob"}
	wantText(t, e.admin("POST", "/role/"+bob.id+"/viewer"), bob.id+": viewer, was none", "never visited")
	wantText(t, e.admin("GET", "/users"), "-     "+bob.id+"  viewer   never")
	e.visit(bob)
	if got := e.admin("GET", "/users"); strings.Count(got, bob.id) != 1 || strings.Contains(got, "never") {
		t.Fatal(got)
	}

	wantText(t, e.admin("POST", "/role/id-anna/viewer"), "viewer, was creator", "still run: todo", "admin stop")
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "creator, was viewer")
	wantText(t, e.admin("POST", "/role/id-anna/none"), "none, was creator", "can't download", "still run: todo")
	if got := e.roles(); !reflect.DeepEqual(got, map[string]access.Role{bob.id: access.Viewer}) {
		t.Fatal(got)
	}
	if e.worker.apps["todo"].stopped {
		t.Fatal("stopped")
	}
	want := []string{"operator: id-anna creator", "operator: " + bob.id + " viewer", "operator: id-anna viewer", "operator: id-anna creator", "operator: id-anna none"}
	if got := e.audited(roleChanged); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}

	for _, path := range []string{"/role/id-anna/owner", "/role/id-anna/Creator", "/role/*/creator", "/role/a:b/creator", "/role/" + strings.Repeat("a", 65) + "/creator"} {
		if got := e.admin("POST", path); strings.Contains(got, "was") {
			t.Errorf("%s: %s", path, got)
		}
	}
	if got := e.audited(roleChanged); len(got) != len(want) || len(e.roles()) != 1 {
		t.Fatal("a refused change left a trace", got, e.roles())
	}

	s.Fail("stopped")
	wantText(t, e.admin("GET", "/users"), "anna", "unknown", "error:")
}

func TestARoleByUsername(t *testing.T) {
	e, _ := setupRoles(t)
	victim := "0b0b0b0b-0000-4000-8000-00000000000b" // hasn't visited yet
	for _, who := range []as{anna, {"id-1", "carl"}, {"id-2", "carl"}, {"id-3", "id-anna"}, {"id-4", victim}, {"id-5", "eve smith"}} {
		e.visit(who)
	}
	for who, want := range map[string]string{
		"anna":        "anna (id-anna): viewer, was none",
		"eve%20smith": "eve smith (id-5): viewer, was none",
		"id-1":        "carl (id-1): viewer, was none",
		victim:        victim + ": viewer, was none", // the ID, not id-4
	} {
		wantText(t, e.admin("POST", "/role/"+who+"/viewer"), want)
	}
	// An ID goes before somebody's name.
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "anna (id-anna): creator, was viewer")
	before := e.roles()
	wantText(t, e.admin("POST", "/role/carl/creator"), "more than one person", "id-1 or id-2")
	wantText(t, e.admin("POST", "/role/ana/creator"), "nobody with that name")
	want := map[string]access.Role{"id-anna": access.Creator, "id-1": access.Viewer, "id-5": access.Viewer, victim: access.Viewer}
	if got := e.roles(); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, before) {
		t.Fatal(got)
	}
}

func TestAFailedChangeCanBeRepeated(t *testing.T) {
	e, s := setupRoles(t)
	e.visit(anna)
	path := "/write"
	s.DropPath.Store(&path)
	s.Drop.Store(2)
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "Run the command again")
	if len(e.roles()) != 0 {
		t.Fatal(e.roles())
	}
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "anna (id-anna): creator, was none")
}

func TestFirstVisitSaysTheRole(t *testing.T) {
	e, s := setupRoles(t)
	bob := as{"0b0b0b0b-0000-4000-8000-00000000000b", "bob"}
	e.admin("POST", "/role/"+bob.id+"/viewer")
	e.visit(anna)
	e.visit(bob)
	s.Fail("stopped")
	e.visit(as{"id-carl", "carl"})
	want := "anna signed in for the first time. No role yet: /publisher admin role id-anna viewer; bob signed in for the first time, as a viewer. ID " + bob.id + "; carl signed in for the first time. ID id-carl, role unknown"
	if got := e.events(""); got != want {
		t.Fatal(got)
	}
}

// Nothing that a browser or an agent can send changes a role.
func TestNoWayToARoleFromOutside(t *testing.T) {
	e, s := setupRoles(t)
	e.role(anna, access.Creator)
	e.publish(anna, "todo")
	before, asked := e.roles(), len(e.audited(roleChanged))
	wrote := s.Writes.Load()
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		for _, path := range []string{"/users", "/role/id-bob/creator", "/admin/role/id-bob/creator", "/access-init", "/apps/todo", "/apps/todo/role/id-bob/creator", "/", "/connect"} {
			for _, who := range []as{anna, bob} {
				e.browse(who, method, path, url.Values{"user": {"id-bob"}, "role": {"creator"}}, nil)
			}
		}
	}
	e.must(anna, "list_apps", nil)
	if got := e.roles(); !reflect.DeepEqual(got, before) || len(e.audited(roleChanged)) != asked || s.Writes.Load() != wrote {
		t.Fatal(got)
	}
}
