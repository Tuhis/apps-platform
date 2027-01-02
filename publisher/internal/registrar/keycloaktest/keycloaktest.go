// Package keycloaktest gives tests a real Keycloak, set up as the registrar needs
// it: realm.json, and below what can only be set up through the API.
package keycloaktest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// What is in realm.json.
const (
	Realm    = "test"
	ClientID = "registrar"
	Group    = "joined"
	Other    = "other" // a group that the credential has no rights over

	secret   = "test-registrar-secret"
	callback = "http://app.invalid/callback"

	// The client for listing one's own passkeys, and where it returns to.
	KeysClient = "account-keys"
	KeysReturn = "http://localhost:8199/account/passkeys/list"

	// The client for looking at accounts.
	PeopleClient = "people"
	peopleSecret = "test-people-secret"
)

// Server is the Keycloak of ../../../compose.test.yaml. All tests share its
// realm, so they use names of their own.
type Server struct {
	URL        string
	SecretFile string
	PeopleFile string            // the secret of PeopleClient
	Groups     map[string]string // the IDs by name
}

var once struct {
	sync.Once
	groups map[string]string
	err    error
}

// New returns it, with the credential's permission in place.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{URL: os.Getenv("TEST_KEYCLOAK_URL"), SecretFile: filepath.Join(t.TempDir(), "secret")}
	if s.URL == "" {
		t.Fatal("TEST_KEYCLOAK_URL isn't set: see README.md")
	}
	if err := os.WriteFile(s.SecretFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.PeopleFile = filepath.Join(t.TempDir(), "people")
	if err := os.WriteFile(s.PeopleFile, []byte(peopleSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	once.Do(func() { once.groups, once.err = s.setUp() })
	if once.err != nil {
		t.Fatal(once.err)
	}
	s.Groups = once.groups
	return s
}

// setUp gives the registrar's client the right to make accounts in one group, and
// the other one the role view-users, which can look at all. It can be repeated, and by several packages' tests at once. The private side sets
// up the same.
func (s *Server) setUp() (map[string]string, error) {
	admin, err := s.adminToken()
	if err != nil {
		return nil, err
	}
	var failed error
	call := func(method, path string, in, out any, want ...int) {
		if failed != nil {
			return
		}
		a, err := s.do(admin, method, path, in)
		if err != nil {
			failed = err
			return
		}
		for _, w := range want {
			if a.Status == w {
				if out != nil {
					failed = json.Unmarshal([]byte(a.Body), out)
				}
				return
			}
		}
		failed = fmt.Errorf("%s %s: %d %s", method, path, a.Status, a.Body)
	}
	ids := func(path, by string) map[string]string {
		var all []map[string]any
		call("GET", path, nil, &all, 200)
		m := map[string]string{}
		for _, i := range all {
			name, _ := i[by].(string)
			m[name], _ = i["id"].(string)
		}
		return m
	}
	groups, scopes, client := ids("/groups", "name"), ids("/client-scopes", "name"), ids("/clients", "clientId")
	// Without this scope the token isn't meant for the admin API.
	call("PUT", "/clients/"+client[ClientID]+"/default-client-scopes/"+scopes["kc-admin-api"], nil, nil, 204)
	authz := "/clients/" + client["admin-permissions"] + "/authz/resource-server"
	call("POST", authz+"/policy/client", map[string]any{"name": "registrar", "clients": []string{client[ClientID]}, "logic": "POSITIVE"}, nil, 201, 409)
	policy := ids(authz+"/policy?name=registrar", "name")["registrar"]
	call("POST", authz+"/permission/scope", map[string]any{
		"name": "registrar-joined", "resourceType": "Groups", "resources": []string{groups[Group]},
		"scopes": []string{"manage-members", "manage-membership"}, "policies": []string{policy}, "decisionStrategy": "UNANIMOUS",
	}, nil, 201, 409)
	// The client for looking has one role, and its token can have no other.
	call("PUT", "/clients/"+client[PeopleClient]+"/default-client-scopes/"+scopes["kc-admin-api"], nil, nil, 204)
	var role, account map[string]any
	call("GET", "/clients/"+client["realm-management"]+"/roles/view-users", nil, &role, 200)
	call("GET", "/clients/"+client[PeopleClient]+"/service-account-user", nil, &account, 200)
	id, _ := account["id"].(string)
	call("POST", "/users/"+id+"/role-mappings/clients/"+client["realm-management"], []any{role}, nil, 204)
	call("POST", "/clients/"+client[PeopleClient]+"/scope-mappings/clients/"+client["realm-management"], []any{role}, nil, 204)
	if failed == nil {
		failed = vouching(func(method, path string, in, out any, want ...int) error {
			failed = nil
			call(method, path, in, out, want...)
			err := failed
			failed = nil
			return err
		})
	}
	// The first account after a start is slow, which isn't what the tests are about.
	call("POST", "/users", NewUser(Name(), "test-first-password"), nil, 201)
	return groups, failed
}

// Answer is what the admin API said.
type Answer struct {
	Status   int
	Body     string
	Location string
}

// ID is that of what was made.
func (a Answer) ID() string { return a.Location[strings.LastIndex(a.Location, "/")+1:] }

// Do asks the admin API, for a path in the realm.
func (s *Server) Do(t testing.TB, token, method, path string, in any) Answer {
	t.Helper()
	a, err := s.do(token, method, path, in)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (s *Server) do(token, method, path string, in any) (Answer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := []byte("{}")
	if in != nil {
		var err error
		if b, err = json.Marshal(in); err != nil {
			return Answer{}, err
		}
	}
	r, err := http.NewRequestWithContext(ctx, method, s.URL+"/admin/realms/"+Realm+path, bytes.NewReader(b))
	if err != nil {
		return Answer{}, err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return Answer{resp.StatusCode, string(body), resp.Header.Get("Location")}, err
}

// Admin returns a token that may do everything. The admin's are short-lived, so
// each test gets its own.
func (s *Server) Admin(t testing.TB) string {
	t.Helper()
	token, err := s.adminToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (s *Server) adminToken() (string, error) {
	return s.token("master", url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"admin"}, "password": {"test-admin"}})
}

// Credential returns a token of the registrar's, as whoever took it over has one.
func (s *Server) Credential(t testing.TB) string {
	t.Helper()
	return s.credential(t, ClientID, secret)
}

// Looking is the same for the client that looks at accounts.
func (s *Server) Looking(t testing.TB) string {
	t.Helper()
	return s.credential(t, PeopleClient, peopleSecret)
}

func (s *Server) credential(t testing.TB, client, secret string) string {
	t.Helper()
	token, err := s.token(Realm, url.Values{"grant_type": {"client_credentials"}, "client_id": {client}, "client_secret": {secret}})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (s *Server) token(realm string, form url.Values) (string, error) {
	resp, err := http.PostForm(s.URL+"/realms/"+realm+"/protocol/openid-connect/token", form)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var a struct {
		Token string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil || a.Token == "" {
		return "", fmt.Errorf("no token: %d %v", resp.StatusCode, err)
	}
	return a.Token, nil
}

// Name returns one that no other test uses.
func Name() string { return "t" + strings.ToLower(rand.Text()) }

// NewUser is an account as the registrar asks for it, in these groups.
func NewUser(name, password string, groups ...string) map[string]any {
	paths := []string{}
	for _, g := range groups {
		paths = append(paths, "/"+g)
	}
	return map[string]any{"username": name, "enabled": true, "groups": paths,
		"credentials": []any{map[string]any{"type": "password", "value": password, "temporary": true}}}
}

// Browser signs in like a person.
type Browser struct {
	t    testing.TB
	http *http.Client
	page string // the last one
	back string // where the login sends it in the end
	// Back is set when the login sent the browser back to the app.
	Back bool
	Code string // which came along
}

// jar sends cookies marked as Secure over plain HTTP too, as browsers do for
// localhost.
type jar struct{ *cookiejar.Jar }

func (j jar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	for _, c := range cookies {
		c.Secure = false
	}
	j.Jar.SetCookies(u, cookies)
}

// Open returns a new browser at the login's first page, on the way to the client
// "app".
func (s *Server) Open(t testing.TB) *Browser {
	t.Helper()
	return s.open(t, "app", callback, nil)
}

// OpenKeys is the same for the client that lists one's passkeys.
func (s *Server) OpenKeys(t testing.TB, verifier string) *Browser {
	t.Helper()
	challenge := sha256.Sum256([]byte(verifier))
	return s.open(t, KeysClient, KeysReturn, url.Values{"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}})
}

func (s *Server) open(t testing.TB, client, back string, q url.Values) *Browser {
	t.Helper()
	cookies, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &Browser{t: t}
	b.http = &http.Client{Jar: jar{cookies}, Timeout: 30 * time.Second, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if strings.HasPrefix(r.URL.String(), b.back) {
			b.Code = r.URL.Query().Get("code")
			b.Back = b.Code != "" && r.URL.Query().Get("state") == "test-state"
			return http.ErrUseLastResponse
		}
		return nil
	}}
	b.to(s, client, back, q)
	return b
}

// to starts on the way to a client, as whoever this browser is signed in as.
func (b *Browser) to(s *Server, client, back string, q url.Values) {
	b.t.Helper()
	if q == nil {
		q = url.Values{}
	}
	b.back, b.Back, b.Code = back, false, ""
	for name, v := range map[string]string{"client_id": client, "response_type": "code", "scope": "openid", "redirect_uri": back, "state": "test-state"} {
		q.Set(name, v)
	}
	b.read(b.http.Get(s.URL + "/realms/" + Realm + "/protocol/openid-connect/auth?" + q.Encode()))
}

func (b *Browser) read(resp *http.Response, err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	page, err := io.ReadAll(resp.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	b.page = string(page)
}

var (
	formRE  = regexp.MustCompile(`<form[^>]*action="([^"]+)"`)
	inputRE = regexp.MustCompile(`<input[^>]*name="([^"]+)"`)
)

// Asks says whether the page has a field of this name.
func (b *Browser) Asks(field string) bool {
	for _, m := range inputRE.FindAllStringSubmatch(b.page, -1) {
		if m[1] == field {
			return true
		}
	}
	return false
}

// Send fills in the page's form: names and values.
func (b *Browser) Send(fields ...string) {
	b.t.Helper()
	form := url.Values{}
	for i := 0; i < len(fields); i += 2 {
		if !b.Asks(fields[i]) {
			b.t.Fatalf("the page doesn't ask for %s: %s", fields[i], b.page)
		}
		form.Set(fields[i], fields[i+1])
	}
	action := formRE.FindStringSubmatch(b.page)
	if action == nil {
		b.t.Fatalf("no form: %s", b.page)
	}
	b.read(b.http.PostForm(html.UnescapeString(action[1]), form))
}
