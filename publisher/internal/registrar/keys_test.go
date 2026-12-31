package registrar

import (
	"context"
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

const testVerifier = "a-verifier-of-the-publisher-that-is-long-enough"

func listing(t *testing.T, login string) *env {
	t.Helper()
	e := start(t, login, "/nonexistent") // the list needs no credential
	e.cfg.KeysClient, e.cfg.KeysReturn, e.keysIn = keycloaktest.KeysClient, keycloaktest.KeysReturn, patient
	return e
}

// With the real login. The passkeys themselves are in the publisher's test in a
// browser, as only that can make one.
func TestListsOnesOwn(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	e := listing(t, kc.URL)
	name := keycloaktest.Name()
	user := keycloaktest.NewUser(name, "several words of my own")
	user["credentials"].([]any)[0].(map[string]any)["temporary"] = false
	user["email"], user["firstName"], user["lastName"] = name+"@example.com", "Kim", "Example"
	made := kc.Do(t, kc.Admin(t), "POST", "/users", user)
	if made.Status != 201 {
		t.Fatal(made)
	}
	code := func() string {
		t.Helper()
		b := kc.OpenKeys(t, testVerifier)
		b.Send("username", name, "password", "several words of my own")
		if !b.Back {
			t.Fatal("no code")
		}
		return b.Code
	}
	c := e.client(t)
	if k, err := c.Keys(t.Context(), code(), strings.Repeat("x", 43)); err == nil {
		t.Error("a code without the answer to its challenge:", k)
	}
	once := code()
	k, err := c.Keys(t.Context(), once, testVerifier)
	if err != nil || k.ID != made.ID() || !k.Password || len(k.Passkeys) != 0 {
		t.Fatal(k, err)
	}
	if k, err := c.Keys(t.Context(), once, testVerifier); err == nil {
		t.Error("a code twice:", k)
	}
	if strings.Contains(e.log.String(), once) || strings.Contains(e.log.String(), testVerifier) {
		t.Error(e.log)
	}
}

// What the token can do, if it did get out.
func TestTheTokenForTheListChangesNothing(t *testing.T) {
	t.Parallel()
	kc := keycloaktest.New(t)
	name := keycloaktest.Name()
	user := keycloaktest.NewUser(name, "several words of my own")
	user["credentials"].([]any)[0].(map[string]any)["temporary"] = false
	user["email"], user["firstName"], user["lastName"] = name+"@example.com", "Kim", "Example"
	if a := kc.Do(t, kc.Admin(t), "POST", "/users", user); a.Status != 201 {
		t.Fatal(a)
	}
	b := kc.OpenKeys(t, testVerifier)
	b.Send("username", name, "password", "several words of my own")
	resp, err := http.PostForm(kc.URL+"/realms/test/protocol/openid-connect/token", map[string][]string{"grant_type": {"authorization_code"}, "client_id": {keycloaktest.KeysClient},
		"redirect_uri": {keycloaktest.KeysReturn}, "code": {b.Code}, "code_verifier": {testVerifier}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || got["access_token"] == nil || got["refresh_token"] != nil || got["expires_in"].(float64) > 60 {
		t.Fatal(got, err)
	}
	ask := func(method, path, body string) (int, string) {
		t.Helper()
		r, _ := http.NewRequest(method, kc.URL+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+got["access_token"].(string))
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	const account = "/realms/test/account"
	status, list := ask("GET", account+"/credentials", "")
	if status != 200 {
		t.Fatal(status, list)
	}
	var kinds []struct {
		Have []struct{ Credential struct{ ID string } } `json:"userCredentialMetadatas"`
	}
	parse(t, list, &kinds)
	id := kinds[0].Have[0].Credential.ID
	for _, c := range [][3]string{{"DELETE", account + "/credentials/" + id, ""}, {"PUT", account + "/credentials/" + id + "/label", `"x"`}, {"POST", account, `{"firstName":"X"}`},
		{"DELETE", account + "/sessions", ""}, {"GET", "/admin/realms/test/users", ""}} {
		if status, text := ask(c[0], c[1], c[2]); status != 401 && status != 403 {
			t.Errorf("%s %s: %d %s", c[0], c[1], status, text)
		}
	}
}

// loginWith answers with a token of this payload and this list.
func loginWith(t *testing.T, payload, list string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /realms/test/protocol/openid-connect/token", func(rw http.ResponseWriter, r *http.Request) {
		if r.FormValue("code") != "good" || r.FormValue("code_verifier") != testVerifier || r.FormValue("client_id") != keycloaktest.KeysClient || r.FormValue("redirect_uri") != keycloaktest.KeysReturn {
			rw.WriteHeader(400)
			return
		}
		json.NewEncoder(rw).Encode(map[string]string{"access_token": "e30." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"})
	})
	mux.HandleFunc("GET /realms/test/account/credentials", func(rw http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer e30.") || r.Header.Get("Accept") != "application/json" {
			rw.WriteHeader(401)
			return
		}
		io.WriteString(rw, list)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func TestReadsTheLoginsList(t *testing.T) {
	t.Parallel()
	const who = `{"sub":"11111111-2222-3333-4444-555555555555"}`
	key := func(id string) string {
		return `{"credential":{"id":"` + id + `","userLabel":"My phone","createdDate":1798734654655,"credentialData":"secret-data"}}`
	}
	kind := func(kind string, keys ...string) string {
		return `{"type":"` + kind + `","userCredentialMetadatas":[` + strings.Join(keys, ",") + `]}`
	}
	e := listing(t, loginWith(t, who, `[`+kind("password")+`,`+kind("otp", key("o"))+`,`+kind("webauthn", key("w"))+`,`+kind("webauthn-passwordless", key("a-1"), `{"credential":{"id":"a-2","createdDate":0}}`)+`]`).URL)
	k, err := e.client(t).Keys(t.Context(), "good", testVerifier)
	if err != nil || k.Password || len(k.Passkeys) != 2 || k.Passkeys[0] != (Passkey{"a-1", "My phone", time.UnixMilli(1798734654655).UTC()}) || k.Passkeys[1].ID != "a-2" || k.Passkeys[1].Name != "" {
		t.Fatal(k, err)
	}
	for name, c := range map[string][2]string{
		"no owner":     {`{}`, `[]`},
		"odd owner":    {`{"sub":"a b"}`, `[]`},
		"not a token":  {`x`, `[]`},
		"not a list":   {who, `{}`},
		"not JSON":     {who, `<html>`},
		"an odd ID":    {who, `[` + kind("webauthn-passwordless", key("a&b")) + `]`},
		"far too many": {who, `[` + kind("webauthn-passwordless", strings.Split(strings.Repeat(key("a")+"\n", mostKeys)+key("a"), "\n")...) + `]`},
	} {
		if k, err := listing(t, loginWith(t, c[0], c[1]).URL).client(t).Keys(t.Context(), "good", testVerifier); err == nil {
			t.Errorf("%s: %+v", name, k)
		}
	}
	if k, err := listing(t, "http://127.0.0.1:1").client(t).Keys(t.Context(), "good", testVerifier); err == nil {
		t.Error(k)
	}
	slow := listing(t, loginWith(t, who, `[]`).URL)
	slow.keysIn = time.Nanosecond
	if k, err := slow.client(t).Keys(context.Background(), "good", testVerifier); err == nil {
		t.Error(k)
	}
}

func TestRefusesAnyOtherOrderForAList(t *testing.T) {
	t.Parallel()
	e := listing(t, loginWith(t, `{"sub":"11111111-2222-3333-4444-555555555555"}`, `[]`).URL)
	const good, key = `{"code":"good","verifier":"` + testVerifier + `"}`, "Bearer " + testKey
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
	for name, c := range map[string]struct {
		method, path, body, key string
		want                    int
	}{
		"right":        {"POST", keysPath, good, key, 200},
		"no key":       {"POST", keysPath, good, "", 401},
		"wrong key":    {"POST", keysPath, good, key + "x", 401},
		"GET":          {"GET", keysPath, "", key, 405},
		"below":        {"POST", keysPath + "/", good, key, 404},
		"query":        {"POST", keysPath + "?a=b", good, key, 404},
		"nothing":      {"POST", keysPath, "", key, 400},
		"two":          {"POST", keysPath, good + good, key, 400},
		"more":         {"POST", keysPath, good[:len(good)-1] + `,"client":"x"}`, key, 400},
		"no code":      {"POST", keysPath, `{"verifier":"` + testVerifier + `"}`, key, 400},
		"short answer": {"POST", keysPath, `{"code":"good","verifier":"short"}`, key, 400},
		"too long":     {"POST", keysPath, good + strings.Repeat(" ", 8<<10), key, 400},
	} {
		if got := send(e.url, c.method, c.path, c.body, c.key); got != c.want {
			t.Errorf("%s: %d", name, got)
		}
	}
	// Without its client there is no such order.
	if got := send(start(t, "http://127.0.0.1:1", "/nonexistent").url, "POST", keysPath, good, key); got != 404 {
		t.Error(got)
	}
}
