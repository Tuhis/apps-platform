package publisher

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

func (e *env) operates(who as) bool {
	e.t.Helper()
	ok, err := e.p.access.May(e.t.Context(), who.id, access.Operate)
	if err != nil {
		e.t.Fatal(err)
	}
	return ok
}

func TestOperatorByCommand(t *testing.T) {
	e, _ := setupRoles(t)
	e.role(anna, access.Creator)
	// The one who never visited, and has no role.
	never := as{"0b0b0b0b-0000-4000-8000-00000000000b", "bob"}
	news := len(strings.Split(e.events(""), "; "))
	if got := e.admin("POST", "/operator/anna/on"); got != "anna (id-anna): an operator, was not an operator" {
		t.Fatal(got)
	}
	wantText(t, e.admin("POST", "/operator/"+never.id+"/on"), never.id+": an operator, was not", "never visited")
	if !e.operates(anna) || !e.operates(never) || e.operates(dave) {
		t.Fatal("not as told")
	}
	users := strings.Split(e.admin("GET", "/users"), "\n")
	if len(users) != 3 || !strings.HasSuffix(users[0], "OPERATOR") || strings.Join(strings.Fields(users[1])[2:], " ") != "creator "+strings.Fields(users[1])[3]+" 0 yes" ||
		strings.Join(strings.Fields(users[2]), " ") != "- "+never.id+" none never 0 yes" {
		t.Fatalf("%q", users)
	}
	// It isn't a role, and doesn't hide the last one either.
	if got := e.roles(); !reflect.DeepEqual(got, map[string]access.Role{anna.id: access.Creator}) {
		t.Fatal(got)
	}
	if got := e.audited(roleChanged); !reflect.DeepEqual(got, []string{"operator: id-anna creator"}) {
		t.Fatal(got)
	}
	// Whoever is left can be removed too.
	wantText(t, e.admin("POST", "/operator/"+never.id+"/off"), "not an operator, was an operator")
	wantText(t, e.admin("POST", "/operator/id-anna/off"), "anna (id-anna): not an operator, was an operator")
	if e.operates(anna) || e.operates(never) {
		t.Fatal("still an operator")
	}
	want := []string{"operator: id-anna on", "operator: " + never.id + " on", "operator: " + never.id + " off", "operator: id-anna off"}
	if got := e.audited(operatorChanged); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	wantNews := []string{"the operator made anna (id-anna) an operator", "the operator made " + never.id + " an operator",
		"the operator took the operator's rights from " + never.id, "the operator took the operator's rights from anna (id-anna)"}
	if got := strings.Split(e.events(""), "; ")[news:]; !reflect.DeepEqual(got, wantNews) {
		t.Fatalf("%q", got)
	}
	for _, path := range []string{"/operator/id-anna/yes", "/operator/*/on", "/operator/nobody/on"} {
		if got := e.admin("POST", path); strings.Contains(got, "was") {
			t.Errorf("%s: %s", path, got)
		}
	}
	if len(e.audited(operatorChanged)) != len(want) {
		t.Fatal("a refused change left a trace")
	}
}

func TestAFailedChangeOfAnOperatorCanBeRepeated(t *testing.T) {
	e, s := setupRoles(t)
	e.visit(anna)
	e.admin("POST", "/operator/id-anna/on")
	path := "/write"
	s.DropPath.Store(&path)
	s.Drop.Store(2)
	wantText(t, e.admin("POST", "/operator/id-anna/off"), "Try again")
	if !e.operates(anna) {
		t.Fatal("changed")
	}
	wantText(t, e.admin("POST", "/operator/id-anna/off"), "not an operator, was an operator")
	if e.operates(anna) {
		t.Fatal("not changed")
	}
}

// Whatever an agent of an operator calls, it can't make another one.
func TestNoToolMakesAnOperator(t *testing.T) {
	e, s := setupRoles(t)
	e.role(anna, access.Creator)
	e.admin("POST", "/operator/id-anna/on")
	wrote := s.Writes.Load()
	for _, tool := range e.tools() {
		if strings.Contains(tool, "operator") || strings.Contains(tool, "role") {
			t.Error("a tool called", tool)
		}
		e.raw(anna, "tools/call", map[string]any{"name": tool, "arguments": map[string]any{"app": "todo", "name": "todo", "user": "id-bob", "role": "operator", "kind": "error", "text": "x", "version": 1, "upload_id": "x"}})
	}
	if s.Writes.Load() != wrote || len(e.audited(operatorChanged)) != 1 {
		t.Fatal("a tool wrote to OpenFGA")
	}
}
