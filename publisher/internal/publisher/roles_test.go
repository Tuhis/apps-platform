package publisher

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

// setupRoles is setup with an OpenFGA that has the model.
func setupRoles(t *testing.T) (*env, *accesstest.Server) {
	t.Helper()
	e := setup(t)
	s := accesstest.New(t)
	e.cfg.Access = &s.Config
	e.start()
	if got := e.admin("POST", "/access-init"); !strings.Contains(got, "loaded the model") {
		t.Fatal(got)
	}
	return e, s
}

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

func TestOperatorSetsRoles(t *testing.T) {
	e, s := setupRoles(t)
	e.publish(anna, "todo")
	// Bob has never been here.
	wantText(t, e.admin("POST", "/role/id-bob/viewer"), "id-bob: viewer, was none", "never visited")
	wantText(t, e.admin("GET", "/users"), "-     id-bob   viewer  never")
	e.must(bob, "list_apps", nil)
	if got := e.admin("GET", "/users"); strings.Count(got, "id-bob") != 1 || strings.Contains(got, "never") {
		t.Fatal(got)
	}

	if got := e.admin("POST", "/role/id-anna/creator"); got != "anna (id-anna): creator, was none" {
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
	want := []string{"operator: id-bob viewer", "operator: id-anna creator", "operator: id-anna viewer", "operator: id-anna creator", "operator: id-anna none"}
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

func TestAccessStart(t *testing.T) {
	e, s := setupRoles(t)
	carl, dora, eve := as{"id-carl", "carl"}, as{"id-dora", "dora"}, as{"id-eve", "eve"}
	e.must(anna, "create_app", args{"name": "todo"})
	e.must(anna, "delete_app", args{"app": "todo"}) // counts all the same
	for _, who := range []as{bob, carl, dora, eve} {
		e.must(who, "list_apps", nil)
	}
	e.must(carl, "create_app", args{"name": "carls"})
	e.must(dora, "create_app", args{"name": "doras"})
	e.admin("POST", "/role/id-carl/creator")
	e.admin("POST", "/role/id-carl/none")
	e.admin("POST", "/role/id-eve/creator") // before she has created anything

	// OpenFGA goes away after the first one.
	path := "/write"
	s.DropPath.Store(&path)
	s.Drop.Store(2)
	wantText(t, e.admin("POST", "/access-start"), "id-anna may not have become creator")
	if got := e.roles(); len(got) != 1 {
		t.Fatal(got)
	}
	got := e.admin("POST", "/access-start")
	wantText(t, got, "anna (id-anna): now creator", "bob (id-bob): now viewer", "carl (id-carl): left without a role", "dora (id-dora): now creator", "eve (id-eve): creator already")
	want := map[string]access.Role{"id-anna": access.Creator, "id-bob": access.Viewer, "id-dora": access.Creator, "id-eve": access.Creator}
	if got := e.roles(); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	n := len(e.audited(roleChanged))
	e.admin("POST", "/access-start")
	if got := e.roles(); !reflect.DeepEqual(got, want) || len(e.audited(roleChanged)) != n {
		t.Fatal("a second run changed something", got)
	}

	// A role in the audit log that never arrived, though the record says other.
	path = "/write"
	s.Drop.Store(2)
	e.admin("POST", "/role/id-bob/creator")
	e.p.access.SetRole(t.Context(), "id-bob", access.None)
	wantText(t, e.admin("POST", "/access-start"), "bob (id-bob): now creator")

	// A removal that failed isn't passed over in silence.
	s.Drop.Store(2)
	e.admin("POST", "/role/id-eve/none")
	wantText(t, e.admin("POST", "/access-start"), "eve (id-eve): still creator, though you decided none. Run `admin role` again")

	e.cfg.Enforce = true
	e.start()
	wantText(t, e.admin("POST", "/access-start"), "enforced already")
}

func TestFirstVisitSaysTheRole(t *testing.T) {
	e, s := setupRoles(t)
	e.admin("POST", "/role/id-bob/viewer")
	e.must(anna, "list_apps", nil)
	e.must(bob, "list_apps", nil)
	s.Fail("stopped")
	e.must(as{"id-carl", "carl"}, "list_apps", nil)
	want := "anna signed in for the first time. No role yet: /publisher admin role id-anna viewer; bob signed in for the first time, as a viewer. ID id-bob; carl signed in for the first time. ID id-carl, role unknown"
	if got := e.events(""); got != want {
		t.Fatal(got)
	}
}

func TestWithoutOpenFGA(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	for _, c := range [][2]string{{"GET", "/users"}, {"POST", "/role/id-anna/creator"}, {"POST", "/access-init"}, {"POST", "/access-start"}} {
		wantText(t, e.admin(c[0], c[1]), "OpenFGA isn't configured")
	}
}

// Nothing that a browser or an agent can send changes a role.
func TestNoWayToARoleFromOutside(t *testing.T) {
	e, s := setupRoles(t)
	e.publish(anna, "todo")
	e.admin("POST", "/role/id-anna/creator")
	before, asked := e.roles(), len(e.audited(roleChanged))
	wrote := s.Writes.Load()
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		for _, path := range []string{"/users", "/role/id-bob/creator", "/admin/role/id-bob/creator", "/access-init", "/access-start", "/apps/todo", "/apps/todo/role/id-bob/creator", "/", "/connect"} {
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
