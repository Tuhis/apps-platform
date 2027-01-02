package worker

import (
	"bytes"
	"crypto/hpke"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

// secretsTest is a worker whose app poll answers over HTTP, so that starting it
// works.
type secretsTest struct {
	*testing.T
	w      *Worker
	docker *fakeDocker
	log    *bytes.Buffer
	key    hpke.PrivateKey
	id     string
	dead   atomic.Bool // the app doesn't answer
}

func newSecretsTest(t *testing.T) *secretsTest {
	app := httptest.NewUnstartedServer(nil)
	s := &secretsTest{T: t, log: &bytes.Buffer{}}
	app.Config.Handler = http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if s.dead.Load() {
			panic(http.ErrAbortHandler)
		}
	})
	app.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	app.Start()
	t.Cleanup(app.Close)
	var port int
	fmt.Sscanf(app.URL, "http://127.0.0.1:%d", &port)
	w, docker, _ := testWorker(t, func(a *App) { a.Port = port })
	w.cfg.StartTimeout.Duration = 10 * time.Second
	w.cfg.FirstPort, w.cfg.LastPort = 1, 9
	docker.up = true
	s.w, s.docker = w, docker
	w.log = slog.New(slog.NewTextHandler(s.log, nil))
	s.key, s.id = s.addKey("current")
	return s
}

func (s *secretsTest) addKey(file string) (hpke.PrivateKey, string) {
	s.Helper()
	os.MkdirAll(s.w.cfg.SecretKeys, 0o700)
	var private bytes.Buffer
	if err := sealed.NewKey(&private, &bytes.Buffer{}); err != nil {
		s.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.w.cfg.SecretKeys, file), private.Bytes(), 0o600); err != nil {
		s.Fatal(err)
	}
	key, _ := sealed.ParsePrivateKey(private.Bytes())
	return key, sealed.KeyID(key.PublicKey().Bytes())
}

// set seals pairs of names and values.
func (s *secretsTest) set(app string, revision int64, pairs ...string) *sealed.Set {
	s.Helper()
	set := &sealed.Set{Revision: revision, Secrets: map[string]sealed.Secret{}}
	for i := 0; i < len(pairs); i += 2 {
		b, err := sealed.Seal(s.key.PublicKey(), app, pairs[i], []byte(pairs[i+1]))
		if err != nil {
			s.Fatal(err)
		}
		set.Secrets[pairs[i]] = sealed.Secret{Key: s.id, Sealed: b}
	}
	return set
}

func (s *secretsTest) call(method, path string, in any, status int) (answer struct {
	Revision int64
	Started  bool
	Error    string
	Secrets  map[string]sealed.Secret
}) {
	s.Helper()
	b, _ := json.Marshal(in)
	if text, ok := in.(string); ok {
		b = []byte(text)
	}
	rec := httptest.NewRecorder()
	s.w.Handler().ServeHTTP(rec, httptest.NewRequest(method, "/v1/apps"+path, bytes.NewReader(b)))
	if rec.Code != status {
		s.Fatalf("%s %s: %d %s, not %d", method, path, rec.Code, rec.Body, status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		s.Fatal(err)
	}
	s.noValues(rec.Body.String())
	return answer
}

// Every value in these tests has "v4lue" in it.
func (s *secretsTest) noValues(text string) {
	s.Helper()
	if strings.Contains(text, "v4lue") {
		s.Errorf("a value: %s", text)
	}
}

func (s *secretsTest) status(app string) (found appStatus) {
	s.Helper()
	for _, a := range s.w.list() {
		if a.Name == app {
			found = a
		}
	}
	return found
}

func (s *secretsTest) started() (n int) {
	s.docker.mu.Lock()
	defer s.docker.mu.Unlock()
	for _, c := range s.docker.calls {
		if c == "POST /containers/create" {
			n++
		}
	}
	return n
}

// has compares the container's environment, without what every app has.
func (s *secretsTest) has(want ...string) {
	s.Helper()
	s.docker.mu.Lock()
	defer s.docker.mu.Unlock()
	var got []string
	for _, e := range s.docker.env {
		if e != "PORT=8080" && e != "PATH=/bin" && e != "LANG=C" {
			got = append(got, e)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		s.Errorf("the app has %q, not %q", got, want)
	}
}

func (s *secretsTest) exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// The publisher's tests read the same file.
func TestDigestOfASet(t *testing.T) {
	b, err := os.ReadFile("testdata/digest-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Sets []struct {
			Set    sealed.Set
			Digest string
		}
	}
	if err := json.Unmarshal(b, &v); err != nil || len(v.Sets) == 0 {
		t.Fatal(len(v.Sets), err)
	}
	for _, x := range v.Sets {
		if got := x.Set.Digest(); got != x.Digest {
			t.Errorf("revision %d: %s", x.Set.Revision, got)
		}
	}

	s := newSecretsTest(t)
	if a := s.status("poll"); a.SecretsDigest != "" {
		t.Error("a digest without a set")
	}
	set := s.set("poll", 3, "KEY", "v4lue")
	s.call("PUT", "/poll/secrets", set, 200)
	if a := s.status("poll"); a.SecretsDigest != set.Digest() {
		t.Errorf("%+v", a)
	}
	// Nobody can open it now, but it is still the same.
	if err := os.RemoveAll(s.w.cfg.SecretKeys); err != nil {
		t.Fatal(err)
	}
	if a := s.status("poll"); a.SecretsDigest != set.Digest() || a.SecretsError == "" {
		t.Errorf("%+v", a)
	}
}

func TestSealedSecretsReachTheApp(t *testing.T) {
	s := newSecretsTest(t)
	first := s.set("poll", 3, "KEY", "v4lue", "OTHER", "v4lue=2\nä")
	if a := s.call("PUT", "/poll/secrets", first, 200); a.Revision != 3 || !a.Started {
		t.Errorf("%+v", a)
	}
	s.has("KEY=v4lue", "OTHER=v4lue=2\nä")
	if a := s.status("poll"); a.SecretsRevision != 3 || !slices.Equal(a.Secrets, []string{"KEY", "OTHER"}) || a.SecretsError != "" {
		t.Errorf("%+v", a)
	}

	// The same again, and the same values sealed again, restart nothing.
	n := s.started()
	s.call("PUT", "/poll/secrets", first, 200)
	s.call("PUT", "/poll/secrets", s.set("poll", 4, "KEY", "v4lue", "OTHER", "v4lue=2\nä"), 200)
	if s.started() != n {
		t.Error("it was restarted for nothing")
	}

	s.call("PUT", "/poll/secrets", first, 409)
	if a := s.call("PUT", "/poll/secrets", s.set("poll", 4, "KEY", "v4lue"), 409); !strings.Contains(a.Error, "not newer") {
		t.Error(a.Error)
	}
	s.has("KEY=v4lue", "OTHER=v4lue=2\nä")

	// One that is removed is gone, although the values left are the same.
	s.call("PUT", "/poll/secrets", s.set("poll", 5, "KEY", "v4lue"), 200)
	s.has("KEY=v4lue")
	s.call("PUT", "/poll/secrets", s.set("poll", 9), 200)
	s.has()

	// A publisher from before must not go around it.
	s.call("PUT", "/poll/secrets/KEY", "old v4lue", 409)
	s.call("DELETE", "/poll/secrets/KEY", nil, 409)
	s.noValues(s.log.String())
}

func TestBadSetsAreRefusedWhole(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 200)
	good := func(pairs ...string) *sealed.Set {
		return s.set("poll", 2, append([]string{"GOOD", "v4lue"}, pairs...)...)
	}
	moved := good()
	moved.Secrets["OTHER"] = moved.Secrets["GOOD"]
	damaged := good()
	damaged.Secrets["GOOD"].Sealed[1138] ^= 1
	short := good()
	short.Secrets["GOOD"] = sealed.Secret{Key: s.id, Sealed: []byte("x")}
	unknown := good()
	unknown.Secrets["GOOD"] = sealed.Secret{Key: "0123456789abcdef", Sealed: unknown.Secrets["GOOD"].Sealed}
	nameless := good()
	nameless.Secrets["GOOD"] = sealed.Secret{Key: "", Sealed: nameless.Secrets["GOOD"].Sealed}
	many := []string{}
	for i := range sealed.Max {
		many = append(many, fmt.Sprint("K", i), "v4lue")
	}
	for name, c := range map[string]struct {
		set    *sealed.Set
		status int
	}{
		"of another app":   {s.set("other", 2, "KEY", "v4lue"), 400},
		"of another name":  {moved, 400},
		"damaged":          {damaged, 400},
		"too short":        {short, 400},
		"unknown key":      {unknown, 412},
		"no key":           {nameless, 412},
		"PORT":             {good("PORT", "v4lue"), 400},
		"a bad name":       {good("key", "v4lue"), 400},
		"too long":         {good("LONG", strings.Repeat("v4lue", 201)), 400},
		"a NUL":            {good("NUL", "v4lue\x00"), 400},
		"not UTF-8":        {good("BYTES", "v4lue\xff"), 400},
		"too many":         {good(many...), 400},
		"without revision": {s.set("poll", 0, "KEY", "v4lue"), 400},
	} {
		t.Run(name, func(t *testing.T) {
			s.T = t
			s.call("PUT", "/poll/secrets", c.set, c.status)
			s.has("KEY=v4lue")
			if a := s.status("poll"); a.SecretsRevision != 1 {
				t.Errorf("%+v", a)
			}
		})
	}
	s.T = t
	s.call("PUT", "/poll/secrets", "{", 400)
	s.call("PUT", "/poll/secrets", `{"revision":2}`, 400)
	s.has("KEY=v4lue")
	s.call("PUT", "/Bad_Name/secrets", s.set("Bad_Name", 1), 400)
	s.noValues(s.log.String())
}

func TestSecretsBeforeTheFirstDeploy(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/fresh/secrets", s.set("fresh", 7, "KEY", "v4lue"), 200)
	if a := s.status("fresh"); a.State != "new" || a.SecretsRevision != 7 || a.Last != 0 {
		t.Errorf("%+v", a)
	}
	// Also after a restart of the worker.
	w, err := New(t.Context(), s.w.cfg, s.w.log)
	if err != nil {
		t.Fatal(err)
	}
	if values, err := w.secretValues("fresh"); err != nil || values["KEY"] != "v4lue" {
		t.Error(values, err)
	}
	// The first deploy tells whose it is, and counts for them from then on.
	if e, _, err := w.accept(t.Context(), "fresh", 1, Asked{Owner: 7}); err != nil || w.get(e).Owner != 7 {
		t.Errorf("%+v, %v", w.apps["fresh"].app, err)
	}
	e := w.apps["fresh"] // told before the first deploy, which doesn't say
	e.app.Last, e.deploy = 0, nil
	if _, _, err := w.accept(t.Context(), "fresh", 2, Asked{}); err != nil || w.get(e).Owner != 7 {
		t.Errorf("%+v, %v", e.app, err)
	}
	if e, _, err := w.accept(t.Context(), "poll", 3, Asked{Owner: 7}); err != nil || w.get(e).Owner != 0 {
		t.Errorf("%+v, %v: one that runs moves with its new version", w.apps["poll"].app, err)
	}
	// It takes room like any other.
	w.memory = 0
	if _, err := w.SetSecrets(t.Context(), "another", s.set("another", 1, "KEY", "v4lue")); err == nil || !strings.Contains(err.Error(), "full") {
		t.Error(err)
	}
}

func TestWithoutTheKey(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 200)
	next := s.set("poll", 2, "KEY", "v4lue2")
	n := s.started()
	os.Rename(s.w.cfg.SecretKeys, s.w.cfg.SecretKeys+"-away")

	// What runs stays, whatever is asked for.
	if _, err := s.w.Rollback(t.Context(), "poll", 2); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Error(err)
	}
	if err := s.w.Start(t.Context(), "poll"); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Error(err)
	}
	s.w.Recover(t.Context())
	s.w.settleAll(t.Context())
	s.has("KEY=v4lue")
	s.call("PUT", "/poll/secrets", next, 412)
	s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 2}, 412)
	if s.started() != n || s.docker.running != "one" {
		t.Errorf("%q runs", s.docker.running)
	}

	// Nor is it stopped to move to its owner's group: it couldn't be started there.
	stops := s.docker.called("/stop")
	if err := s.w.SetLimits(t.Context(), "poll", Asked{Owner: 7}); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Error(err)
	}
	if s.docker.called("/stop") != stops {
		t.Error("it was stopped without its key")
	}
	// Nor to run on a new runtime.
	runtime := s.w.cfg.RuntimeVersion
	s.w.cfg.RuntimeVersion = "new"
	s.w.settleAll(t.Context())
	if s.docker.called("/stop") != stops {
		t.Error("it was stopped for an update without its key")
	}
	s.w.cfg.RuntimeVersion = runtime

	os.Rename(s.w.cfg.SecretKeys+"-away", s.w.cfg.SecretKeys)
	s.w.settleAll(t.Context())
	if s.docker.called("/stop") != stops+1 || s.started() != n+1 {
		t.Error("it wasn't moved when the key was back")
	}
	s.has("KEY=v4lue")
	os.Rename(s.w.cfg.SecretKeys, s.w.cfg.SecretKeys+"-away")

	// What doesn't run isn't started, and says why.
	s.docker.running = ""
	s.w.settleAll(t.Context())
	if s.docker.running != "" || !strings.Contains(s.log.String(), "no key") {
		t.Errorf("%q runs. Log: %s", s.docker.running, s.log)
	}
	if a := s.status("poll"); !strings.Contains(a.SecretsError, s.id) {
		t.Errorf("%+v", a)
	}
	// One without secrets needs no key.
	os.Remove(s.w.sealedFile("poll"))
	s.w.settleAll(t.Context())
	if s.docker.running != "one" {
		t.Error("an app without secrets isn't started")
	}
}

// The worker died after it had the set and before the app did.
func TestInterruptedChangeOfSecrets(t *testing.T) {
	for name, left := range map[string][]string{"changed": {"KEY", "new v4lue", "LANG", "v4lue"}, "removed": {"KEY", "v4lue"}, "all removed": {}} {
		t.Run(name, func(t *testing.T) {
			s := newSecretsTest(t)
			s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue", "LANG", "v4lue"), 200)
			n := s.started()
			s.w.Recover(t.Context())
			if s.started() != n {
				t.Error("restarted for nothing")
			}
			if err := files.WriteJSON(s.w.sealedFile("poll"), s.set("poll", 2, left...)); err != nil {
				t.Fatal(err)
			}
			// The key comes later.
			os.Rename(s.w.cfg.SecretKeys, s.w.cfg.SecretKeys+"-away")
			s.w.Recover(t.Context())
			s.w.settleAll(t.Context())
			os.Rename(s.w.cfg.SecretKeys+"-away", s.w.cfg.SecretKeys)
			s.w.settleAll(t.Context())
			var want []string
			for i := 0; i < len(left); i += 2 {
				want = append(want, left[i]+"="+left[i+1])
			}
			s.has(want...)
			n = s.started()
			s.w.settleAll(t.Context())
			if s.started() != n {
				t.Error("restarted again")
			}
		})
	}
}

// Docker doesn't stop the app, which goes on with a key that was replaced.
func TestSecretsReachTheAppInTheEnd(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "leaked v4lue"), 200)
	s.docker.set("/stop")
	if a := s.call("PUT", "/poll/secrets", s.set("poll", 2, "KEY", "v4lue"), 200); a.Started || a.Error == "" {
		t.Errorf("%+v", a)
	}
	s.w.settleAll(t.Context())
	s.docker.set("")
	s.w.settleAll(t.Context())
	s.has("KEY=v4lue")
}

// The same, with the order from before secrets were sealed.
func TestPlainSecretsReachTheAppInTheEnd(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets/KEY", "leaked v4lue", 200)
	s.docker.set("/stop")
	s.call("PUT", "/poll/secrets/KEY", "v4lue", 500)
	s.docker.set("")
	s.w.settleAll(t.Context())
	s.has("KEY=v4lue")
}

// The worker died in the middle of a change, and Docker doesn't answer when it
// is back.
func TestInterruptedChangeAndNoDocker(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "leaked v4lue"), 200)
	if err := files.WriteJSON(s.w.sealedFile("poll"), s.set("poll", 2, "KEY", "v4lue")); err != nil {
		t.Fatal(err)
	}
	w, err := New(t.Context(), s.w.cfg, s.w.log)
	if err != nil {
		t.Fatal(err)
	}
	s.docker.set("GET /containers/")
	w.Recover(t.Context())
	s.has("KEY=leaked v4lue")
	s.docker.set("")
	w.settleAll(t.Context())
	s.has("KEY=v4lue")
}

func TestRepeatedSetTellsHowTheAppIs(t *testing.T) {
	s := newSecretsTest(t)
	set := s.set("poll", 1, "KEY", "v4lue")
	s.dead.Store(true)
	s.docker.up = false
	for range 2 {
		if a := s.call("PUT", "/poll/secrets", set, 200); a.Started || !strings.Contains(a.Error, "exited") {
			t.Errorf("%+v", a)
		}
	}
	if s.started() != 1 {
		t.Errorf("started %d times", s.started())
	}
}

// Nothing of the new version has happened yet.
func TestInterruptedDeployWithoutTheKey(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 200)
	e, _ := s.w.entry("poll")
	if err := s.w.update(e, func(a *App) { a.Pending = &Pending{Version: 2} }); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(s.w.cfg.SecretKeys)
	s.w.Recover(t.Context())
	if a := s.w.get(e); s.docker.running != "one" || a.Pending != nil {
		t.Errorf("%q runs, %+v", s.docker.running, a)
	}
}

// The VM's file is only a copy.
func TestDamagedCopyIsReplaced(t *testing.T) {
	for name, damage := range map[string]func(s *secretsTest) string{
		"half a file": func(*secretsTest) string { return "{" },
		"empty":       func(*secretsTest) string { return "" },
		"null":        func(*secretsTest) string { return "null" },
		"not base64": func(s *secretsTest) string {
			return `{"revision":5,"secrets":{"KEY":{"key":"` + s.id + `","sealed":"%"}}}`
		},
		"doesn't open": func(s *secretsTest) string {
			set := s.set("poll", 5, "KEY", "v4lue")
			set.Secrets["KEY"].Sealed[1138] ^= 1
			b, _ := json.Marshal(set)
			return string(b)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSecretsTest(t)
			s.call("PUT", "/poll/secrets", s.set("poll", 5, "KEY", "v4lue"), 200)
			spoil := func() { os.WriteFile(s.w.sealedFile("poll"), []byte(damage(s)), 0o600) }
			spoil()
			if a := s.status("poll"); a.SecretsError == "" || a.SecretsRevision != 0 {
				t.Errorf("%+v", a)
			}
			if err := s.w.Start(t.Context(), "poll"); err == nil {
				t.Error("started without its secrets")
			}
			s.call("PUT", "/poll/secrets", s.set("poll", 5, "KEY", "v4lue"), 200)
			if a := s.status("poll"); a.SecretsError != "" || a.SecretsRevision != 5 {
				t.Errorf("%+v", a)
			}

			// Before the publisher has shown that it has them all, the plaintext
			// is what counts.
			spoil()
			os.WriteFile(s.w.plainFile("poll"), []byte(`{"OTHER":"v4lue"}`), 0o600)
			if a := s.status("poll"); a.SecretsRevision != 0 || a.SecretsError != "" || !a.SecretsPlaintext || !slices.Equal(a.Secrets, []string{"OTHER"}) {
				t.Errorf("%+v", a)
			}
			s.call("PUT", "/poll/secrets", s.set("poll", 6, "KEY", "v4lue"), 409)
			a := s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 6}, 200)
			if got, err := sealed.Unseal(s.key, "poll", "OTHER", a.Secrets["OTHER"].Sealed); err != nil || string(got) != "v4lue" || a.Revision != 6 {
				t.Errorf("%q %v %d", got, err, a.Revision)
			}
			// One with all of them loses none, and may have a newer value.
			spoil()
			s.call("PUT", "/poll/secrets", s.set("poll", 7, "OTHER", "new v4lue"), 200)
			s.has("OTHER=new v4lue")
			if s.exists(s.w.plainFile("poll")) {
				t.Error("the plaintext is still there")
			}
			s.noValues(s.log.String())
		})
	}
}

func TestDamagedPlaintextIsSaid(t *testing.T) {
	s := newSecretsTest(t)
	os.WriteFile(s.w.plainFile("poll"), []byte("{"), 0o600)
	if a := s.status("poll"); a.SecretsError == "" {
		t.Errorf("%+v", a)
	}
	// Nobody can tell what would be lost.
	for _, a := range []struct {
		Error string
	}{
		{s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 409).Error},
		{s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 1}, 409).Error},
	} {
		if !strings.Contains(a.Error, "operator") {
			t.Error(a.Error)
		}
	}
}

func TestPlaintextThatStaysIsSaid(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets/KEY", "v4lue", 200)
	set := s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 5}, 200)
	// Something that can't be removed.
	os.Remove(s.w.plainFile("poll"))
	os.MkdirAll(filepath.Join(s.w.plainFile("poll"), "x"), 0o700)
	next := s.set("poll", 6, "KEY", "new v4lue")
	s.call("PUT", "/poll/secrets", next, 500)
	// It is kept all the same, and the app gets it.
	s.w.settleAll(t.Context())
	s.has("KEY=new v4lue")
	if a := s.status("poll"); a.SecretsRevision != 6 || !a.SecretsPlaintext || set.Revision != 5 {
		t.Errorf("%+v", a)
	}
	os.RemoveAll(filepath.Join(s.w.plainFile("poll"), "x"))
	s.call("PUT", "/poll/secrets", next, 200)
	if a := s.status("poll"); a.SecretsPlaintext {
		t.Errorf("%+v", a)
	}
}

// The key went away after the adoption, before the publisher sent the set back.
func TestAdoptedForAKeyThatIsGone(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets/KEY", "v4lue", 200)
	s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 5}, 200)
	os.Remove(filepath.Join(s.w.cfg.SecretKeys, "current"))
	key, id := s.addKey("next")
	s.call("POST", "/poll/secrets/seal", m{"key": id, "revision": 5}, 409)
	a := s.call("POST", "/poll/secrets/seal", m{"key": id, "revision": 6}, 200)
	if got, err := sealed.Unseal(key, "poll", "KEY", a.Secrets["KEY"].Sealed); err != nil || string(got) != "v4lue" || a.Revision != 6 {
		t.Errorf("%q %v %d", got, err, a.Revision)
	}
	// Not from a plaintext that is something else.
	s.addKey("third")
	os.Remove(filepath.Join(s.w.cfg.SecretKeys, "next"))
	os.WriteFile(s.w.plainFile("poll"), []byte(`{"OTHER":"v4lue"}`), 0o600)
	keys, _ := s.w.secretKeys()
	for id := range keys {
		s.call("POST", "/poll/secrets/seal", m{"key": id, "revision": 7}, 412)
	}
}

// The answer with the adopted secrets got lost, and the publisher goes on
// without them.
func TestAdoptedSecretsNobodyGotAreKept(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets/KEY", "v4lue", 200)
	s.call("PUT", "/poll/secrets/OLD", "v4lue 2", 200)
	s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 5}, 200)
	if a := s.status("poll"); a.SecretsRevision != 5 || !a.SecretsPlaintext {
		t.Errorf("%+v", a)
	}
	s.call("PUT", "/poll/secrets", s.set("poll", 6, "NEW", "v4lue"), 409)
	s.call("PUT", "/poll/secrets", s.set("poll", 6, "NEW", "v4lue", "KEY", "v4lue"), 409)
	s.has("KEY=v4lue", "OLD=v4lue 2")
	if a := s.status("poll"); a.SecretsRevision != 5 || !s.exists(s.w.plainFile("poll")) {
		t.Errorf("%+v", a)
	}
	// Also if the plaintext got damaged meanwhile.
	os.WriteFile(s.w.plainFile("poll"), []byte("{"), 0o600)
	s.call("PUT", "/poll/secrets", s.set("poll", 6, "NEW", "v4lue"), 409)
	// One that has them all, and more.
	s.call("PUT", "/poll/secrets", s.set("poll", 6, "NEW", "v4lue", "KEY", "v4lue", "OLD", "v4lue 2"), 200)
	if a := s.status("poll"); a.SecretsPlaintext || s.exists(s.w.plainFile("poll")) {
		t.Errorf("%+v", a)
	}
	s.call("PUT", "/poll/secrets", s.set("poll", 7, "NEW", "v4lue"), 200)
	s.has("NEW=v4lue")
}

// New secrets don't start an app that is down on purpose.
func TestSecretsOfAnAppThatIsDown(t *testing.T) {
	s := newSecretsTest(t)
	e, _ := s.w.entry("poll")
	if err := s.w.update(e, func(a *App) { a.Stopped, a.Crashed = true, true }); err != nil {
		t.Fatal(err)
	}
	if a := s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 200); !a.Started || s.started() != 0 {
		t.Errorf("%+v, started %d times", a, s.started())
	}
	if a := s.status("poll"); a.State != "stopped" {
		t.Errorf("%+v", a)
	}
}

func TestLargestSet(t *testing.T) {
	s := newSecretsTest(t)
	s.w.cfg.MaxSecret = 32 << 10
	var pairs []string
	for i := range sealed.Max {
		pairs = append(pairs, fmt.Sprintf("K%063d", i), strings.Repeat("v4lue678", 4<<10))
	}
	s.call("PUT", "/poll/secrets", s.set("poll", 1, pairs...), 200)
}

func TestHalfWrittenFilesAreRemoved(t *testing.T) {
	s := newSecretsTest(t)
	half := filepath.Join(s.w.appDir("poll"), ".tmp-1")
	os.WriteFile(half, []byte("v4lue"), 0o600)
	if _, err := New(t.Context(), s.w.cfg, s.w.log); err != nil {
		t.Fatal(err)
	}
	if s.exists(half) || !s.exists(filepath.Join(s.w.appDir("poll"), "app.json")) {
		t.Error("not only the half-written file is gone")
	}
}

func TestAppThatDoesNotStartWithItsSecrets(t *testing.T) {
	s := newSecretsTest(t)
	s.docker.set("/containers/create")
	if a := s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 200); a.Started || a.Error == "" || a.Revision != 1 {
		t.Errorf("%+v", a)
	}
	s.docker.set("")
	s.w.settleAll(t.Context())
	s.has("KEY=v4lue")
}

func TestPlaintextIsAdopted(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets/KEY", "v4lue", 200)
	s.call("PUT", "/poll/secrets/OLD", "v4lue 2", 200)
	s.call("PUT", "/poll/secrets/BYTES", "v4lue\xff", 400)
	s.has("KEY=v4lue", "OLD=v4lue 2")
	n := s.started()

	// A set that knows nothing of them would lose them.
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "NEW", "v4lue"), 409)

	s.call("POST", "/nobody/secrets/seal", m{"key": s.id, "revision": 1}, 404)
	s.call("POST", "/poll/secrets/seal", m{"key": "0123456789abcdef", "revision": 1}, 412)
	s.call("POST", "/poll/secrets/seal", m{"key": s.id}, 400)
	a := s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 5}, 200)
	if a.Revision != 5 || len(a.Secrets) != 2 {
		t.Fatalf("%+v", a)
	}
	for name, want := range map[string]string{"KEY": "v4lue", "OLD": "v4lue 2"} {
		if got, err := sealed.Unseal(s.key, "poll", name, a.Secrets[name].Sealed); err != nil || string(got) != want || a.Secrets[name].Key != s.id {
			t.Errorf("%s is %q, %v", name, got, err)
		}
	}
	if !s.exists(s.w.plainFile("poll")) {
		t.Error("the plaintext is gone, and maybe nobody got the answer")
	}
	// The answer got lost: the same comes again.
	again := s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 6}, 200)
	adopted := &sealed.Set{Revision: again.Revision, Secrets: again.Secrets}
	if !adopted.Equal(&sealed.Set{Revision: a.Revision, Secrets: a.Secrets}) {
		t.Error("the second answer is another")
	}
	s.call("PUT", "/poll/secrets", adopted, 200)
	if s.started() != n {
		t.Error("the app was restarted")
	}
	if s.exists(s.w.plainFile("poll")) {
		t.Error("the plaintext is still there, although the publisher has everything")
	}
	s.call("PUT", "/poll/secrets", s.set("poll", 6, "KEY", "v4lue"), 200)
	s.has("KEY=v4lue")
	s.noValues(s.log.String())
}

func TestSealWithNothingToSeal(t *testing.T) {
	s := newSecretsTest(t)
	if a := s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 1}, 200); a.Revision != 0 || a.Secrets == nil || len(a.Secrets) != 0 {
		t.Errorf("%+v", a)
	}
	if s.exists(s.w.sealedFile("poll")) {
		t.Error("it was kept")
	}
	s.call("PUT", "/poll/secrets", s.set("poll", 3), 200)
	if a := s.call("POST", "/poll/secrets/seal", m{"key": s.id, "revision": 1}, 200); a.Revision != 3 {
		t.Errorf("%+v", a)
	}
}

func TestSealForAnotherKey(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue", "OTHER", "v4lue 2"), 200)
	n := s.started()
	key, id := s.addKey("next")
	s.call("POST", "/poll/secrets/seal", m{"key": id, "revision": 1}, 409)
	a := s.call("POST", "/poll/secrets/seal", m{"key": id, "revision": 2}, 200)
	// One that was changed meanwhile, with a publisher that has the old key.
	mixed := &sealed.Set{Revision: 3, Secrets: map[string]sealed.Secret{"KEY": a.Secrets["KEY"], "OTHER": s.set("poll", 3, "OTHER", "v4lue 2").Secrets["OTHER"]}}
	s.call("PUT", "/poll/secrets", mixed, 200)
	b := s.call("POST", "/poll/secrets/seal", m{"key": id, "revision": 4}, 200)
	if !bytes.Equal(b.Secrets["KEY"].Sealed, a.Secrets["KEY"].Sealed) || b.Secrets["OTHER"].Key != id {
		t.Error("the wrong ones were sealed again")
	}
	a = b
	if got, err := sealed.Unseal(key, "poll", "KEY", a.Secrets["KEY"].Sealed); err != nil || string(got) != "v4lue" || a.Revision != 4 {
		t.Errorf("%q %v %d", got, err, a.Revision)
	}
	os.Remove(filepath.Join(s.w.cfg.SecretKeys, "current"))
	s.call("PUT", "/poll/secrets", &sealed.Set{Revision: a.Revision, Secrets: a.Secrets}, 200)
	if s.started() != n {
		t.Error("the app was restarted")
	}
	if err := s.w.Start(t.Context(), "poll"); err != nil && !strings.Contains(err.Error(), "caddy") && !strings.Contains(err.Error(), "none") {
		t.Error(err)
	}
	s.has("KEY=v4lue", "OTHER=v4lue 2")
}

func TestDeletedAppLosesItsSecrets(t *testing.T) {
	s := newSecretsTest(t)
	s.call("PUT", "/poll/secrets", s.set("poll", 1, "KEY", "v4lue"), 200)
	plant := func(dir string) {
		for _, f := range []string{"secrets.json", "sealed.json", ".tmp-1"} {
			os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o600)
		}
	}
	check := func(dir string) {
		t.Helper()
		var left []string
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			left = append(left, e.Name())
		}
		if !slices.Equal(left, []string{"app.json", "data", "events.json"}) {
			t.Errorf("left: %v", left)
		}
	}
	plant(s.w.appDir("poll"))
	s.w.Delete(t.Context(), "poll") // fails at the end: there is no Caddy here
	trash, _ := filepath.Glob(filepath.Join(s.w.cfg.AppData, "trash", "poll-*"))
	if len(trash) != 1 {
		t.Fatal(trash)
	}
	check(trash[0])
	// One that the worker died in the middle of deleting.
	plant(trash[0])
	s.w.cfg.TrashFor.Duration = time.Hour
	s.w.emptyTrash()
	check(trash[0])
	if note, _ := os.ReadFile(filepath.Join(trash[0], "data", "note")); string(note) != "precious" {
		t.Error("the data is gone")
	}
}
