package access_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/access/accesstest"
)

func TestRoles(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	for _, step := range []struct {
		role          access.Role
		publish, open bool
	}{{access.None, false, false}, {access.Viewer, false, true}, {access.Creator, true, true}, {access.Creator, true, true}, {access.Viewer, false, true}, {access.None, false, false}, {access.None, false, false}} {
		if err := c.SetRole(t.Context(), "anna", step.role); err != nil {
			t.Fatal(step.role, err)
		}
		for q, want := range map[access.Question]bool{access.Publish: step.publish, access.OpenApps: step.open} {
			if got, err := c.May(t.Context(), "anna", q); err != nil || got != want {
				t.Fatalf("%s, %s: %v %v", step.role, q, got, err)
			}
			if got, err := c.May(t.Context(), "bob", q); err != nil || got {
				t.Fatalf("someone else %s: %v %v", q, got, err)
			}
		}
		all, err := c.Roles(t.Context())
		want := map[string]access.Role{"anna": step.role}
		if step.role == access.None {
			want = map[string]access.Role{}
		}
		if err != nil || !reflect.DeepEqual(all, want) {
			t.Fatal(all, err)
		}
	}
	for _, id := range []string{"", "*", "a:b", "group:x#member", strings.Repeat("a", 65), "a b", "a\n"} {
		if err := c.SetRole(t.Context(), id, access.Creator); err == nil {
			t.Errorf("a role for %q", id)
		}
		if ok, err := c.May(t.Context(), id, access.OpenApps); err == nil || ok {
			t.Errorf("an answer for %q", id)
		}
	}
	if err := c.SetRole(t.Context(), "anna", "owner"); err == nil {
		t.Error("a role that there isn't")
	}
}

func TestManyRoles(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	for i := range 120 { // more than a page
		if err := c.SetRole(t.Context(), fmt.Sprintf("id-%d", i), access.Viewer); err != nil {
			t.Fatal(err)
		}
	}
	if all, err := c.Roles(t.Context()); err != nil || len(all) != 120 {
		t.Fatal(len(all), err)
	}
}

// Only two clear yeses open an app.
func TestMayOpen(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	add := func(app string, grants ...access.Grant) {
		t.Helper()
		none, err := c.App(t.Context(), app)
		if err != nil || none.Revision != -1 {
			t.Fatal(none, err)
		}
		if err := c.ChangeApp(t.Context(), app, none, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := c.ChangeApp(t.Context(), app, &access.AppAccess{}, 1, grants, nil); err != nil {
			t.Fatal(err)
		}
	}
	for user, role := range map[string]access.Role{"anna": access.Creator, "bob": access.Viewer, "carl": access.Viewer, "erin": access.Creator} {
		if err := c.SetRole(t.Context(), user, role); err != nil {
			t.Fatal(err)
		}
	}
	add("mine", access.Owner("anna"), access.Guest("bob"), access.Guest("dave"))
	add("open", access.Owner("dave"), access.Everyone)
	type answer struct{ apps, this bool }
	for app, all := range map[string]map[string]answer{
		"mine": {"anna": {true, true}, "bob": {true, true}, "carl": {true, false}, "erin": {true, false}, "dave": {}},
		"open": {"anna": {true, true}, "bob": {true, true}, "carl": {true, true}, "erin": {true, true}, "dave": {}},
		"none": {"anna": {true, false}, "bob": {true, false}, "dave": {}},
		"":     {"anna": {true, false}, "dave": {}},
	} {
		for user, want := range all {
			if apps, this, err := c.MayOpen(t.Context(), user, app); err != nil || (answer{apps, this}) != want {
				t.Errorf("%s, %q: %v %v %v", user, app, apps, this, err)
			}
		}
	}
	for _, how := range accesstest.Failures {
		s.Fail(how)
		start := time.Now()
		if apps, this, err := c.MayOpen(t.Context(), "anna", "mine"); apps || this || err == nil || time.Since(start) > 3*time.Second {
			t.Error(how, apps, this, err, time.Since(start))
		}
		if a, err := c.App(t.Context(), "mine"); err == nil { // or all of it would look removed
			t.Error(how, a)
		}
	}
}

// A changed role counts from the next question, whichever server gets it.
func TestNoOldAnswers(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	one, two := s.Client(t), access.New(s.Other(t).Config, slog.New(slog.DiscardHandler))
	for i := range 300 {
		role, want := access.Creator, true
		if i%2 == 1 {
			role, want = access.Viewer, false
		}
		writer, reader := one, two
		if i%4 >= 2 {
			writer, reader = two, one
		}
		if err := writer.SetRole(t.Context(), "anna", role); err != nil {
			t.Fatal(err)
		}
		if got, err := reader.May(t.Context(), "anna", access.Publish); err != nil || got != want {
			t.Fatalf("change %d: %v %v", i, got, err)
		}
	}
}

func TestFailuresAreNoAnswer(t *testing.T) {
	t.Parallel()
	for _, how := range accesstest.Failures {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := accesstest.New(t)
			known := s.Client(t)
			if err := known.SetRole(t.Context(), "anna", access.Creator); err != nil {
				t.Fatal(err)
			}
			if ok, err := known.May(t.Context(), "anna", access.Publish); !ok || err != nil {
				t.Fatal(ok, err)
			}
			s.Fail(how)
			for name, c := range map[string]*access.Client{"knows the model": known, "doesn't yet": access.New(s.Config, slog.New(slog.DiscardHandler))} {
				start := time.Now()
				if ok, err := c.May(t.Context(), "anna", access.Publish); ok || err == nil {
					t.Fatalf("%s: %v %v", name, ok, err)
				}
				if took := time.Since(start); took > 3*time.Second {
					t.Fatalf("%s: took %v", name, took)
				}
				var m strings.Builder
				c.WriteMetrics(&m, "x")
				if !strings.Contains(m.String(), "x_openfga_up 0") || !strings.Contains(m.String(), `{answer="failed"} 1`) {
					t.Fatal(m.String())
				}
			}
			s.Fail("")
			if ok, err := known.May(t.Context(), "anna", access.Publish); !ok || err != nil {
				t.Fatal("after it came back:", ok, err)
			}
		})
	}
}

func TestOneLostRequestIsRepeated(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	c.May(t.Context(), "anna", access.Publish)
	s.Drop.Store(1)
	if _, err := c.May(t.Context(), "anna", access.Publish); err != nil {
		t.Fatal(err)
	}
}

func TestWaitsForTheModel(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	s.Fail("stopped")
	go c.Run(t.Context())
	time.Sleep(100 * time.Millisecond)
	if c.Ready() {
		t.Fatal("ready without OpenFGA")
	}
	s.Fail("")
	time.Sleep(1500 * time.Millisecond)
	if c.Ready() {
		t.Fatal("ready without the model")
	}
	s.Client(t)
	for end := time.Now().Add(5 * time.Second); !c.Ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not ready")
		}
	}
	s.Fail("stopped")
	c.May(t.Context(), "anna", access.Publish)
	if !c.Ready() {
		t.Fatal("no longer ready, so nobody would learn why they are refused")
	}
}

// post sends a request to the server itself.
func post(t *testing.T, s *accesstest.Server, path, body string) map[string]any {
	t.Helper()
	key, _ := os.ReadFile(s.Config.KeyFile)
	method := http.MethodPost
	if body == "" {
		method = http.MethodGet
	}
	r, _ := http.NewRequest(method, s.Config.URL+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatal(resp.Status, string(b))
	}
	var v map[string]any
	json.Unmarshal(b, &v)
	return v
}

func TestInit(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	first, err := c.Init(t.Context())
	if err != nil || !strings.HasPrefix(first, "created the store. loaded the model: ") {
		t.Fatal(first, err)
	}
	again, err := c.Init(t.Context())
	if err != nil || again != "the model is there already: "+first[strings.LastIndex(first, " ")+1:] {
		t.Fatal(again, err)
	}
	if err := c.SetRole(t.Context(), "anna", access.Viewer); err != nil {
		t.Fatal(err)
	}

	// A later release's model, with groups. This release goes on with its own,
	// also when it starts again, and the roles are the same ones.
	store := post(t, s, "/stores?name="+s.Config.Store, "")["stores"].([]any)[0].(map[string]any)["id"].(string)
	newer := `{"schema_version":"1.1","type_definitions":[{"type":"user"},
		{"type":"group","relations":{"member":{"this":{}}},"metadata":{"relations":{"member":{"directly_related_user_types":[{"type":"user"}]}}}},
		{"type":"platform","relations":{"creator":{"this":{}},"viewer":{"union":{"child":[{"this":{}},{"computedUserset":{"relation":"creator"}}]}},
		"can_publish":{"computedUserset":{"relation":"viewer"}},"can_open_apps":{"computedUserset":{"relation":"viewer"}}},
		"metadata":{"relations":{"creator":{"directly_related_user_types":[{"type":"user"}]},"viewer":{"directly_related_user_types":[{"type":"user"},{"type":"group","relation":"member"}]}}}}]}`
	newID := post(t, s, "/stores/"+store+"/authorization-models", newer)["authorization_model_id"]
	for name, c := range map[string]*access.Client{"running": c, "started again": access.New(s.Config, slog.New(slog.DiscardHandler))} {
		if ok, err := c.May(t.Context(), "anna", access.Publish); ok || err != nil { // the newer one allows it
			t.Fatal(name, ok, err)
		}
		if ok, err := c.May(t.Context(), "anna", access.OpenApps); !ok || err != nil {
			t.Fatal(name, ok, err)
		}
	}
	got := post(t, s, "/stores/"+store+"/check", fmt.Sprintf(`{"authorization_model_id":%q,"tuple_key":{"user":"user:anna","relation":"can_publish","object":"platform:apps"}}`, newID))
	if got["allowed"] != true {
		t.Fatal("the role is lost under the newer model", got)
	}
	if text, err := c.Init(t.Context()); err != nil || text != again {
		t.Fatal(text, err)
	}

	// Which of two stores is ours can't be told, so neither is used.
	post(t, s, "/stores", fmt.Sprintf(`{"name":%q}`, s.Config.Store))
	if ok, err := access.New(s.Config, slog.New(slog.DiscardHandler)).May(t.Context(), "anna", access.OpenApps); ok || err == nil {
		t.Fatal(ok, err)
	}
}

// A database restored from before the model was loaded gets it again, with
// another ID.
func TestLooksAgainWhenTheModelIsGone(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	model, _ := os.ReadFile("model.json")
	id := "old"
	fake := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/stores":
			fmt.Fprintf(rw, `{"stores":[{"id":"s","name":%q}]}`, s.Config.Store)
		case r.Method == http.MethodGet:
			fmt.Fprintf(rw, `{"authorization_models":[{"id":%q,%s]}`, id, strings.TrimSpace(string(model))[1:])
		case !strings.Contains(string(b), `"`+id+`"`): // as the real one answers
			rw.WriteHeader(http.StatusBadRequest)
			io.WriteString(rw, `{"code":"authorization_model_not_found","message":"Authorization Model 'old' not found"}`)
		default:
			io.WriteString(rw, `{"allowed":true}`)
		}
	}))
	defer fake.Close()
	s.Config.URL = fake.URL
	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	if ok, err := c.May(t.Context(), "anna", access.OpenApps); !ok || err != nil {
		t.Fatal(ok, err)
	}
	id = "new"
	if ok, err := c.May(t.Context(), "anna", access.OpenApps); ok || err == nil {
		t.Fatal(ok, err)
	}
	if ok, err := c.May(t.Context(), "anna", access.OpenApps); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestACallerThatLeftIsNoFailure(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	c.May(t.Context(), "anna", access.OpenApps)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, err := c.May(ctx, "anna", access.OpenApps); ok || err == nil {
		t.Fatal(ok, err)
	}
	var m strings.Builder
	c.WriteMetrics(&m, "x")
	if !strings.Contains(m.String(), "x_openfga_up 1") || !strings.Contains(m.String(), `{answer="failed"} 0`) {
		t.Fatal(m.String())
	}
}

func TestABadIDSaysNothingAboutOpenFGA(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	c.May(t.Context(), "anna", access.OpenApps)
	c.May(t.Context(), "", access.OpenApps)
	var m strings.Builder
	c.WriteMetrics(&m, "x")
	if !strings.Contains(m.String(), "x_openfga_up 1") || !strings.Contains(m.String(), `{answer="failed"} 1`) {
		t.Fatal(m.String())
	}
}

// fake answers May's question with one text after another.
func fake(t *testing.T, store string, answers ...string) string {
	model, _ := os.ReadFile("model.json")
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/stores":
			fmt.Fprintf(rw, `{"stores":[{"id":"s","name":%q}]}`, store)
		case r.Method == http.MethodGet:
			fmt.Fprintf(rw, `{"authorization_models":[{"id":"m",%s]}`, strings.TrimSpace(string(model))[1:])
		default:
			io.WriteString(rw, answers[0])
			answers = answers[1:]
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestHalfOfABadAnswerIsForgotten(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	s.Config.URL = fake(t, s.Config.Store, `{"allowed":true,"allowed":"x"}`, `{}`)
	if ok, err := access.New(s.Config, slog.New(slog.DiscardHandler)).May(t.Context(), "anna", access.OpenApps); ok || err == nil {
		t.Fatal(ok, err)
	}
}

func TestAModelForEveryoneIsNotOurs(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	model, _ := os.ReadFile("model.json")
	open := strings.ReplaceAll(string(model), `"directly_related_user_types": [{"type": "user"}]`, `"directly_related_user_types": [{"type": "user", "wildcard": {}}]`)
	store := post(t, s, "/stores", fmt.Sprintf(`{"name":%q}`, s.Config.Store))["id"].(string)
	post(t, s, "/stores/"+store+"/authorization-models", open)
	if text, err := access.New(s.Config, slog.New(slog.DiscardHandler)).Init(t.Context()); err != nil || !strings.HasPrefix(text, "loaded the model") {
		t.Fatal(text, err)
	}
}

// A later release may keep other relations beside the roles.
func TestARelationThatIsNoRoleIsNotShown(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	if err := c.SetRole(t.Context(), "anna", access.Viewer); err != nil {
		t.Fatal(err)
	}
	store := post(t, s, "/stores?name="+s.Config.Store, "")["stores"].([]any)[0].(map[string]any)["id"].(string)
	newer := `{"schema_version":"1.1","type_definitions":[{"type":"user"},{"type":"platform",
		"relations":{"creator":{"this":{}},"viewer":{"this":{}},"helper":{"this":{}}},
		"metadata":{"relations":{"creator":{"directly_related_user_types":[{"type":"user"}]},"viewer":{"directly_related_user_types":[{"type":"user"}]},"helper":{"directly_related_user_types":[{"type":"user"}]}}}}]}`
	id := post(t, s, "/stores/"+store+"/authorization-models", newer)["authorization_model_id"]
	for _, who := range []string{"anna", "bob"} {
		post(t, s, "/stores/"+store+"/write", fmt.Sprintf(`{"authorization_model_id":%q,"writes":{"tuple_keys":[{"user":"user:%s","relation":"helper","object":"platform:apps"}]}}`, id, who))
	}
	if all, err := c.Roles(t.Context()); err != nil || !reflect.DeepEqual(all, map[string]access.Role{"anna": access.Viewer}) {
		t.Fatal(all, err)
	}
}

func TestAnOperatorHasNoRole(t *testing.T) {
	t.Parallel()
	c := accesstest.New(t).Client(t)
	want := func(user string, operate, publish, open bool) {
		t.Helper()
		for q, want := range map[access.Question]bool{access.Operate: operate, access.Publish: publish, access.OpenApps: open} {
			if got, err := c.May(t.Context(), user, q); err != nil || got != want {
				t.Fatalf("%s, %s: %v %v", user, q, got, err)
			}
		}
	}
	set := func(user string, on bool) {
		t.Helper()
		if err := c.SetOperator(t.Context(), user, on); err != nil {
			t.Fatal(err)
		}
	}
	want("anna", false, false, false)
	for range 2 { // it can be repeated
		set("anna", true)
	}
	want("anna", true, false, false)
	if err := c.SetRole(t.Context(), "anna", access.Creator); err != nil {
		t.Fatal(err)
	}
	if err := c.SetRole(t.Context(), "bob", access.Creator); err != nil {
		t.Fatal(err)
	}
	want("anna", true, true, true)
	want("bob", false, true, true)
	all, err := c.Standing(t.Context())
	if err != nil || !reflect.DeepEqual(all, &access.Standing{Roles: map[string]access.Role{"anna": access.Creator, "bob": access.Creator}, Operators: map[string]bool{"anna": true}}) {
		t.Fatal(all, err)
	}
	// Neither change touches the other.
	if err := c.SetRole(t.Context(), "anna", access.None); err != nil {
		t.Fatal(err)
	}
	want("anna", true, false, false)
	for range 2 {
		set("anna", false)
	}
	want("anna", false, false, false)
	for _, id := range []string{"", "*", "a:b", "group:x#member", strings.Repeat("a", 65)} {
		if c.SetOperator(t.Context(), id, true) == nil {
			t.Errorf("an operator called %q", id)
		}
	}
}

// before is the model of the releases before NC8.
const before = `{"schema_version":"1.1","type_definitions":[{"type":"user"},{"type":"platform","relations":{
	"creator":{"this":{}},"viewer":{"union":{"child":[{"this":{}},{"computedUserset":{"relation":"creator"}}]}},
	"can_publish":{"computedUserset":{"relation":"creator"}},"can_open_apps":{"computedUserset":{"relation":"viewer"}}},
	"metadata":{"relations":{"creator":{"directly_related_user_types":[{"type":"user"}]},"viewer":{"directly_related_user_types":[{"type":"user"}]}}}}]}`

func TestAnOlderReleaseBesideTheOperators(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	store := post(t, s, "/stores", fmt.Sprintf(`{"name":%q}`, s.Config.Store))["id"].(string)
	old := post(t, s, "/stores/"+store+"/authorization-models", before)["authorization_model_id"].(string)
	write := func(what, user, relation string) {
		post(t, s, "/stores/"+store+"/write", fmt.Sprintf(`{"authorization_model_id":%q,%q:{"tuple_keys":[{"user":"user:%s","relation":%q,"object":"platform:apps"}]}}`, old, what, user, relation))
	}
	allowed := func(user, question string) bool {
		return post(t, s, "/stores/"+store+"/check", fmt.Sprintf(`{"authorization_model_id":%q,"tuple_key":{"user":"user:%s","relation":%q,"object":"platform:apps"}}`, old, user, question))["allowed"] == true
	}
	write("writes", "anna", "creator")

	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	if ok, err := c.May(t.Context(), "anna", access.Publish); ok || err == nil {
		t.Fatal("an answer without this release's model", ok, err)
	}
	if done, err := c.Init(t.Context()); err != nil || !strings.HasPrefix(done, "loaded the model: ") {
		t.Fatal(done, err)
	}
	for _, who := range []string{"anna", "bob"} {
		if err := c.SetOperator(t.Context(), who, true); err != nil {
			t.Fatal(err)
		}
	}
	// The roles are the same, and being an operator is no right there.
	if ok, err := c.May(t.Context(), "anna", access.Publish); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !allowed("anna", "can_publish") || allowed("bob", "can_publish") || allowed("bob", "can_open_apps") {
		t.Fatal("the older release answers something else than before")
	}
	// What it changes counts here too.
	write("deletes", "anna", "creator")
	write("writes", "carl", "viewer")
	want := &access.Standing{Roles: map[string]access.Role{"carl": access.Viewer}, Operators: map[string]bool{"anna": true, "bob": true}}
	if got, err := c.Standing(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
}

// Only one of MayOpen's two questions fails.
func TestHalfAnAnswerOpensNothing(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	c.SetRole(t.Context(), "anna", access.Viewer)
	none, _ := c.App(t.Context(), "todo")
	if err := errors.Join(c.ChangeApp(t.Context(), "todo", none, 0, nil, nil), c.ChangeApp(t.Context(), "todo", &access.AppAccess{}, 1, []access.Grant{access.Guest("anna")}, nil)); err != nil {
		t.Fatal(err)
	}
	to, _ := url.Parse(s.Config.URL)
	proxy := httputil.NewSingleHostReverseProxy(to)
	var fails string
	front := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if fails != "" && strings.Contains(string(b), fails) {
			http.Error(rw, "x", http.StatusInternalServerError)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		proxy.ServeHTTP(rw, r)
	}))
	defer front.Close()
	s.Config.URL = front.URL
	c = access.New(s.Config, slog.New(slog.DiscardHandler))
	if _, ok, err := c.MayOpen(t.Context(), "anna", "todo"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, fails = range []string{`"can_open"`, `"can_open_apps"`} {
		if apps, this, err := c.MayOpen(t.Context(), "anna", "todo"); apps || this || err == nil {
			t.Error(fails, apps, this, err)
		}
	}
	// Someone without a role is refused whatever the other answer is.
	fails = `"can_open"`
	if apps, this, err := c.MayOpen(t.Context(), "bob", "todo"); apps || this || err != nil {
		t.Error(apps, this, err)
	}
}

// Opening answers for many apps what MayOpen does for each.
func TestOpening(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	for user, role := range map[string]access.Role{"anna": access.Creator, "bob": access.Viewer, "carl": access.Viewer} {
		if err := c.SetRole(t.Context(), user, role); err != nil {
			t.Fatal(err)
		}
	}
	var apps []string
	for i := range 110 { // three requests
		app := fmt.Sprintf("app-%d", i)
		apps = append(apps, app)
		grants := [][]access.Grant{{access.Owner("anna")}, {access.Owner("anna"), access.Guest("bob"), access.Guest("dave")}, {access.Owner("anna"), access.Everyone}}[i%3]
		none := &access.AppAccess{Revision: -1}
		if err := errors.Join(c.ChangeApp(t.Context(), app, none, 0, nil, nil), c.ChangeApp(t.Context(), app, &access.AppAccess{}, 1, grants, nil)); err != nil {
			t.Fatal(err)
		}
	}
	apps = append(apps, "never-was")
	for user, want := range map[string]int{"anna": 110, "bob": 73, "carl": 36, "dave": 0, "nobody": 0} {
		open, err := c.Opening(t.Context(), user, apps)
		if err != nil || len(open) != want || open["never-was"] {
			t.Errorf("%s: %d, not %d: %v", user, len(open), want, err)
		}
		for _, app := range []string{"app-0", "app-1", "app-2", "app-48", "app-49", "app-50", "app-108", "app-109", "never-was"} {
			if _, ok, err := c.MayOpen(t.Context(), user, app); err != nil || ok != open[app] {
				t.Errorf("%s, %s: MayOpen says %v, %v", user, app, ok, err)
			}
		}
	}
	if open, err := c.Opening(t.Context(), "user:*", apps); err == nil || open != nil {
		t.Error("not a user's ID", open)
	}
	asked := s.Asked.Load()
	if open, err := c.Opening(t.Context(), "bob", nil); err != nil || len(open) != 0 || s.Asked.Load() != asked {
		t.Error("asks about nothing", open, err)
	}
	for _, how := range accesstest.Failures {
		s.Fail(how)
		start := time.Now()
		if open, err := c.Opening(t.Context(), "bob", apps); err == nil || open != nil || time.Since(start) > 3*time.Second {
			t.Error(how, len(open), err, time.Since(start))
		}
	}
}

// One answer that is missing or wrong is no answer at all.
func TestPartOfAnAnswerListsNothing(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	s.Client(t)
	to, _ := url.Parse(s.Config.URL)
	proxy := httputil.NewSingleHostReverseProxy(to)
	answer := ""
	front := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/batch-check") {
			io.WriteString(rw, answer)
			return
		}
		proxy.ServeHTTP(rw, r)
	}))
	defer front.Close()
	s.Config.URL = front.URL
	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	const yes, no = `{"allowed":true}`, `{"allowed":false}`
	for _, try := range []struct {
		platform, one, two string
		ok                 bool
		want               int
	}{
		{yes, yes, yes, true, 2}, {yes, yes, no, true, 1}, {no, yes, yes, true, 0},
		{yes, yes, `{}`, false, 0}, {yes, yes, `null`, false, 0}, {`{}`, yes, yes, false, 0},
		{yes, yes, `{"error":{"message":"x"}}`, false, 0}, {yes, yes, `{"allowed":true,"error":{"message":"x"}}`, false, 0},
	} {
		answer = `{"result":{"apps":` + try.platform + `,"0":` + try.one + `,"1":` + try.two + `}}`
		if open, err := c.Opening(t.Context(), "anna", []string{"one", "two"}); (err == nil) != try.ok || len(open) != try.want {
			t.Error(answer, open, err)
		}
	}
	answer = `{"result":{"apps":` + yes + `,"0":` + yes + `}}`
	if open, err := c.Opening(t.Context(), "anna", []string{"one", "two"}); err == nil || open != nil {
		t.Error("one is missing", open)
	}
}

// A write waits for the database's standby, which now and then takes seconds.
func TestASlowWriteIsNoFailure(t *testing.T) {
	t.Parallel()
	s := accesstest.New(t)
	c := s.Client(t)
	app := func() *access.AppAccess {
		a, err := c.App(t.Context(), "todo")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if err := c.ChangeApp(t.Context(), "todo", app(), 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	from := app()
	s.Fail("slow writes")
	s.Writes.Store(0)
	writes := map[string]func() error{
		"SetRole":     func() error { return c.SetRole(t.Context(), "anna", access.Creator) },
		"SetOperator": func() error { return c.SetOperator(t.Context(), "olga", true) },
		"AddViewer":   func() error { return c.AddViewer(t.Context(), "bob") },
		"ChangeApp": func() error {
			return c.ChangeApp(t.Context(), "todo", from, 1, []access.Grant{access.Owner("anna")}, nil)
		},
	}
	var all sync.WaitGroup
	for name, write := range writes {
		all.Go(func() {
			if err := write(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
	// What others ask meanwhile doesn't wait.
	start := time.Now()
	if ok, err := c.May(t.Context(), "carl", access.OpenApps); ok || err != nil || time.Since(start) > accesstest.SlowWrite/2 {
		t.Error(ok, err, time.Since(start))
	}
	all.Wait()
	if n := s.Writes.Load(); n != int64(len(writes)) {
		t.Errorf("%d requests for %d writes", n, len(writes))
	}
	if now, err := c.Standing(t.Context()); err != nil {
		t.Error(err)
	} else if now.Roles["anna"] != access.Creator || now.Roles["bob"] != access.Viewer || !now.Operators["olga"] {
		t.Error(now)
	}
	if apps, this, err := c.MayOpen(t.Context(), "anna", "todo"); !apps || !this || err != nil {
		t.Error(apps, this, err)
	}
}
