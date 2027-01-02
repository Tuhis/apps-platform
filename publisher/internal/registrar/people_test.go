package registrar

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/registrar/keycloaktest"
)

const missingID = "11111111-2222-3333-4444-555555555555"

func looking(t *testing.T, login, secretFile string) *env {
	t.Helper()
	e := start(t, login, "/nonexistent") // it needs no credential that makes accounts
	e.cfg.PeopleClient, e.cfg.PeopleSecretFile, e.peopleIn = keycloaktest.PeopleClient, secretFile, patient
	return e
}

func TestTellsAboutPeople(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	e := looking(t, kc.URL, kc.PeopleFile)
	admin := kc.Admin(t)
	make := func(more map[string]any, groups ...string) (id, name string) {
		t.Helper()
		name = keycloaktest.Name()
		u := keycloaktest.NewUser(name, oneTime, groups...)
		for k, v := range more {
			u[k] = v
		}
		a := kc.Do(t, admin, "POST", "/users", u)
		if a.Status != 201 {
			t.Fatal(a)
		}
		return a.ID(), name
	}
	mail := keycloaktest.Name() + "@example.com"
	full, fullName := make(map[string]any{"firstName": "Päivi", "lastName": "Mäkinen", "email": mail, "emailVerified": true}, keycloaktest.Group)
	bare, bareName := make(nil) // in no group
	off, offName := make(map[string]any{"enabled": false}, keycloaktest.Other)
	gone, _ := make(nil)
	ids := []string{full, gone, bare, off, missingID}
	c := e.client(t)
	before, err := c.People(t.Context(), ids)
	if err != nil || !before[1].There {
		t.Fatal(before, err)
	}
	if a := kc.Do(t, admin, "DELETE", "/users/"+gone, nil); a.Status != 204 {
		t.Fatal(a)
	}
	got, err := c.People(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	want := []Person{
		{ID: full, There: true, Enabled: true, Username: fullName, First: "Päivi", Last: "Mäkinen", Email: mail, Checked: true},
		{ID: gone},
		{ID: bare, There: true, Enabled: true, Username: bareName},
		{ID: off, There: true, Username: offName},
		{ID: missingID},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%+v, not %+v", got[i], want[i])
		}
	}
	for _, private := range []string{fullName, mail, full, "Mäkinen"} {
		if strings.Contains(e.log.String(), private) {
			t.Error("in the log: ", private)
		}
	}
	if !strings.Contains(e.log.String(), `"asked":5,"missing":2`) {
		t.Error(e.log)
	}

	// A login that can't tell must not look like one where they are missing.
	for name, change := range map[string]func(*Config){
		"a credential that may not look": func(c *Config) { c.PeopleClient, c.PeopleSecretFile = c.ClientID, kc.SecretFile },
		"a wrong secret":                 func(c *Config) { c.PeopleSecretFile = kc.SecretFile },
		"another realm":                  func(c *Config) { c.Realm = "nope" },
	} {
		e := looking(t, kc.URL, kc.PeopleFile)
		change(&e.cfg)
		if got, err := e.client(t).People(t.Context(), []string{gone}); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// What the credential could do, if it did get out. Each refusal is followed by the
// same request from an admin.
func TestTheCredentialForLookingChangesNothing(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	look, admin := kc.Looking(t), kc.Admin(t)
	name := keycloaktest.Name()
	made := kc.Do(t, admin, "POST", "/users", keycloaktest.NewUser(name, oneTime, keycloaktest.Group))
	if made.Status != 201 {
		t.Fatal(made)
	}
	user := "/users/" + made.ID()
	if a := kc.Do(t, look, "GET", user, nil); a.Status != 200 {
		t.Fatal("it can't look: ", a)
	}
	for _, r := range []struct {
		method, path string
		in           any
		works        int
	}{
		{"PUT", user, map[string]any{"firstName": "X"}, 204},
		{"PUT", user, map[string]any{"enabled": false}, 204},
		{"PUT", user + "/reset-password", map[string]any{"type": "password", "value": stolen}, 204},
		{"POST", user + "/logout", nil, 204},
		{"PUT", user + "/groups/" + kc.Groups[keycloaktest.Other], nil, 204},
		{"DELETE", user + "/groups/" + kc.Groups[keycloaktest.Group], nil, 204},
		{"POST", "/users", keycloaktest.NewUser(keycloaktest.Name(), oneTime), 201},
		{"PUT", "", map[string]any{"displayName": "Test"}, 204},
		{"GET", "/clients", nil, 200}, // their secrets
		{"DELETE", user, nil, 204},
	} {
		before := kc.Do(t, admin, "GET", user, nil).Body
		if a := kc.Do(t, look, r.method, r.path, r.in); a.Status != 403 {
			t.Errorf("%s %s: %d %s", r.method, r.path, a.Status, a.Body)
		}
		if after := kc.Do(t, admin, "GET", user, nil).Body; after != before {
			t.Errorf("%s %s changed it: %s, before %s", r.method, r.path, after, before)
		}
		if a := kc.Do(t, admin, r.method, r.path, r.in); a.Status != r.works {
			t.Errorf("an admin's %s %s: %d %s", r.method, r.path, a.Status, a.Body)
		}
	}
}

// loginOf answers about accounts like the real one, except for the ID "odd".
func loginOf(t *testing.T, odd http.HandlerFunc, own bool) string {
	token := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"own"}`)) + ".sig"
	mux := http.NewServeMux()
	mux.HandleFunc("POST /realms/test/protocol/openid-connect/token", func(rw http.ResponseWriter, r *http.Request) {
		if r.FormValue("client_id") != keycloaktest.PeopleClient || r.FormValue("client_secret") != "test-secret" {
			rw.WriteHeader(401)
			return
		}
		json.NewEncoder(rw).Encode(map[string]string{"access_token": token})
	})
	mux.HandleFunc("GET /admin/realms/test/users/{id}", func(rw http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		switch {
		case r.Header.Get("Authorization") != "Bearer "+token:
			rw.WriteHeader(401)
		case id == "odd":
			odd(rw, r)
		case id == "gone" || id == "own" && !own:
			rw.WriteHeader(404)
			io.WriteString(rw, `{"error":"User not found"}`)
		default:
			io.WriteString(rw, `{"id":"`+id+`","username":"name-of-`+id+`","enabled":true}`)
		}
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s.URL
}

func says(status int, body string) http.HandlerFunc {
	return func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(status)
		io.WriteString(rw, body)
	}
}

func TestTellsAboutEveryoneOrNobody(t *testing.T) {
	t.Parallel()
	secret := file(t, "test-secret")
	ids := []string{"a", "gone", "odd"}
	for i := range 30 {
		ids = append(ids, "more-"+string(rune('a'+i%26)))
	}
	ask := func(odd http.HandlerFunc, own bool) ([]Person, error) {
		return looking(t, loginOf(t, odd, own), secret).client(t).People(t.Context(), ids)
	}
	good := says(200, `{"id":"odd","username":"x","enabled":false}`)
	got, err := ask(good, true)
	if err != nil || len(got) != len(ids) || got[1].There || !got[2].There || got[2].Enabled || got[32].Username != "name-of-"+ids[32] {
		t.Fatal(got, err)
	}
	for name, odd := range map[string]http.HandlerFunc{
		"refused":             says(403, `{"error":"HTTP 403 Forbidden"}`),
		"token not taken":     says(401, ``),
		"broken":              says(500, `{"error":"User not found"}`),
		"no realm":            says(404, `{"error":"Realm not found."}`),
		"a proxy's 404":       says(404, `<html>User not found`),
		"an empty 404":        says(404, ``),
		"a page":              says(200, `<html>`),
		"nothing":             says(200, `{}`),
		"somebody else":       says(200, `{"id":"a","username":"x","enabled":true}`),
		"no name":             says(200, `{"id":"odd","enabled":true}`),
		"not whether enabled": says(200, `{"id":"odd","username":"x"}`),
		"a redirect": func(rw http.ResponseWriter, r *http.Request) {
			http.Redirect(rw, r, "/admin/realms/test/users/gone", http.StatusFound)
		},
		"cut off": func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Length", "100")
			io.WriteString(rw, `{"id":"odd"`)
		},
	} {
		if got, err := ask(odd, true); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got, err := ask(good, false); err == nil {
		t.Errorf("without its own account: %+v", got)
	}
	if got, err := looking(t, "http://127.0.0.1:1", secret).client(t).People(t.Context(), ids); err == nil {
		t.Error(got)
	}
	slow := looking(t, loginOf(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, true), secret)
	slow.peopleIn = 100 * time.Millisecond
	if got, err := slow.client(t).People(t.Context(), ids); err == nil {
		t.Error(got)
	}
}

// The publisher must not take another answer for one about those it asked for.
func TestTheAnswerIsAboutThoseAskedFor(t *testing.T) {
	t.Parallel()
	for body, good := range map[string]bool{
		`{"people":[{"id":"a","there":true},{"id":"b"}]}`: true,
		`{"people":[{"id":"b"},{"id":"a"}]}`:              false,
		`{"people":[{"id":"a"}]}`:                         false,
		`{"people":[]}`:                                   false,
		`{}`:                                              false,
		`<html>`:                                          false,
	} {
		s := httptest.NewServer(says(200, body))
		got, err := NewClient(s.URL, file(t, testKey)).People(t.Context(), []string{"a", "b"})
		if s.Close(); (err == nil) != good {
			t.Errorf("%s: %+v %v", body, got, err)
		}
	}
}

func TestRefusesAnyOtherOrderAboutPeople(t *testing.T) {
	t.Parallel()
	e := looking(t, loginOf(t, says(500, ""), true), file(t, "test-secret"))
	const good, key = `{"ids":["a","gone"]}`, "Bearer " + testKey
	send := func(url, method, path, body, key string) int {
		t.Helper()
		r, _ := http.NewRequest(method, url+path, strings.NewReader(body))
		r.Header.Set("Authorization", key)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	many := func(n int) string { return `{"ids":["a"` + strings.Repeat(`,"a"`, n-1) + `]}` }
	for name, c := range map[string]struct {
		method, path, body, key string
		want                    int
	}{
		"right":        {"POST", peoplePath, good, key, 200},
		"the most":     {"POST", peoplePath, many(MostPeople), key, 200},
		"too many":     {"POST", peoplePath, many(MostPeople + 1), key, 400},
		"no key":       {"POST", peoplePath, good, "", 401},
		"wrong key":    {"POST", peoplePath, good, key + "x", 401},
		"GET":          {"GET", peoplePath, "", key, 405},
		"below":        {"POST", peoplePath + "/a", good, key, 404},
		"query":        {"POST", peoplePath + "?a=b", good, key, 404},
		"nothing":      {"POST", peoplePath, "", key, 400},
		"nobody":       {"POST", peoplePath, `{"ids":[]}`, key, 400},
		"two":          {"POST", peoplePath, good + good, key, 400},
		"more":         {"POST", peoplePath, `{"ids":["a"],"realm":"master"}`, key, 400},
		"not an ID":    {"POST", peoplePath, `{"ids":["a","../clients"]}`, key, 400},
		"an empty one": {"POST", peoplePath, `{"ids":["a",""]}`, key, 400},
		"too long":     {"POST", peoplePath, good + strings.Repeat(" ", 80<<10), key, 400},
	} {
		if got := send(e.url, c.method, c.path, c.body, c.key); got != c.want {
			t.Errorf("%s: %d", name, got)
		}
	}
	// Without its client there is no such order.
	if got := send(start(t, "http://127.0.0.1:1", "/nonexistent").url, "POST", peoplePath, good, key); got != 404 {
		t.Error(got)
	}
}
