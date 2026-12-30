package registrar

import (
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/registrar/keycloaktest"
)

const (
	oneTime = "test-one-time-password"
	stolen  = "test-password-of-a-thief"
)

// The table in docs/03-invite-links.md of what the credential can do. An update
// of the login that changes a row must fail here. Each refusal is followed by the
// same request from an admin, so that it isn't refused for another reason.
func TestWhatTheCredentialCanDo(t *testing.T) {
	t.Parallel()
	s := keycloaktest.New(t)
	do := func(t *testing.T, token, method, path string, in any, want int) keycloaktest.Answer {
		t.Helper()
		a := s.Do(t, token, method, path, in)
		if a.Status != want {
			t.Fatalf("%s %s: %d and not %d: %s", method, path, a.Status, want, a.Body)
		}
		return a
	}
	account := func(t *testing.T, admin string, groups ...string) (id, name string) {
		t.Helper()
		name = keycloaktest.Name()
		return do(t, admin, "POST", "/users", keycloaktest.NewUser(name, oneTime, groups...), 201).ID(), name
	}
	password := map[string]any{"type": "password", "value": stolen, "temporary": false}
	disabled := map[string]any{"enabled": false}
	settings := map[string]any{"displayName": "Test"}
	in := func(t *testing.T, admin, id, group string) bool {
		t.Helper()
		return strings.Contains(do(t, admin, "GET", "/users/"+id+"/groups", nil, 200).Body, `"name":"`+group+`"`)
	}

	row := func(name string, f func(t *testing.T, cred, admin string)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, s.Credential(t), s.Admin(t)) // an admin's token lasts a minute
		})
	}

	row("make an account in the group", func(t *testing.T, cred, admin string) {
		id := do(t, cred, "POST", "/users", keycloaktest.NewUser(keycloaktest.Name(), oneTime, keycloaktest.Group), 201).ID()
		if !in(t, admin, id, keycloaktest.Group) {
			t.Error("it isn't in the group")
		}
	})
	row("make one outside it", func(t *testing.T, cred, admin string) {
		u := keycloaktest.NewUser(keycloaktest.Name(), oneTime)
		do(t, cred, "POST", "/users", u, 403)
		do(t, admin, "POST", "/users", u, 201)
	})
	row("make one in another group", func(t *testing.T, cred, admin string) {
		for _, groups := range [][]string{{keycloaktest.Other}, {keycloaktest.Group, keycloaktest.Other}} {
			u := keycloaktest.NewUser(keycloaktest.Name(), oneTime, groups...)
			do(t, cred, "POST", "/users", u, 403)
			do(t, admin, "POST", "/users", u, 201)
		}
	})
	row("make one with a name that exists", func(t *testing.T, cred, admin string) {
		for _, group := range [][]string{nil, {keycloaktest.Group}} {
			id, name := account(t, admin, group...)
			do(t, admin, "PUT", "/users/"+id, disabled, 204)
			before := do(t, admin, "GET", "/users/"+id, nil, 200).Body
			do(t, cred, "POST", "/users", keycloaktest.NewUser(name, stolen, keycloaktest.Group), 409)
			if after := do(t, admin, "GET", "/users/"+id, nil, 200).Body; after != before {
				t.Errorf("it changed: %s, before %s", after, before)
			}
			do(t, cred, "POST", "/users", keycloaktest.NewUser(keycloaktest.Name(), stolen, keycloaktest.Group), 201)
		}
	})
	row("touch an account outside the group", func(t *testing.T, cred, admin string) {
		for _, groups := range [][]string{nil, {keycloaktest.Other}} {
			id, name := account(t, admin, groups...)
			// A list shows nothing of it either. The admin's does.
			if a := s.Do(t, cred, "GET", "/users?username="+name, nil); strings.Contains(a.Body, id) {
				t.Error("the credential finds it: ", a.Body)
			}
			if a := do(t, admin, "GET", "/users?username="+name, nil, 200); !strings.Contains(a.Body, id) {
				t.Error("the admin doesn't find it: ", a.Body)
			}
			for _, r := range []struct {
				method, path string
				in           any
				works        int
			}{
				{"GET", "", nil, 200},
				{"PUT", "/reset-password", password, 204},
				{"PUT", "", map[string]any{"email": name + "@example.com"}, 204},
				{"PUT", "", disabled, 204},
				{"DELETE", "", nil, 204},
			} {
				before := do(t, admin, "GET", "/users/"+id, nil, 200).Body
				do(t, cred, r.method, "/users/"+id+r.path, r.in, 403)
				if after := do(t, admin, "GET", "/users/"+id, nil, 200).Body; after != before {
					t.Errorf("%s %s changed it: %s, before %s", r.method, r.path, after, before)
				}
				do(t, admin, r.method, "/users/"+id+r.path, r.in, r.works)
			}
		}
	})
	row("bring such an account into the group", func(t *testing.T, cred, admin string) {
		id, _ := account(t, admin)
		to := "/users/" + id + "/groups/" + s.Groups[keycloaktest.Group]
		do(t, cred, "PUT", to, nil, 403)
		if in(t, admin, id, keycloaktest.Group) {
			t.Error("it is in the group")
		}
		do(t, admin, "PUT", to, nil, 204)
	})
	row("change settings", func(t *testing.T, cred, admin string) {
		do(t, cred, "PUT", "", settings, 403)
		do(t, admin, "PUT", "", settings, 204)
	})
	row("reset, disable or delete an account in the group", func(t *testing.T, cred, admin string) {
		id, _ := account(t, admin, keycloaktest.Group)
		do(t, cred, "PUT", "/users/"+id+"/reset-password", password, 204)
		do(t, cred, "PUT", "/users/"+id, disabled, 204)
		do(t, cred, "DELETE", "/users/"+id, nil, 204)
		do(t, admin, "GET", "/users/"+id, nil, 404)
	})
	row("take an account out of the group", func(t *testing.T, cred, admin string) {
		id := do(t, cred, "POST", "/users", keycloaktest.NewUser(keycloaktest.Name(), oneTime, keycloaktest.Group), 201).ID()
		from := "/users/" + id + "/groups/" + s.Groups[keycloaktest.Group]
		do(t, cred, "DELETE", from, nil, 403)
		if !in(t, admin, id, keycloaktest.Group) {
			t.Error("it is no longer in the group")
		}
		do(t, admin, "DELETE", from, nil, 204)
		// That ends the credential's rights.
		do(t, cred, "PUT", "/users/"+id+"/reset-password", password, 403)
		do(t, admin, "PUT", "/users/"+id+"/reset-password", password, 204)
	})
	// Not in the table, and as bad as the rest if it worked: an account in the
	// group with rights of its own over the login.
	row("give an account a role in the login", func(t *testing.T, cred, admin string) {
		u := keycloaktest.NewUser(keycloaktest.Name(), oneTime, keycloaktest.Group)
		u["realmRoles"] = []string{"offline_access"}
		u["clientRoles"] = map[string]any{"realm-management": []string{"manage-users"}}
		a := do(t, cred, "POST", "/users", u, 201)
		id := a.ID()
		has := func(role string) bool {
			return strings.Contains(do(t, admin, "GET", "/users/"+id+"/role-mappings", nil, 200).Body, `"`+role+`"`)
		}
		if has("manage-users") || has("offline_access") {
			t.Error("made with a role")
		}
		var clients []struct{ ID string }
		parse(t, do(t, admin, "GET", "/clients?clientId=realm-management", nil, 200).Body, &clients)
		var role map[string]any
		parse(t, do(t, admin, "GET", "/clients/"+clients[0].ID+"/roles/manage-users", nil, 200).Body, &role)
		to := "/users/" + id + "/role-mappings/clients/" + clients[0].ID
		do(t, cred, "POST", to, []any{role}, 403)
		if has("manage-users") {
			t.Error("given the role")
		}
		do(t, admin, "POST", to, []any{role}, 204)
		if !has("manage-users") {
			t.Error("the admin's request should have worked")
		}
	})
}
