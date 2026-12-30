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
	wantText(t, e.admin("POST", "/role/id-bob/viewer"), "id-bob: viewer, was none", "never visited")
	wantText(t, e.admin("GET", "/users"), "-     id-bob   viewer   never")
	e.visit(bob)
	if got := e.admin("GET", "/users"); strings.Count(got, "id-bob") != 1 || strings.Contains(got, "never") {
		t.Fatal(got)
	}

	wantText(t, e.admin("POST", "/role/id-anna/viewer"), "viewer, was creator", "still run: todo", "admin stop")
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "creator, was viewer")
	wantText(t, e.admin("POST", "/role/id-anna/none"), "none, was creator", "can't download", "still run: todo")
	if got := e.roles(); !reflect.DeepEqual(got, map[string]access.Role{"id-bob": access.Viewer}) {
		t.Fatal(got)
	}
	if e.worker.apps["todo"].stopped {
		t.Fatal("stopped")
	}
	want := []string{"operator: id-anna creator", "operator: id-bob viewer", "operator: id-anna viewer", "operator: id-anna creator", "operator: id-anna none"}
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

func TestAFailedChangeCanBeRepeated(t *testing.T) {
	e, s := setupRoles(t)
	path := "/write"
	s.DropPath.Store(&path)
	s.Drop.Store(2)
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "Run the command again")
	if len(e.roles()) != 0 {
		t.Fatal(e.roles())
	}
	wantText(t, e.admin("POST", "/role/id-anna/creator"), "id-anna: creator, was none")
}

func TestFirstVisitSaysTheRole(t *testing.T) {
	e, s := setupRoles(t)
	e.admin("POST", "/role/id-bob/viewer")
	e.visit(anna)
	e.visit(bob)
	s.Fail("stopped")
	e.visit(as{"id-carl", "carl"})
	want := "anna signed in for the first time. No role yet: /publisher admin role id-anna viewer; bob signed in for the first time, as a viewer. ID id-bob; carl signed in for the first time. ID id-carl, role unknown"
	if got := e.events(""); got != want {
		t.Fatal(got)
	}
}

// Nothing that a browser or an agent can send changes a role.
func TestNoWayToARoleFromOutside(t *testing.T) {
	e, s := setupRoles(t)
	e.admin("POST", "/role/id-anna/creator")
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
