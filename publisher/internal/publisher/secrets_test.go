package publisher

import (
	"bytes"
	"context"
	"crypto/hpke"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// The worker's tests read the same file.
type sealedVectors struct {
	KeyID   string `json:"key_id"`
	Private []byte `json:"private_key"`
	Public  string `json:"public_key"`
	Values  []struct {
		App, Name           string
		Info, Value, Sealed []byte
	}
}

func readVectors(t *testing.T) (v sealedVectors, key hpke.PrivateKey) {
	t.Helper()
	b, err := os.ReadFile("../../../internal/worker/testdata/sealed-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if key, err = hpke.MLKEM768X25519().NewPrivateKey(v.Private); err != nil {
		t.Fatal(err)
	}
	return v, key
}

func TestSealedFormat(t *testing.T) {
	v, key := readVectors(t)
	s, err := newSealer(v.Public + "\n")
	if err != nil || s.id != v.KeyID {
		t.Fatal(s, err)
	}
	if len(v.Values) == 0 {
		t.Fatal("no values")
	}
	for _, c := range v.Values {
		if !bytes.Equal(sealInfo(c.App, c.Name), c.Info) {
			t.Errorf("%s of %s: other info", c.Name, c.App)
		}
		if len(c.Sealed) != len(c.Value)+sealOverhead {
			t.Errorf("%s of %s: %d bytes", c.Name, c.App, len(c.Sealed))
		}
		// Sealing isn't repeatable, so what is compared is what comes out.
		sealed, err := s.seal(c.App, c.Name, string(c.Value))
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range [][]byte{sealed.Sealed, c.Sealed} {
			if got, err := hpke.Open(key, hpke.HKDFSHA256(), hpke.AES256GCM(), c.Info, b); err != nil || !bytes.Equal(got, c.Value) {
				t.Errorf("%s of %s: %v", c.Name, c.App, err)
			}
		}
		if sealed.Key != v.KeyID || len(sealed.Sealed) != len(c.Sealed) {
			t.Error("another key or length", sealed.Key, len(sealed.Sealed))
		}
	}
}

func TestDigestOfASet(t *testing.T) {
	b, err := os.ReadFile("../../../internal/worker/testdata/digest-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Sets []struct {
			Set    secretSet
			Digest string
		}
	}
	if err := json.Unmarshal(b, &v); err != nil || len(v.Sets) == 0 {
		t.Fatal(len(v.Sets), err)
	}
	for _, x := range v.Sets {
		if got := x.Set.saved().digest(); got != x.Digest {
			t.Errorf("revision %d: %s", x.Set.Revision, got)
		}
	}
}

func TestABadKeyStopsTheStartUnquoted(t *testing.T) {
	v, _ := readVectors(t)
	private := base64.StdEncoding.EncodeToString(v.Private)
	for _, bad := range []string{private, v.Public[:100], v.Public + "A", "not base64!"} {
		_, err := New(Config{SecretsPublicKey: bad, Access: access.Config{URL: "http://127.0.0.1:1", KeyFile: "x"}}, slog.New(slog.DiscardHandler))
		if err == nil || !strings.Contains(err.Error(), "SECRETS_PUBLIC_KEY") || strings.Contains(err.Error(), bad[:8]) {
			t.Errorf("%v", err)
		}
	}
}

// lockedBuffer is a log that several goroutines write.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// setupSealed is setup with a public key, whose private half the worker has.
func setupSealed(t *testing.T) (*env, *lockedBuffer) {
	t.Helper()
	e := setup(t)
	v, key := readVectors(t)
	log := &lockedBuffer{}
	e.log = slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})
	e.cfg.SecretsPublicKey = v.Public
	e.worker.keys = map[string]hpke.PrivateKey{v.KeyID: key}
	e.start()
	if err := e.p.sendSecrets(t.Context()); err != nil { // sees which keys the worker holds
		t.Fatal(err)
	}
	return e, log
}

func (e *env) set(app, name, value string) (int, string) {
	e.t.Helper()
	return e.browse(anna, "POST", "/apps/"+app+"/secrets/"+name, url.Values{"value": {value}}, nil)
}

func (e *env) mustSet(app, name, value, want string) {
	e.t.Helper()
	if status, text := e.set(app, name, value); status != 200 || !strings.Contains(text, want) {
		e.t.Fatalf("%s: %d %s", name, status, text)
	}
}

func (e *env) unset(app, name, want string) {
	e.t.Helper()
	if status, text := e.browse(anna, "POST", "/apps/"+app+"/secrets/"+name, url.Values{"remove": {"1"}}, nil); status != 200 || !strings.Contains(text, want) {
		e.t.Fatalf("%s: %d %s", name, status, text)
	}
}

func (e *env) isDown(down bool) {
	e.worker.Lock()
	defer e.worker.Unlock()
	e.worker.down = down
}

// here is an app's set in the database, opened, with its revision.
func (e *env) here(app string) string {
	e.t.Helper()
	set, err := e.p.secretsOf(e.t.Context(), app)
	if err != nil {
		e.t.Fatal(err)
	}
	e.worker.Lock()
	defer e.worker.Unlock()
	values, err := e.worker.open(app, set)
	if err != nil {
		e.t.Fatal(err)
	}
	return fmt.Sprint(set.Revision, values)
}

// there is what the worker has.
func (e *env) there(app string) string {
	e.t.Helper()
	e.worker.Lock()
	defer e.worker.Unlock()
	a := e.worker.apps[app]
	if a == nil {
		return "unknown"
	} else if a.sealed == nil {
		return fmt.Sprint("plaintext ", a.secrets)
	}
	values, err := e.worker.open(app, a.sealed)
	if err != nil {
		e.t.Fatal(err)
	}
	return fmt.Sprint(a.sealed.Revision, values)
}

func (e *env) both(app, want string) {
	e.t.Helper()
	if here, there := e.here(app), e.there(app); here != want || there != want {
		e.t.Fatalf("here %s, there %s, want %s", here, there, want)
	}
}

// plain gives an app secrets as before they were sealed.
func (e *env) plain(app string, secrets map[string]string) {
	e.t.Helper()
	e.worker.Lock()
	defer e.worker.Unlock()
	a := e.worker.apps[app]
	a.secrets, a.runs, a.sealed = maps.Clone(secrets), maps.Clone(secrets), nil
	for name := range secrets {
		e.exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (unixepoch(), 'x', $1, 'secret.set', $2)`, app, name)
	}
}

func (e *env) restarts(app string) int {
	e.worker.Lock()
	defer e.worker.Unlock()
	return e.worker.apps[app].restarts
}

// traces fails if a value is in a table, a file or the log.
func (e *env) traces(log *lockedBuffer, value string) {
	e.t.Helper()
	forms := []string{value, hex.EncodeToString([]byte(value)), base64.StdEncoding.EncodeToString([]byte(value)), url.QueryEscape(value)}
	look := func(where, text string) {
		for _, f := range forms {
			if strings.Contains(text, f) {
				e.t.Errorf("the value is in %s", where)
			}
		}
	}
	rows, err := e.p.db.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public'`)
	if err != nil {
		e.t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		rows.Scan(&name)
		tables = append(tables, name)
	}
	if !slices.Contains(tables, "secrets") || !slices.Contains(tables, "audit") {
		e.t.Fatal(tables)
	}
	for _, name := range tables {
		var text string
		if err := e.p.db.QueryRow(`SELECT coalesce(string_agg(x::text, ' '), '') FROM ` + name + ` AS x`).Scan(&text); err != nil {
			e.t.Fatal(err)
		}
		look("the table "+name, text)
	}
	if err := filepath.WalkDir(e.cfg.DataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		look(path, string(b))
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	if !strings.Contains(log.String(), "secret.set") {
		e.t.Error("the log wasn't captured")
	}
	look("the log", log.String())
}

func TestSecretsAreSealed(t *testing.T) {
	e, log := setupSealed(t)
	e.publish(anna, "todo")
	const value = "s3cret/value+1"
	e.mustSet("todo", "KEY", "  "+value+"\r\n", "KEY is set.")
	e.both("todo", "1 map[KEY:"+value+"]")
	e.mustSet("todo", "OTHER", "x", "OTHER is set.")
	e.mustSet("todo", "KEY", value+"2", "KEY is set.")
	e.both("todo", "3 map[KEY:"+value+"2 OTHER:x]")
	if n := e.restarts("todo"); n != 3 {
		t.Error("restarts:", n)
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "secrets set: KEY OTHER\n") || strings.Contains(text, "newest secrets") {
		t.Error(text)
	}
	e.unset("todo", "OTHER", "OTHER is removed.")
	e.both("todo", "4 map[KEY:"+value+"2]")

	// Saved, but the app doesn't start.
	e.worker.logs = "needs another"
	if status, text := e.set("todo", "KEY", value+"3"); status != 200 || !strings.Contains(text, "<h1>Saved</h1>") || !strings.Contains(text, "KEY is saved, but todo didn&#39;t start with it") || !strings.Contains(text, "&lt;b&gt;exited") {
		t.Error(status, text)
	}
	e.unset("todo", "KEY", "KEY is removed, but todo didn&#39;t start without it")
	e.both("todo", "6 map[]")
	e.worker.logs = ""
	e.mustSet("todo", "KEY", value, "KEY is set.")

	// Saved, and refused.
	e.worker.refuseBy = map[string]int{"PUT secrets": 500}
	if status, text := e.set("todo", "KEY", value+"4"); status != 200 || !strings.Contains(text, "hasn&#39;t taken the change yet") || !strings.Contains(text, "not today") {
		t.Error(status, text)
	}
	e.worker.refuseBy = nil
	e.p.sendSecrets(t.Context())
	e.both("todo", "8 map[KEY:"+value+"4]")
	e.traces(log, value)

	for _, c := range []struct{ path, value string }{{"KEY", ""}, {"KEY", "a\x00"}, {"KEY", strings.Repeat("a", maxSecret+1)}, {"PORT", "1"}, {"key", "1"}} {
		if status, _ := e.set("todo", c.path, c.value); status != 400 {
			t.Errorf("%s %.10q: %d", c.path, c.value, status)
		}
	}
	// The worker would refuse the whole set for one of these.
	for _, bad := range []string{"a\xffb", "\xc3", "a\x00b"} {
		if status, text := e.set("todo", "KEY", bad); status != 400 || !strings.Contains(text, "isn&#39;t text") {
			t.Errorf("%q: %d %s", bad, status, text)
		}
	}
	e.both("todo", "8 map[KEY:"+value+"4]")
	e.mustSet("todo", "KEY", "pässwörd €", "KEY is set.")
	e.both("todo", "9 map[KEY:pässwörd €]")
}

func TestFiftyLargeSecrets(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	long := strings.Repeat("a", maxSecret)
	set := &secretSet{Revision: 1, Secrets: map[string]sealedSecret{}}
	for i := range maxSecrets {
		name := fmt.Sprintf("KEY_%d", i)
		s, err := e.p.sealer.seal("todo", name, long)
		if err != nil {
			t.Fatal(err)
		}
		set.Secrets[name] = s
	}
	e.worker.apps["todo"].sealed = set // whose answer with the set was lost
	if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 50 secrets from the app server\ndone" {
		t.Fatal(got)
	}
	if status, text := e.set("todo", "ONE_MORE", "1"); status != 400 || !strings.Contains(text, "has 50 secrets, which is the most") {
		t.Fatal(status, text)
	}
	e.mustSet("todo", "KEY_7", "short", "KEY_7 is set.")
	if here := e.here("todo"); here != e.there("todo") || !strings.HasPrefix(here, "2 map[") {
		t.Fatalf("%.30s", here)
	}
}

func TestSecretsArriveByThemselves(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", "KEY is set.")
	e.isDown(true)
	e.mustSet("todo", "KEY", "2", "KEY is saved. The app gets it when the app server answers again.")
	e.mustSet("todo", "B", "3", "B is saved.")
	e.unset("todo", "B", "B is removed here.")
	if e.p.sendSecrets(t.Context()) == nil {
		t.Error("sent to a worker that is away")
	}
	e.isDown(false)
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "doesn't have the newest secrets yet") {
		t.Error(text)
	}
	if e.there("todo") != "1 map[KEY:1]" {
		t.Fatal(e.there("todo"))
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); e.p.SendSecrets(ctx) }()
	e.waitFor("the secrets", func() bool { return e.there("todo") == "4 map[KEY:2]" })
	stop()
	<-ended
	e.both("todo", "4 map[KEY:2]")
	if n := e.restarts("todo"); n != 2 {
		t.Error("restarts:", n)
	}
	e.p.leading.Store(true)
	metrics := func() string {
		rw := httptest.NewRecorder()
		e.p.MetricsHandler().ServeHTTP(rw, httptest.NewRequest("GET", "/metrics", nil))
		return rw.Body.String()
	}
	if text := metrics(); !strings.Contains(text, "\napps_publisher_secrets_differing 1\n") {
		t.Error(text)
	}
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Error(err)
	}
	if text := metrics(); !strings.Contains(text, "\napps_publisher_secrets_differing 0\n") {
		t.Error(text)
	}
}

func TestSendingAgainLeavesOthersAlone(t *testing.T) {
	e, _ := setupSealed(t)
	for _, app := range []string{"gone", "lost", "slow", "todo"} {
		e.publish(anna, app)
		e.mustSet(app, "KEY", "1", "KEY is set.")
	}
	e.isDown(true)
	for _, app := range []string{"gone", "lost", "slow", "todo"} {
		e.mustSet(app, "KEY", "2", "KEY is saved.")
	}
	e.isDown(false)
	e.exec(`UPDATE apps SET deleted = 1 WHERE name = 'gone'`)
	e.worker.Lock()
	delete(e.worker.apps, "lost")
	e.worker.Unlock()
	e.p.wait = 50 * time.Millisecond
	unlock, err := e.p.lock(t.Context(), "todo")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	unlock()
	if got := fmt.Sprint(e.there("gone"), e.there("lost"), e.there("slow"), e.there("todo")); got != "1 map[KEY:1]unknown2 map[KEY:2]1 map[KEY:1]" {
		t.Fatal(got)
	}
	// Deleted between the look and the lock.
	if err := e.p.catchUp(t.Context(), "gone", false); err != nil || e.there("gone") != "1 map[KEY:1]" {
		t.Fatal(err)
	}
	if err := e.p.sendSecrets(t.Context()); err != nil || e.there("todo") != "2 map[KEY:2]" {
		t.Fatal(err, e.there("todo"))
	}
}

// The worker reports a copy that it can't read as revision 0, without names.
func TestADamagedCopy(t *testing.T) {
	e, _ := setupSealed(t)
	for _, app := range []string{"empty", "full", "old"} {
		e.publish(anna, app)
	}
	e.mustSet("full", "KEY", "1", "KEY is set.")
	e.mustSet("empty", "KEY", "1", "KEY is set.")
	e.unset("empty", "KEY", "KEY is removed.")
	e.plain("old", map[string]string{"KEY": "1"})
	e.worker.apps["empty"].damaged = true
	e.worker.apps["full"].damaged = true
	e.worker.apps["old"].unreadable = true
	// Nobody knows what was there, so nothing takes its place.
	if status, text := e.set("old", "B", "2"); status != 400 || !strings.Contains(text, "othing was changed") || !strings.Contains(text, "Tell the operator") {
		t.Error(status, text)
	}
	if got := e.here("old"); got != "0 map[]" {
		t.Error(got)
	}
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "old: nothing done: the app server can't read its secrets: the plaintext can't be read\n") ||
		!strings.Contains(got, "full: nothing done: the app server has older") || !strings.Contains(got, "empty: nothing done: the app server has older") {
		t.Error(got)
	}
	// The others are only copies of what is here.
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("full", "1 map[KEY:1]")
	e.both("empty", "2 map[]")
	if e.worker.apps["empty"].damaged || e.worker.apps["full"].damaged || !e.worker.apps["old"].unreadable {
		t.Error("the wrong ones were replaced")
	}
}

func TestSecretBeforeTheFirstDeploy(t *testing.T) {
	e, _ := setupSealed(t)
	e.must(anna, "create_app", args{"name": "todo"})
	if text := e.must(anna, "request_secret", args{"app": "todo", "name": "KEY"}); !strings.Contains(text, "/apps/todo/secrets/KEY ") {
		t.Fatal(text)
	}
	if _, text := e.browse(anna, "GET", "/apps/todo/secrets/KEY", nil, nil); !strings.Contains(text, "KEY when it is deployed.") {
		t.Error(text)
	}
	e.mustSet("todo", "KEY", "1", "KEY is saved. The app gets it when it is deployed.")
	if err := e.p.sendSecrets(t.Context()); err != nil || e.there("todo") != "unknown" {
		t.Fatal(err, e.there("todo"))
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "never deployed") || !strings.Contains(text, "secrets set: KEY") {
		t.Error(text)
	}
	id := e.upload(anna, "todo", "Dockerfile", "needs KEY")
	if text := e.must(anna, "deploy", args{"app": "todo", "upload_id": id}); !strings.Contains(text, "was deployed") {
		t.Fatal(text)
	}
	e.both("todo", "1 map[KEY:1]")
	if n := e.restarts("todo"); n != 0 {
		t.Error("restarts:", n)
	}
	if !strings.Contains(e.p.instructions(), "before the first deploy") || len(e.p.instructions()) > 4096 {
		t.Error("the instructions", len(e.p.instructions()))
	}
}

func TestDeployWhileSecretsCantBeSent(t *testing.T) {
	e, _ := setupSealed(t)
	e.p.wait = time.Minute // several tries, on a machine that may be busy
	refuse := func(status int) {
		e.worker.Lock()
		defer e.worker.Unlock()
		e.worker.refuseBy = map[string]int{"PUT secrets": status}
	}
	for i, c := range []struct {
		status int
		passes bool
		want   string
	}{{500, true, "was deployed"}, {412, true, "was deployed"}, {409, false, "take the app's secrets: not today"}, {412, false, "take the app's secrets: not today"}, {400, false, "take the app's secrets: not today"}} {
		app := fmt.Sprintf("app%d", i)
		if i == maxApps-1 {
			e.must(anna, "delete_app", args{"app": "app0"})
		}
		e.must(anna, "create_app", args{"name": app})
		refuse(c.status)
		e.mustSet(app, "KEY", "1", "KEY is saved.")
		id := e.upload(anna, app, "Dockerfile", "needs KEY")
		if c.passes {
			time.AfterFunc(60*time.Millisecond, func() { refuse(0) })
		}
		if text := e.must(anna, "deploy", args{"app": app, "upload_id": id}); !strings.Contains(text, c.want) {
			t.Errorf("%d: %s", c.status, text)
		}
		refuse(0)
	}

	// Someone else's lock is no failure, however long it takes.
	e.must(anna, "delete_app", args{"app": "app1"})
	e.must(anna, "create_app", args{"name": "todo"})
	e.mustSet("todo", "KEY", "1", "KEY is saved.")
	id := e.upload(anna, "todo", "Dockerfile", "needs KEY")
	e.stop() // so that the lock is there first
	version, err := e.p.Deploy(t.Context(), User{anna.id, anna.name}, "todo", id)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := e.p.lock(t.Context(), "todo")
	if err != nil {
		t.Fatal(err)
	}
	e.start()
	e.p.wait = time.Minute
	time.Sleep(12 * 11 * e.p.poll) // twice what five tries take
	unlock()
	if v, err := e.p.WaitFor(t.Context(), User{anna.id, anna.name}, "todo", version); err != nil || v.State != "live" {
		t.Fatal(v, err)
	}
}

func TestAdoptedBeforeTheFirstChange(t *testing.T) {
	e, log := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "old-value-9", "B": "2"})
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "secrets set: ") || !strings.Contains(text, "KEY") {
		t.Error(text)
	}
	// Which secrets are there isn't known here, so none is lost by guessing.
	e.isDown(true)
	if status, text := e.set("todo", "C", "3"); status != 400 || !strings.Contains(text, "nothing was changed") && !strings.Contains(text, "Nothing was changed") {
		t.Fatal(status, text)
	}
	e.isDown(false)
	if e.here("todo") != "0 map[]" {
		t.Fatal(e.here("todo"))
	}
	e.mustSet("todo", "C", "3", "C is set.")
	e.both("todo", "2 map[B:2 C:3 KEY:old-value-9]")
	e.traces(log, "old-value-9")

	// The answer gets lost: the next change settles it.
	e.publish(anna, "other")
	e.plain("other", map[string]string{"KEY": "1"})
	e.worker.loseSeal = true
	if status, text := e.set("other", "C", "3"); status != 400 || !strings.Contains(text, "answer") {
		t.Fatal(status, text)
	}
	e.mustSet("other", "C", "3", "C is set.")
	e.both("other", "2 map[C:3 KEY:1]")
}

// plaintext is what the VM still has in a file.
func (e *env) plaintext(app string) string {
	e.worker.Lock()
	defer e.worker.Unlock()
	return fmt.Sprint(e.worker.apps[app].secrets)
}

func (e *env) refusePuts(status int) {
	e.worker.Lock()
	defer e.worker.Unlock()
	e.worker.refuseBy = map[string]int{"PUT secrets": status}
}

func (e *env) unchanged(status int, text string) {
	e.t.Helper()
	if status != 400 || !strings.Contains(text, "othing was changed") {
		e.t.Fatal(status, text)
	}
}

func (e *env) remove(app, name string) (int, string) {
	e.t.Helper()
	return e.browse(anna, "POST", "/apps/"+app+"/secrets/"+name, url.Values{"remove": {"1"}}, nil)
}

func TestALostAdoptionLosesNothing(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "1", "B": "2"})
	e.worker.loseSeal = true
	if status, _ := e.set("todo", "C", "3"); status != 400 {
		t.Fatal(status)
	}
	e.isDown(true)
	e.unchanged(e.set("todo", "C", "3"))
	e.isDown(false)
	if err := e.p.sendSecrets(t.Context()); err != nil || e.here("todo") != "0 map[]" || e.plaintext("todo") != "map[B:2 KEY:1]" {
		t.Fatal(err, e.here("todo"), e.plaintext("todo"))
	}
	if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 2 secrets from the app server\ndone" {
		t.Fatal(got)
	}
	e.both("todo", "1 map[B:2 KEY:1]")
	if e.plaintext("todo") != "map[]" || e.restarts("todo") != 0 {
		t.Error(e.plaintext("todo"), e.restarts("todo"))
	}
	e.mustSet("todo", "C", "3", "C is set.")
	e.both("todo", "2 map[B:2 C:3 KEY:1]")
}

func TestAdoptedSecretsAreSentBack(t *testing.T) {
	for how, again := range map[string]func(e *env){
		"by the leader": func(e *env) {
			if err := e.p.sendSecrets(e.t.Context()); err != nil {
				e.t.Fatal(err)
			}
		},
		"by secrets-adopt": func(e *env) {
			if got := e.admin("POST", "/secrets-adopt"); got != "todo: the app server has taken back what it had given\ndone" {
				e.t.Fatal(got)
			}
		},
		"before a change": func(e *env) {
			e.unset("todo", "B", "B is removed.")
		},
	} {
		t.Run(how, func(t *testing.T) {
			e, _ := setupSealed(t)
			e.publish(anna, "todo")
			e.plain("todo", map[string]string{"KEY": "1", "B": "2"})
			e.refusePuts(500)
			if how == "before a change" {
				e.unchanged(e.set("todo", "C", "3"))
			} else if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: took 2 secrets from the app server. It hasn't taken them back yet, which is tried again: not today\n") {
				t.Fatal(got)
			}
			e.both("todo", "1 map[B:2 KEY:1]") // the adoption stands
			if e.plaintext("todo") != "map[B:2 KEY:1]" {
				t.Fatal(e.plaintext("todo"))
			}
			if how != "before a change" {
				if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: the app server hasn't taken back what it had given, which is tried again: not today\n") {
					t.Fatal(got)
				}
			}
			e.unchanged(e.set("todo", "C", "3"))
			e.unchanged(e.remove("todo", "KEY"))
			// A deployment doesn't wait for it.
			e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "needs KEY")})
			e.refusePuts(0)
			again(e)
			if how == "before a change" {
				if got := e.restarts("todo"); got != 1 { // for the removal
					t.Error("restarts:", got)
				}
				e.both("todo", "2 map[KEY:1]")
			} else {
				if got := e.restarts("todo"); got != 0 {
					t.Error("restarts:", got)
				}
				e.both("todo", "1 map[B:2 KEY:1]")
			}
			if e.plaintext("todo") != "map[]" {
				t.Error("the plaintext is still there")
			}
		})
	}
}

// The next set must not lack one that the worker still waits for, or it would
// refuse every set from then on.
func TestRemovedBeforeItWasSentBack(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "1", "B": "2"})
	e.refusePuts(500)
	e.admin("POST", "/secrets-adopt")
	e.isDown(true)
	e.unchanged(e.remove("todo", "KEY"))
	e.unchanged(e.set("todo", "KEY", "9"))
	e.isDown(false)
	e.refusePuts(0)
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("todo", "1 map[B:2 KEY:1]")
	if e.plaintext("todo") != "map[]" || e.restarts("todo") != 0 {
		t.Fatal(e.plaintext("todo"), e.restarts("todo"))
	}
	e.isDown(true)
	e.unset("todo", "KEY", "KEY is removed here.")
	e.isDown(false)
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("todo", "2 map[B:2]")

	// It was taken, but the answer got lost: the next look finds out.
	e.publish(anna, "other")
	e.plain("other", map[string]string{"KEY": "1"})
	e.worker.losePut = true
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "other: took 1 secrets from the app server. It hasn't taken them back yet") {
		t.Fatal(got)
	}
	e.isDown(true)
	e.unchanged(e.remove("other", "KEY"))
	e.isDown(false)
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.isDown(true)
	e.unset("other", "KEY", "KEY is removed here.")
	e.isDown(false)
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("other", "2 map[]")
	if n := e.restarts("other"); n != 1 { // for the removal
		t.Error("restarts:", n)
	}
}

// Then the plaintext counts again, as if it had never been adopted. But all of it
// is here.
func TestTheCopyIsDamagedBeforeItWasSentBack(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "1", "B": "2"})
	e.refusePuts(500)
	e.admin("POST", "/secrets-adopt")
	e.refusePuts(0)
	e.worker.apps["todo"].damaged = true
	e.unset("todo", "KEY", "KEY is removed.")
	e.both("todo", "2 map[B:2]")
	if e.plaintext("todo") != "map[]" || e.restarts("todo") != 1 {
		t.Error(e.plaintext("todo"), e.restarts("todo"))
	}
}

// save changes a value in the database alone.
func (e *env) save(app, name, value string) {
	e.t.Helper()
	s, err := e.p.sealer.seal(app, name, value)
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec(`UPDATE apps SET secrets_revision = secrets_revision + 1, secrets_unconfirmed = false WHERE name = $1`, app)
	e.exec(`DELETE FROM secrets WHERE app = $1 AND name = $2`, app, name)
	e.exec(`INSERT INTO secrets SELECT name, $2, $3, $4, secrets_revision FROM apps WHERE name = $1`, app, name, s.Key, s.Sealed)
}

// The worker then lists the plaintext, which looks as if it had never been
// adopted. Adopting it again would bring back the old value.
func TestTheCopyIsDamagedAfterAChange(t *testing.T) {
	for how, c := range map[string]struct {
		do   func(e *env)
		want string
	}{
		"the leader": {func(e *env) {
			if err := e.p.sendSecrets(e.t.Context()); err != nil {
				e.t.Fatal(err)
			}
		}, "2 map[B:2 KEY:new]"},
		"secrets-adopt": {func(e *env) {
			e.refusePuts(500)
			if got := e.admin("POST", "/secrets-adopt"); got != "todo: all of its secrets are here already, but the app server hasn't taken them, which is tried again: not today\ndone" {
				e.t.Fatal(got)
			}
			e.refusePuts(0)
			if got := e.admin("POST", "/secrets-adopt"); got != "todo: all of its secrets were here already, and the app server has them now\ndone" {
				e.t.Fatal(got)
			}
		}, "2 map[B:2 KEY:new]"},
		"a change": {func(e *env) {
			e.refusePuts(500)
			e.unchanged(e.set("todo", "C", "3"))
			e.refusePuts(0)
			e.mustSet("todo", "C", "3", "C is set.")
		}, "3 map[B:2 C:3 KEY:new]"},
		"a deployment": {func(e *env) {
			e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "needs KEY")})
		}, "2 map[B:2 KEY:new]"},
	} {
		t.Run(how, func(t *testing.T) {
			e, _ := setupSealed(t)
			e.publish(anna, "todo")
			e.plain("todo", map[string]string{"KEY": "old", "B": "2"})
			e.refusePuts(500)
			e.admin("POST", "/secrets-adopt")
			e.both("todo", "1 map[B:2 KEY:old]")
			e.save("todo", "KEY", "new")
			e.worker.apps["todo"].damaged = true
			e.refusePuts(0)
			c.do(e)
			e.both("todo", c.want)
			if got := e.plaintext("todo"); got != "map[]" || e.worker.apps["todo"].runs["KEY"] != "new" {
				t.Error(got, e.worker.apps["todo"].runs)
			}
		})
	}
}

// Some are only there, and one is both here and there: the one from here stays,
// also if the first answer gets lost.
func TestAdoptionKeepsTheDatabasesValue(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint("lost ", lost), func(t *testing.T) {
			e, _ := setupSealed(t)
			e.publish(anna, "todo")
			e.plain("todo", map[string]string{"KEY": "old", "B": "2"})
			e.save("todo", "KEY", "new")
			if err := e.p.sendSecrets(t.Context()); err != nil || e.there("todo") != "plaintext map[B:2 KEY:old]" {
				t.Fatal(err, e.there("todo"))
			}
			if e.worker.loseSeal = lost; lost {
				e.admin("POST", "/secrets-adopt")
			}
			if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 1 secrets from the app server. The database had its own values of these, and kept them: KEY\ndone" {
				t.Fatal(got)
			}
			e.both("todo", "3 map[B:2 KEY:new]")
			if e.plaintext("todo") != "map[]" || e.worker.apps["todo"].runs["KEY"] != "new" {
				t.Error(e.plaintext("todo"), e.worker.apps["todo"].runs)
			}
		})
	}
}

// The worker took a newer set from here and couldn't remove the plaintext. Then
// the database was restored from a backup.
func TestTheWorkerIsAheadAndHasThePlaintext(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "new", "KEY is set.")
	e.worker.apps["todo"].sealed.Revision = 5
	e.worker.apps["todo"].secrets = map[string]string{"KEY": "older"}
	e.save("todo", "KEY", "old")
	if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 1 secrets from the app server. Replaced here: KEY\ndone" {
		t.Fatal(got)
	}
	e.both("todo", "5 map[KEY:new]")
}

// The worker can't open what was adopted, but still has the plaintext.
func TestTheKeyIsGoneBeforeItWasSentBack(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		for _, how := range []string{"secrets-adopt", "a change"} {
			t.Run(fmt.Sprint(how, " damaged ", damaged), func(t *testing.T) {
				e, _ := setupSealed(t)
				e.publish(anna, "todo")
				e.plain("todo", map[string]string{"KEY": "1", "B": "2"})
				e.refusePuts(500)
				e.admin("POST", "/secrets-adopt")
				e.refusePuts(0)
				key, err := hpke.MLKEM768X25519().GenerateKey()
				if err != nil {
					t.Fatal(err)
				}
				e.cfg.SecretsPublicKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
				e.start()
				e.worker.keys = map[string]hpke.PrivateKey{e.p.sealer.id: key}
				e.worker.apps["todo"].damaged = damaged
				if how == "a change" {
					e.mustSet("todo", "C", "3", "C is set.")
					e.both("todo", "3 map[B:2 C:3 KEY:1]")
				} else {
					if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 2 secrets from the app server. Replaced here: B, KEY\ndone" {
						t.Fatal(got)
					}
					e.both("todo", "2 map[B:2 KEY:1]")
					if n := e.restarts("todo"); n != 0 {
						t.Error("restarts:", n)
					}
				}
				if e.plaintext("todo") != "map[]" {
					t.Error("the plaintext is still there")
				}
			})
		}
	}
}

// The worker has the set then, and says 500 all the same.
func TestThePlaintextCantBeRemoved(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "1"})
	e.save("todo", "KEY", "2")
	e.worker.apps["todo"].stuck = true
	// It passes: the second try finds the set there.
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "needs KEY")})
	e.unchanged(e.set("todo", "C", "3"))
	if err := e.p.sendSecrets(t.Context()); err == nil {
		t.Error("nothing said")
	}
	e.both("todo", "1 map[KEY:2]")
	if got := e.plaintext("todo"); got != "map[KEY:1]" {
		t.Fatal(got)
	}
	e.worker.apps["todo"].stuck = false
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("todo", "1 map[KEY:2]")
	if got := e.plaintext("todo"); got != "map[]" {
		t.Fatal(got)
	}
	e.mustSet("todo", "C", "3", "C is set.")
}

// Nobody can tell what would be lost, so the operator has to look.
func TestThePlaintextCantBeRead(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.save("todo", "KEY", "1")
	e.worker.apps["todo"].unreadable = true
	if err := e.p.sendSecrets(t.Context()); err == nil || !strings.Contains(err.Error(), "the operator has to remove the file") {
		t.Error(err)
	}
	e.unchanged(e.set("todo", "KEY", "2"))
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: nothing done: the app server can't read its secrets") {
		t.Error(got)
	}
	e.worker.apps["todo"].unreadable = false
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("todo", "1 map[KEY:1]")
}

// The worker never had what only the database has, also if it is ahead because
// its answer got lost.
func TestALostAdoptionKeepsWhatOnlyTheDatabaseHas(t *testing.T) {
	e, _ := setupSealed(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.mustSet("todo", "KEY", "1", "KEY is saved.")
	e.worker.apps["todo"] = &fakeApp{last: 1, current: 1, states: map[int]string{1: "live"}, files: map[int]map[string]string{}, secrets: map[string]string{"B": "2"}}
	e.worker.loseSeal = true
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: nothing done: ") {
		t.Fatal(got)
	}
	e.unchanged(e.set("todo", "C", "3")) // the operator decides which are right
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: took 1 secrets from the app server. Only the database had these: KEY\n") {
		t.Fatal(got)
	}
	e.both("todo", "3 map[B:2 KEY:1]")
	if e.plaintext("todo") != "map[]" {
		t.Error("the plaintext is still there")
	}
}

func TestSecretsAdopt(t *testing.T) {
	e, log := setupSealed(t)
	for _, app := range []string{"ahead", "none", "plain", "waits"} {
		e.publish(anna, app)
	}
	e.must(anna, "create_app", args{"name": "never"})
	e.worker.apps["orphan"] = &fakeApp{}
	e.plain("plain", map[string]string{"KEY": "plain-value-7"})
	e.mustSet("ahead", "KEY", "1", "KEY is set.")
	e.mustSet("waits", "KEY", "1", "KEY is set.")

	// A database older than the VM.
	old, err := e.p.secretsOf(t.Context(), "ahead")
	if err != nil {
		t.Fatal(err)
	}
	e.mustSet("ahead", "KEY", "2", "KEY is set.")
	e.mustSet("ahead", "NEW", "3", "NEW is set.")
	e.unset("ahead", "KEY", "KEY is removed.")
	e.exec(`DELETE FROM secrets WHERE app = 'ahead'`)
	e.exec(`UPDATE apps SET secrets_revision = 1 WHERE name = 'ahead'`)
	e.exec(`INSERT INTO secrets VALUES ('ahead', 'KEY', $1, $2, 1)`, old.Secrets["KEY"].Key, old.Secrets["KEY"].Sealed)
	for range 2 {
		if err := e.p.sendSecrets(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Count(log.String(), "run secrets-adopt") != 1 {
		t.Error("not said once")
	}
	if status, text := e.set("ahead", "KEY", "4"); status != 400 || !strings.Contains(text, "newer secrets of ahead") {
		t.Fatal(status, text)
	}
	e.must(anna, "deploy", args{"app": "ahead", "upload_id": e.upload(anna, "ahead", "Dockerfile", "FROM scratch")})
	if here, there := e.here("ahead"), e.there("ahead"); here != "1 map[KEY:1]" || there != "4 map[NEW:3]" {
		t.Fatal(here, there)
	}

	e.isDown(true)
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "nothing was done for any app") {
		t.Fatal(got)
	}
	e.mustSet("waits", "KEY", "2", "KEY is saved.")
	e.isDown(false)
	e.worker.loseSeal = true // of ahead, the first
	got := e.admin("POST", "/secrets-adopt")
	if !strings.Contains(got, "ahead: nothing done: ") || !strings.Contains(got, "plain: took 1 secrets from the app server\n") {
		t.Fatal(got)
	}
	want := `ahead: took 1 secrets from the app server. Removed here, as it no longer had them: KEY
never: nothing done: not on the app server, and no secrets here
none: nothing done: it has no secrets
plain: nothing to do: the same secrets here and there
waits: nothing done: the app server has older secrets, and gets the newer ones by itself
"orphan": nothing done: not in the record
done`
	if got := e.admin("POST", "/secrets-adopt"); got != want {
		t.Fatal(got)
	}
	e.both("ahead", "4 map[NEW:3]")
	var detail string
	if err := e.p.db.QueryRow(`SELECT detail FROM audit WHERE app = 'ahead' AND event = 'secrets.adopted'`).Scan(&detail); err != nil || detail != "1 secrets, revision 4, removed: KEY" {
		t.Error(detail, err)
	}
	if !strings.Contains(log.String(), "app=ahead replaced=[] removed=[KEY] not_taken=[]") {
		t.Error("not said")
	}
	e.both("plain", "1 map[KEY:plain-value-7]")
	if e.restarts("plain") != 0 {
		t.Error("adoption restarted the app")
	}
	e.traces(log, "plain-value-7")

	// The same revision with other content.
	s, _ := e.p.sealer.seal("plain", "KEY", "other")
	e.worker.apps["plain"].sealed = &secretSet{Revision: 1, Secrets: map[string]sealedSecret{"KEY": s}}
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "plain: took 1 secrets from the app server. Replaced here: KEY\n") {
		t.Fatal(got)
	}
	e.both("plain", "1 map[KEY:other]")
}

// Saved here before the worker knew the app, which then got plaintext from a
// publisher without a public key.
func TestAdoptionKeepsWhatOnlyTheDatabaseHas(t *testing.T) {
	e, _ := setupSealed(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.mustSet("todo", "KEY", "1", "KEY is saved.")
	e.worker.apps["todo"] = &fakeApp{last: 1, current: 1, states: map[int]string{1: "live"}, files: map[int]map[string]string{}, secrets: map[string]string{"B": "2"}}
	if err := e.p.sendSecrets(t.Context()); err != nil || e.there("todo") != "plaintext map[B:2]" {
		t.Fatal(err, e.there("todo"))
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "secrets set: B KEY\n") {
		t.Error(text)
	}
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "Only the database had these: KEY") {
		t.Fatal(got)
	}
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("todo", "3 map[B:2 KEY:1]")
}

func TestFalseAnswersAboutSecrets(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", "KEY is set.")
	e.worker.apps["todo"].sealed.Revision = 5 // so that there is something to settle
	good := e.worker.apps["todo"].sealed.Secrets["KEY"]
	many := map[string]sealedSecret{}
	for i := range maxSecrets + 1 {
		many[fmt.Sprintf("KEY_%d", i)] = good
	}
	for what, lie := range map[string]func(*secretSet){
		"PORT":       func(s *secretSet) { s.Secrets["PORT"] = good },
		"a bad name": func(s *secretSet) { s.Secrets["a\x1b[2J"] = good },
		"too many":   func(s *secretSet) { s.Secrets = many },
		"other key":  func(s *secretSet) { s.Secrets["KEY"] = sealedSecret{"0123456789abcdef", good.Sealed} },
		"too short":  func(s *secretSet) { s.Secrets["KEY"] = sealedSecret{good.Key, good.Sealed[:sealOverhead-1]} },
		"too long":   func(s *secretSet) { s.Secrets["KEY"] = sealedSecret{good.Key, make([]byte, sealOverhead+maxSecret+1)} },
		"one less":   func(s *secretSet) { s.Secrets = nil },
		"one more":   func(s *secretSet) { s.Secrets["MORE"] = good },
		"far ahead":  func(s *secretSet) { s.Revision = 1 << 40 },
		"behind":     func(s *secretSet) { s.Revision = 1 },
		"negative":   func(s *secretSet) { s.Revision = -1 },
	} {
		e.worker.lie = lie
		got := e.admin("POST", "/secrets-adopt")
		if !strings.Contains(got, "todo: nothing done: the app server gave an answer about secrets that makes no sense") || strings.Contains(got, "\x1b") {
			t.Errorf("%s: %s", what, got)
		}
		if here := e.here("todo"); here != "1 map[KEY:1]" {
			t.Fatalf("%s: %s", what, here)
		}
	}
	e.worker.lie = nil
	e.worker.apps["todo"].sealed.Revision = 1 + maxJump + 1
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "makes no sense") {
		t.Error(got)
	}
	e.worker.apps["todo"].sealed.Revision = 1 + maxJump
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "took 1 secrets") {
		t.Error(got)
	}

	// Without the key nothing is saved, and the reason is shown.
	keys := e.worker.keys
	e.worker.keys = nil
	if status, text := e.set("todo", "KEY", "2"); status != 400 || !strings.Contains(text, "Tell the operator") {
		t.Error(status, text)
	}
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "doesn't hold the private key") {
		t.Error(got)
	}
	if got := e.admin("GET", "/list"); !strings.Contains(got, "secrets can't be opened: no key for them\n") && !strings.HasSuffix(got, "secrets can't be opened: no key for them") {
		t.Errorf("%q", got)
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "can't open its secrets") || !strings.Contains(text, "\nno key for them\n") {
		t.Errorf("%q", text)
	}
	if _, text := e.browse(anna, "GET", "/apps/todo", nil, nil); !strings.Contains(text, "<pre>no key for them</pre>") {
		t.Error(text)
	}
	e.worker.keys = keys
	if here := e.here("todo"); !strings.HasSuffix(here, "map[KEY:1]") {
		t.Error(here)
	}
}

func TestDeletedSecretsStayDeleted(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", "KEY is set.")
	e.must(anna, "delete_app", args{"app": "todo"})
	rows := func() (n int) {
		if err := e.p.db.QueryRow(`SELECT count(*) FROM secrets`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if rows() != 0 {
		t.Fatal("rows of a deleted app")
	}
	e.publish(anna, "todo")
	if text := e.must(anna, "list_apps", nil); strings.Contains(text, "KEY") || strings.Contains(text, "secrets") {
		t.Error(text)
	}
	if got := e.here("todo"); got != "2 map[]" {
		t.Fatal(got)
	}
	e.mustSet("todo", "B", "2", "B is set.")
	e.both("todo", "3 map[B:2]")

	// The release before this one leaves the rows.
	older := func() {
		e.worker.Lock()
		defer e.worker.Unlock()
		delete(e.worker.apps, "todo")
		e.exec(`DELETE FROM versions`)
		e.exec(`UPDATE apps SET deleted = 1, live = 0 WHERE name = 'todo'`)
	}
	older()
	if rows() != 0 {
		t.Fatal("rows of a deleted app")
	}
	e.publish(anna, "todo")
	e.mustSet("todo", "C", "3", "C is set.")
	older()
	e.publish(anna, "todo")
	if rows() != 0 || e.there("todo") != "plaintext map[]" {
		t.Fatal("the new app has the old one's secrets", e.there("todo"))
	}
	// It can also make the app again, before this release looks.
	e.mustSet("todo", "D", "4", "D is set.")
	older()
	e.exec(`UPDATE apps SET deleted = NULL, created = 2 WHERE name = 'todo'`)
	if got := e.here("todo"); !strings.HasSuffix(got, " map[]") {
		t.Fatal(got)
	}
}

func TestTwoCopiesSetSecrets(t *testing.T) {
	first, _ := setupSealed(t)
	second := *first
	second.p, second.url, _ = first.another()
	first.publish(anna, "todo")
	u := User{anna.id, anna.name}
	ctx, stop := context.WithCancel(t.Context())
	var sending, all sync.WaitGroup
	for _, p := range []*Publisher{first.p, second.p} {
		sending.Go(func() {
			for ctx.Err() == nil {
				p.sendSecrets(ctx)
				pause(ctx, 5*time.Millisecond)
			}
		})
	}
	const each = 5
	want := map[string]string{}
	for i := range 4 {
		p := []*Publisher{first.p, second.p}[i%2]
		name := fmt.Sprintf("KEY_%d", i)
		want[name] = fmt.Sprint(each - 1)
		all.Go(func() {
			for n := range each {
				value := fmt.Sprint(n)
				for {
					_, err := p.SetSecret(t.Context(), u, "todo", name, &value)
					if err == nil {
						break
					}
					if !strings.Contains(err.Error(), "another change") {
						t.Error(err)
						return
					}
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
	all.Wait()
	stop()
	sending.Wait()
	first.both("todo", fmt.Sprint(4*each, want))
	var n, revisions int
	if err := first.p.db.QueryRow(`SELECT (SELECT count(*) FROM audit WHERE event = 'secret.set'), count(DISTINCT revision) FROM secrets`).Scan(&n, &revisions); err != nil || n != 4*each || revisions != 4 {
		t.Fatal(n, revisions, err)
	}
}

// While a key is being replaced, an app has values for both. The newest of each
// name counts, whichever key this copy seals for.
func TestNewestRowOfEachName(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "A", "1", "A is set.")
	e.mustSet("todo", "B", "1", "B is set.")
	e.exec(`INSERT INTO secrets VALUES ('todo', 'A', '0000000000000000', 'old', 1)`)
	e.exec(`UPDATE secrets SET revision = 2 WHERE app = 'todo' AND key != '0000000000000000'`)
	e.both("todo", "2 map[A:1 B:1]")
	e.mustSet("todo", "A", "2", "A is set.")
	e.unset("todo", "B", "B is removed.")
	var n int
	if err := e.p.db.QueryRow(`SELECT count(*) FROM secrets`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	e.both("todo", "4 map[A:2]")
}

func TestRebuildAllWithSealedSecrets(t *testing.T) {
	e, _ := setupSealed(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.mustSet("todo", "KEY", "1", "KEY is saved.")
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "needs KEY")})
	clear(e.worker.apps) // a new disk
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "todo: not on the app server") {
		t.Error(text)
	}
	// It has the secrets, and no version.
	if err := e.p.catchUp(t.Context(), "todo", true); err != nil {
		t.Fatal(err)
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "todo: not on the app server") {
		t.Error(text)
	}
	if got := e.admin("GET", "/list"); !strings.Contains(got, "not on the app server") {
		t.Error(got)
	}
	clear(e.worker.apps)
	// The key may reach a new VM later. Only what needs it waits for it.
	e.must(anna, "create_app", args{"name": "plain"})
	e.must(anna, "deploy", args{"app": "plain", "upload_id": e.upload(anna, "plain", "Dockerfile", "FROM scratch")})
	clear(e.worker.apps)
	keys, id := e.worker.keys, e.p.sealer.id
	e.worker.keys = nil
	if got := e.admin("POST", "/rebuild-all"); !strings.Contains(got, "plain: live again, as version 2\ntodo: skipped") || !strings.Contains(got, id) || !strings.Contains(got, "run this again") {
		t.Fatal(got)
	}
	if e.there("todo") != "unknown" || e.count(`SELECT count(*) FROM versions WHERE app = 'todo'`) != 1 {
		t.Fatal("something was done")
	}
	var why string // for the operator's page
	if err := e.p.db.QueryRow(`SELECT error FROM rebuilt WHERE app = 'todo' AND result = 'failed'`).Scan(&why); err != nil || !strings.Contains(why, id) {
		t.Error(why, err)
	}
	// It counts which key the secrets are sealed for, not which is the setting.
	e.worker.keys = keys
	e.otherKey()
	e.start()
	if got := e.admin("POST", "/rebuild-all"); got != "plain: still there\ntodo: live again, as version 2\ndone" {
		t.Fatal(got)
	}
	e.both("todo", "1 map[KEY:1]")
}

func TestWithoutAPublicKey(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", "KEY is set.")
	if got := e.there("todo"); got != "plaintext map[KEY:1]" {
		t.Fatal(got)
	}
	var n int
	if err := e.p.db.QueryRow(`SELECT count(*) + (SELECT sum(secrets_revision) FROM apps) FROM secrets`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "SECRETS_PUBLIC_KEY is not set") {
		t.Fatal(got)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); e.p.SendSecrets(t.Context()) }()
	<-ended // at once
}

// An app that the worker doesn't know gets its secrets first, and that is where
// it says that it has no room.
func TestNoRoomForSecrets(t *testing.T) {
	e, _ := setupSealed(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.mustSet("todo", "KEY", "1", "KEY is saved.")
	e.refusePuts(507)
	asked := 0
	e.worker.before = func(r *http.Request) {
		if r.Method == "PUT" {
			asked++
		}
	}
	text, _ := e.call(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")})
	if !strings.Contains(text, "not today") || strings.Contains(text, "secrets") || asked != 1 {
		t.Error(asked, text)
	}
}

// The migration for secrets comes after all that are in main: production has
// those by number. Once another follows it, this needs its number instead.
func TestSecretsMigrateLast(t *testing.T) {
	db, err := sql.Open("pgx", testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	all := migrations
	last := len(all) - 1
	db.Exec(`CREATE TABLE migrated (entries integer NOT NULL)`)
	for i, m := range all {
		if strings.Contains(m, "CREATE TABLE secrets") {
			if i != last {
				t.Fatalf("entry %d of %d", i+1, len(all))
			}
			break
		}
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
		db.Exec(`INSERT INTO migrated VALUES ($1)`, i+1)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, name, first_seen) VALUES ('a', 'a', 1)`)
	exec(`INSERT INTO apps (name, owner, created) VALUES ('todo', 'a', 1)`)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO secrets (app, name, key, sealed, revision) VALUES ('todo', 'KEY', 'k', 'sealed', 1)`)
	exec(`UPDATE apps SET live = 1`)
	count := func() (n, revision int) {
		if err := db.QueryRow(`SELECT (SELECT count(*) FROM secrets), secrets_revision FROM apps`).Scan(&n, &revision); err != nil {
			t.Fatal(err)
		}
		return n, revision
	}
	if n, revision := count(); n != 1 || revision != 0 {
		t.Fatal(n, revision)
	}
	exec(`UPDATE apps SET deleted = 1`)
	exec(`UPDATE apps SET deleted = 2`)
	if n, revision := count(); n != 0 || revision != 1 {
		t.Fatal(n, revision)
	}
}

func (e *env) restore(app string, set *secretSet) {
	e.t.Helper()
	e.exec(`DELETE FROM secrets WHERE app = $1`, app)
	e.exec(`UPDATE apps SET secrets_revision = $2, secrets_unconfirmed = false WHERE name = $1`, app, set.Revision)
	for name, s := range set.Secrets {
		e.exec(`INSERT INTO secrets (app, name, key, sealed, revision) VALUES ($1, $2, $3, $4, $5)`, app, name, s.Key, s.Sealed, set.Revision)
	}
}

// The database is restored from a backup, and a change while the worker is away
// brings it to the worker's revision.
func TestTheSameRevisionWithOtherSecrets(t *testing.T) {
	e, log := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", "KEY is set.")
	backup, err := e.p.secretsOf(t.Context(), "todo")
	if err != nil {
		t.Fatal(err)
	}
	e.mustSet("todo", "KEY", "2", "KEY is set.")
	e.restore("todo", backup)
	e.isDown(true)
	e.mustSet("todo", "KEY", "3", "KEY is saved. The app gets it")
	e.isDown(false)
	for range 3 {
		if err := e.p.sendSecrets(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(log.String(), "run secrets-adopt"); n != 1 || e.p.secretsDiffer.Load() != 1 {
		t.Error("said", n, "differing", e.p.secretsDiffer.Load())
	}
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "other secrets than are saved here") {
		t.Error(text)
	}
	e.unchanged(e.set("todo", "B", "4"))
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "needs KEY")})
	if here, there := e.here("todo"), e.there("todo"); here != "2 map[KEY:3]" || there != "2 map[KEY:2]" {
		t.Fatal(here, there)
	}
	if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 1 secrets from the app server. Replaced here: KEY\ndone" {
		t.Fatal(got)
	}
	e.both("todo", "2 map[KEY:2]")
	var detail string
	if err := e.p.db.QueryRow(`SELECT detail FROM audit WHERE event = 'secrets.adopted'`).Scan(&detail); err != nil || detail != "1 secrets, revision 2, replaced: KEY" {
		t.Error(detail, err)
	}
	if !strings.Contains(log.String(), "app=todo replaced=[KEY] removed=[] not_taken=[]") {
		t.Error("not said")
	}
	e.p.sendSecrets(t.Context())
	if e.p.secretsDiffer.Load() != 0 {
		t.Error("still differing")
	}
	e.mustSet("todo", "B", "4", "B is set.")

	// A worker without digests is taken at its revision.
	e.worker.old = true
	e.mustSet("todo", "B", "5", "B is set.")
	e.both("todo", "4 map[B:5 KEY:2]")
	if err := e.p.sendSecrets(t.Context()); err != nil || e.p.secretsDiffer.Load() != 0 {
		t.Error(err)
	}
}

// The answer to an adoption is lost, and changes pass its revision meanwhile.
func TestTheAdoptedRevisionIsLower(t *testing.T) {
	for _, how := range []string{"secrets-adopt", "a change"} {
		for changes := 1; changes <= 2; changes++ {
			t.Run(fmt.Sprint(how, " after ", changes), func(t *testing.T) {
				e, _ := setupSealed(t)
				e.publish(anna, "todo")
				e.plain("todo", map[string]string{"KEY": "1"})
				// Removed without a public key, which never arrived.
				e.exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (unixepoch(), 'x', 'todo', 'secret.removed', 'KEY')`)
				e.worker.loseSeal = true
				e.admin("POST", "/secrets-adopt")
				e.isDown(true)
				e.mustSet("todo", "B", "2", "B is saved.")
				if changes == 2 {
					e.mustSet("todo", "C", "3", "C is saved.")
				}
				e.isDown(false)
				if how == "a change" {
					e.mustSet("todo", "D", "4", "D is set.")
				} else if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: took 1 secrets from the app server. Only the database had these: B") {
					t.Fatal(got)
				}
				want := map[string]string{"KEY": "1", "B": "2"}
				revision := changes + 1
				if changes == 2 {
					want["C"] = "3"
				}
				if how == "a change" {
					want["D"] = "4"
					revision++
				}
				e.both("todo", fmt.Sprint(revision, " ", want))
				if e.plaintext("todo") != "map[]" {
					t.Error("the plaintext is still there")
				}
			})
		}
	}
}

// The set from here then takes the place of plaintext that an older release could
// have changed, although the worker has a revision.
func TestAReplacedPlaintextIsSaid(t *testing.T) {
	e, log := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "there"})
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (unixepoch(), 'x', 'todo', 'secret.removed', 'KEY')`)
	e.worker.loseSeal = true
	e.admin("POST", "/secrets-adopt")
	e.isDown(true)
	e.mustSet("todo", "KEY", "here", "KEY is saved.")
	e.mustSet("todo", "B", "2", "B is saved.")
	e.isDown(false)
	for range 2 {
		if err := e.p.sendSecrets(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	e.both("todo", "2 map[B:2 KEY:here]")
	if n := strings.Count(log.String(), "replaced secrets that the worker had in plaintext"); n != 1 {
		t.Error("said", n)
	}

	// Also if the operator is first.
	e.publish(anna, "three")
	e.plain("three", map[string]string{"KEY": "there"})
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (unixepoch(), 'x', 'three', 'secret.removed', 'KEY')`)
	e.worker.loseSeal = true
	e.admin("POST", "/secrets-adopt")
	e.isDown(true)
	e.mustSet("three", "KEY", "here", "KEY is saved.")
	e.mustSet("three", "B", "2", "B is saved.")
	e.isDown(false)
	if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "three: all of its secrets were here already, and the app server has them now") {
		t.Error(got)
	}
	e.both("three", "2 map[B:2 KEY:here]")
	if n := strings.Count(log.String(), "replaced secrets that the worker had in plaintext"); n != 2 {
		t.Error("said", n)
	}

	// What is only sent back replaces nothing.
	e.publish(anna, "two")
	e.plain("two", map[string]string{"KEY": "1"})
	e.refusePuts(500)
	e.admin("POST", "/secrets-adopt")
	e.refusePuts(0)
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("two", "1 map[KEY:1]")
	if n := strings.Count(log.String(), "replaced secrets that the worker had in plaintext"); n != 2 {
		t.Error("said", n)
	}
}

// The database has nothing left by then, and its revision still only grows.
func TestTheAdoptedRevisionNeverLowersOurs(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.plain("todo", map[string]string{"KEY": "1"})
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (unixepoch(), 'x', 'todo', 'secret.removed', 'KEY')`)
	e.worker.loseSeal = true
	e.admin("POST", "/secrets-adopt")
	e.isDown(true)
	e.mustSet("todo", "B", "2", "B is saved.")
	e.unset("todo", "B", "B is removed here.")
	e.isDown(false)
	if got := e.admin("POST", "/secrets-adopt"); got != "todo: took 1 secrets from the app server\ndone" {
		t.Fatal(got)
	}
	e.both("todo", "3 map[KEY:1]")
}

// Only the worker would have the new value, and the older one that is sealed
// here would replace it once the public key is back.
func TestNoChangeWithoutThePublicKey(t *testing.T) {
	e, log := setupSealed(t)
	e.publish(anna, "none")
	public := e.cfg.SecretsPublicKey
	for _, app := range []string{"todo", "two"} {
		e.must(anna, "create_app", args{"name": app})
		e.mustSet(app, "KEY", "old", "KEY is saved.")
	}
	e.cfg.SecretsPublicKey = ""
	e.start()
	for _, app := range []string{"todo", "two"} {
		e.must(anna, "deploy", args{"app": app, "upload_id": e.upload(anna, app, "Dockerfile", "FROM scratch")})
	}
	events := e.events("todo")
	e.unchanged(e.set("todo", "KEY", "new"))
	e.unchanged(e.set("todo", "B", "new"))
	e.unchanged(e.remove("todo", "KEY"))
	if e.there("todo") != "plaintext map[]" || e.events("todo") != events {
		t.Fatal(e.there("todo"), e.events("todo"))
	}
	e.mustSet("none", "KEY", "1", "KEY is set.") // has nothing here

	// An older release sets it all the same. Nobody can tell that from a copy that
	// is damaged, so at least it is said.
	e.worker.apps["todo"].secrets = map[string]string{"KEY": "new"}
	e.worker.apps["two"].secrets = map[string]string{"KEY": "newer-value", "B": "2"}
	e.cfg.SecretsPublicKey = public
	e.start()
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("todo", "1 map[KEY:old]")
	if strings.Count(log.String(), "replaced secrets that the worker had in plaintext") != 1 {
		t.Error("not said")
	}

	// The same if a change adopts what is only there.
	e.mustSet("two", "C", "3", "C is set.")
	e.both("two", "4 map[B:2 C:3 KEY:old]")
	if text := log.String(); !strings.Contains(text, `app=two replaced=[] removed=[] not_taken=[KEY]`) || strings.Contains(text, "newer-value") {
		t.Error("not said, or a value")
	}
	var detail string
	if err := e.p.db.QueryRow(`SELECT detail FROM audit WHERE app = 'two' AND event = 'secrets.adopted'`).Scan(&detail); err != nil || detail != "1 secrets, revision 3, not taken: KEY" {
		t.Error(detail, err)
	}
}

// An attempt is recorded before the worker is asked. One that failed without a
// public key counts as a secret that only the worker has.
func TestAFailedAttemptWhileTheWorkerIsAway(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.exec(`INSERT INTO audit (time, user_id, app, event, detail) VALUES (1, 'x', 'todo', 'secret.set', 'FAILED')`)
	e.isDown(true)
	status, text := e.set("todo", "KEY", "1")
	if e.unchanged(status, text); !strings.Contains(text, "aren&#39;t saved here: FAILED. Once it answers, set them again, or remove those that the app doesn&#39;t need") || strings.Contains(text, "few minutes") {
		t.Fatal(text)
	}
	e.isDown(false)
	e.unset("todo", "FAILED", "FAILED is removed.")
	e.isDown(true)
	e.mustSet("todo", "KEY", "1", "KEY is saved.")
}

func (e *env) otherKey() hpke.PrivateKey {
	e.t.Helper()
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		e.t.Fatal(err)
	}
	e.cfg.SecretsPublicKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	return key
}

// It would take the place of the good value, and nobody could open it.
func TestAWrongKeyWhileTheWorkerIsAway(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", "KEY is set.")
	right := e.cfg.SecretsPublicKey
	key := e.otherKey()
	e.start()
	e.p.sendSecrets(t.Context())
	e.isDown(true)
	e.unchanged(e.set("todo", "KEY", "2"))
	e.unchanged(e.remove("todo", "KEY"))
	e.isDown(false)
	e.both("todo", "1 map[KEY:1]")

	// Once the worker has been seen with it, it is good. That is remembered.
	v, old := readVectors(t)
	e.worker.keys = map[string]hpke.PrivateKey{v.KeyID: old, e.p.sealer.id: key}
	e.p.sendSecrets(t.Context())
	e.start()
	e.isDown(true)
	e.mustSet("todo", "KEY", "2", "KEY is saved.")
	e.isDown(false)
	e.p.sendSecrets(t.Context())
	e.both("todo", "2 map[KEY:2]")

	// And no longer when the worker has lost it.
	e.worker.keys = map[string]hpke.PrivateKey{e.p.sealer.id: key}
	e.p.sendSecrets(t.Context())
	e.cfg.SecretsPublicKey = right
	e.start()
	e.isDown(true)
	e.unchanged(e.set("todo", "KEY", "3"))
	e.isDown(false)
	e.both("todo", "2 map[KEY:2]")
}

// What is only here and what is only there are too many together. Nothing is
// asked of the worker then, and removing one that is only here helps.
func TestTooManySecretsTogether(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	there := map[string]string{}
	for i := range maxSecrets - 1 {
		there[fmt.Sprintf("KEY_%d", i)] = "1"
	}
	e.save("todo", "A", "1")
	e.save("todo", "B", "2")
	e.plain("todo", there)
	for range 2 {
		status, text := e.set("todo", "KEY_0", "2")
		if e.unchanged(status, text); !strings.Contains(text, "51 secrets") || !strings.Contains(text, "Remove 1 of these first: A, B") {
			t.Fatal(text)
		}
		e.unchanged(e.remove("todo", "KEY_0"))
		if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "Remove 1 of these first: A, B") {
			t.Fatal(got)
		}
	}
	if !strings.HasPrefix(e.there("todo"), "plaintext ") {
		t.Fatal("sealed all the same")
	}
	e.unset("todo", "A", "A is removed.")
	if here := e.here("todo"); here != "3 map[B:2]" {
		t.Fatal(here)
	}
	e.unset("todo", "KEY_0", "KEY_0 is removed.")
	if here := e.here("todo"); here != e.there("todo") || strings.Contains(here, "KEY_0:") || !strings.Contains(here, "B:2") || !strings.Contains(here, "KEY_1:1") {
		t.Fatal(here)
	}
}

// Nothing sends these by itself.
func TestSecretsThatWaitForAnAdoption(t *testing.T) {
	e, log := setupSealed(t)
	e.publish(anna, "todo")
	e.save("todo", "KEY", "1")
	e.plain("todo", map[string]string{"B": "2"})
	for range 3 {
		if err := e.p.sendSecrets(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(log.String(), "run secrets-adopt"); n != 1 {
		t.Error("said", n)
	}
	text := e.must(anna, "list_apps", nil)
	_, page := e.browse(anna, "GET", "/apps/todo", nil, nil)
	for _, text := range []string{text, page} {
		if strings.Contains(text, "by themselves") || !strings.Contains(text, "It gets them with the next change") || !strings.Contains(text, "KEY") {
			t.Error(text)
		}
	}
	e.mustSet("todo", "C", "3", "C is set.")
	e.both("todo", "4 map[B:2 C:3 KEY:1]")
	if text := e.must(anna, "list_apps", nil); strings.Contains(text, "It gets them") {
		t.Error(text)
	}
}

// New secrets don't start an app that isn't running, and the worker answers as
// if all were well.
func TestSecretsOfAnAppThatDoesntRun(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "wrong", "KEY is set.")
	e.worker.apps["todo"].stopped = true // it kept crashing
	e.mustSet("todo", "KEY", "right", "KEY is saved. The app is stopped, and gets it when it is started again.")
	e.unset("todo", "KEY", "KEY is removed.")
	e.worker.apps["todo"].stopped = false
	e.mustSet("todo", "KEY", "right", "KEY is set.")

	e.must(anna, "create_app", args{"name": "new"})
	e.must(anna, "deploy", args{"app": "new", "upload_id": e.upload(anna, "new", "Dockerfile", "needs KEY")})
	e.mustSet("new", "KEY", "1", "KEY is saved. The app gets it when it is deployed.")
}

// While a key is being replaced, two copies can seal for different ones.
func TestTwoCopiesWithDifferentKeys(t *testing.T) {
	first, _ := setupSealed(t)
	v, old := readVectors(t)
	second := *first
	key := second.otherKey()
	first.worker.keys = map[string]hpke.PrivateKey{v.KeyID: old}
	second.p, second.url, _ = second.another()
	id := second.p.sealer.id
	first.publish(anna, "todo")

	// The worker doesn't hold the second one yet.
	first.mustSet("todo", "A", "1", "A is set.")
	second.unchanged(second.set("todo", "A", "2"))
	first.isDown(true)
	second.unchanged(second.set("todo", "A", "2"))
	first.isDown(false)
	first.both("todo", "1 map[A:1]")

	first.worker.keys[id] = key
	second.mustSet("todo", "A", "2", "A is set.")
	first.mustSet("todo", "B", "3", "B is set.")
	second.mustSet("todo", "C", "4", "C is set.")
	first.mustSet("todo", "A", "5", "A is set.")
	first.both("todo", "5 map[A:5 B:3 C:4]")
	n := first.restarts("todo")
	for _, e := range []*env{first, &second} {
		if err := e.p.sendSecrets(t.Context()); err != nil || e.p.secretsDiffer.Load() != 0 {
			t.Fatal(err, e.p.secretsDiffer.Load())
		}
		if got := e.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: nothing ") {
			t.Fatal(got)
		}
	}
	first.both("todo", "5 map[A:5 B:3 C:4]")

	// The same revision, sealed for either key: what is taken is what counts.
	second.mustSet("todo", "C", "6", "C is set.")
	s, err := first.p.sealer.seal("todo", "C", "7")
	if err != nil {
		t.Fatal(err)
	}
	first.worker.apps["todo"].sealed.Secrets["C"] = s
	if got := first.admin("POST", "/secrets-adopt"); !strings.Contains(got, "todo: took 3 secrets from the app server. Replaced here: C") {
		t.Fatal(got)
	}
	first.both("todo", "6 map[A:5 B:3 C:7]")
	n = first.restarts("todo")

	// What the worker still has in plaintext is adopted once, by whichever copy.
	first.publish(anna, "plain")
	first.plain("plain", map[string]string{"KEY": "1"})
	second.mustSet("plain", "B", "2", "B is set.")
	first.mustSet("plain", "KEY", "3", "KEY is set.")
	first.both("plain", "3 map[B:2 KEY:3]")
	if first.restarts("todo") != n {
		t.Error("restarted")
	}
}
