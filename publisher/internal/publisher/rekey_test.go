package publisher

import (
	"crypto/hpke"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// nextKey gives the worker a second key, and the publisher its public half.
func (e *env) nextKey() (old, next string) {
	e.t.Helper()
	old = e.p.sealer.id
	key := e.otherKey()
	e.start()
	next = e.p.sealer.id
	e.worker.Lock()
	e.worker.keys = maps.Clone(e.worker.keys)
	e.worker.keys[next] = key
	e.worker.Unlock()
	if err := e.p.sendSecrets(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	return old, next
}

func (e *env) drop(key string) (back func()) {
	e.worker.Lock()
	defer e.worker.Unlock()
	was := e.worker.keys
	e.worker.keys = maps.Clone(was)
	delete(e.worker.keys, key)
	return func() { e.worker.Lock(); defer e.worker.Unlock(); e.worker.keys = was }
}

// keysOf are the keys that an app's set needs, in the database and in the worker.
func (e *env) keysOf(app string) (here, there []string) {
	e.t.Helper()
	of := func(set *secretSet) (keys []string) {
		if set == nil {
			return nil
		}
		for _, s := range set.Secrets {
			keys = append(keys, s.Key)
		}
		slices.Sort(keys)
		return slices.Compact(keys)
	}
	ours, err := e.p.secretsOf(e.t.Context(), app)
	if err != nil {
		e.t.Fatal(err)
	}
	e.worker.Lock()
	defer e.worker.Unlock()
	if a := e.worker.apps[app]; a != nil {
		there = of(a.sealed)
	}
	return of(ours), there
}

func (e *env) sealedFor(app, key string) {
	e.t.Helper()
	here, there := e.keysOf(app)
	if want := []string{key}; !slices.Equal(here, want) || !slices.Equal(there, want) {
		e.t.Fatalf("%s: here %s, there %s, want %s", app, here, there, key)
	}
}

// rows is how many values the database has for a key.
func (e *env) rows(key string) (n int) {
	e.t.Helper()
	if err := e.p.db.QueryRow(`SELECT count(*) FROM secrets WHERE key = $1`, key).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) says(command string, want ...string) string {
	e.t.Helper()
	got := e.admin("POST", command)
	for _, w := range want {
		if !strings.Contains(got, w) {
			e.t.Fatalf("%s: %s\nlacks: %s", command, got, w)
		}
	}
	return got
}

// mayNotRetire is for a retirement that must delete nothing.
func (e *env) mayNotRetire(key string, want ...string) {
	e.t.Helper()
	n := e.rows(key)
	e.says("/secrets-retire/"+key, append(want, "nothing was deleted")...)
	if got := e.rows(key); got != n {
		e.t.Fatalf("%d rows, not %d", got, n)
	}
}

func TestReplacingTheKey(t *testing.T) {
	e, log := setupSealed(t)
	for _, app := range []string{"none", "todo"} {
		e.publish(anna, app)
	}
	const value = "s3cret-value-9"
	e.mustSet("todo", "KEY", value, runsWithIt)
	e.mustSet("todo", "OTHER", "x", runsWithIt)
	// Never deployed, so the worker hasn't heard of them.
	for _, app := range []string{"bare", "early"} {
		e.must(anna, "create_app", args{"name": app})
	}
	e.mustSet("early", "KEY", "1", saved)
	n := e.restarts("todo")

	old, next := e.nextKey()
	e.mayNotRetire(old, "early: ", "todo: ")
	want := fmt.Sprintf(`bare: nothing to do: it has no secrets
early: 1 secrets are sealed for the new key now. The app server got them first, as it had none
none: nothing to do: it has no secrets
todo: 2 secrets are sealed for the new key now
nothing needs the key %s any more: secrets-retire %[1]s deletes what is still sealed for it
done`, old)
	if got := e.admin("POST", "/secrets-rekey"); got != want {
		t.Fatal(got)
	}
	e.both("todo", "3 map[KEY:"+value+" OTHER:x]")
	e.both("early", "2 map[KEY:1]")
	for _, app := range []string{"early", "todo"} {
		e.sealedFor(app, next)
	}
	if e.rows(old) != 3 || e.restarts("todo") != n {
		t.Fatal("rows:", e.rows(old), "restarts:", e.restarts("todo")-n)
	}
	var detail string
	if err := e.p.db.QueryRow(`SELECT detail FROM audit WHERE app = 'todo' AND event = 'secrets.resealed'`).Scan(&detail); err != nil || detail != "2 secrets, revision 3, key "+next {
		t.Error(detail, err)
	}
	// Again changes nothing.
	e.says("/secrets-rekey", "early: nothing to do: ", "todo: nothing to do: ")
	e.both("todo", "3 map[KEY:"+value+" OTHER:x]")

	if got := e.admin("POST", "/secrets-retire/"+old); !strings.HasPrefix(got, "deleted 3 sealed values.") {
		t.Fatal(got)
	}
	if e.rows(old) != 0 || e.rows(next) != 3 {
		t.Fatal(e.rows(old), e.rows(next))
	}
	e.says("/secrets-retire/"+old, "deleted 0 sealed values.") // the answer may have been lost
	e.drop(old)
	e.says("/secrets-retire/"+old, "deleted 0 sealed values.")
	e.both("todo", "3 map[KEY:"+value+" OTHER:x]")
	e.both("early", "2 map[KEY:1]")
	e.must(anna, "deploy", args{"app": "early", "upload_id": e.upload(anna, "early", "Dockerfile", "needs KEY")})
	e.mustSet("todo", "OTHER", "y", runsWithIt)
	e.both("todo", "4 map[KEY:"+value+" OTHER:y]")
	e.traces(log, value)
}

// The worker sealed them, and the publisher never heard of it. That must neither
// keep the creator waiting nor cost a value, and needs no old key to be settled.
func TestALostAnswerWhileTheKeyIsReplaced(t *testing.T) {
	lost := func(t *testing.T) (e *env, old, next string) {
		e, _ = setupSealed(t)
		e.publish(anna, "todo")
		e.mustSet("todo", "A", "1", runsWithIt)
		e.mustSet("todo", "B", "2", runsWithIt)
		old, next = e.nextKey()
		e.worker.loseSeal = true
		e.says("/secrets-rekey", "todo: nothing done: ", "the key "+old+" can't be retired yet", "\ndone")
		here, there := e.keysOf("todo")
		if here[0] != old || there[0] != next {
			t.Fatal(here, there)
		}
		e.mayNotRetire(old, "todo: ")
		if err := e.p.sendSecrets(t.Context()); err != nil || e.p.secretsDiffer.Load() != 0 {
			t.Fatal(err, e.p.secretsDiffer.Load())
		}
		if text := e.must(anna, "list_apps", nil); strings.Contains(text, "Only the operator") {
			t.Error(text)
		}
		return e, old, next
	}
	t.Run("repeated", func(t *testing.T) {
		e, old, next := lost(t)
		e.drop(old)
		e.says("/secrets-rekey", "todo: 2 secrets are sealed for the new key now")
		e.both("todo", "3 map[A:1 B:2]")
		e.sealedFor("todo", next)
		e.says("/secrets-retire/"+old, "deleted 2 sealed values.")
	})
	t.Run("a change first", func(t *testing.T) {
		e, old, next := lost(t)
		e.mustSet("todo", "A", "new", runsWithIt)
		e.both("todo", "4 map[A:new B:2]")
		e.says("/secrets-rekey", "todo: 2 secrets are sealed for the new key now")
		e.both("todo", "5 map[A:new B:2]")
		e.sealedFor("todo", next)
		e.says("/secrets-retire/"+old, "deleted 1 sealed values.")
	})
	t.Run("a change while the worker is away", func(t *testing.T) {
		e, old, next := lost(t)
		e.isDown(true)
		e.mustSet("todo", "A", "new", saved)
		e.isDown(false)
		e.says("/secrets-rekey", "todo: 2 secrets are sealed for the new key now")
		e.both("todo", "5 map[A:new B:2]")
		e.sealedFor("todo", next)
		e.says("/secrets-retire/"+old, "deleted 1 sealed values.")
	})
	t.Run("secrets-adopt leaves it alone", func(t *testing.T) {
		e, _, _ := lost(t)
		e.says("/secrets-adopt", "todo: nothing done: its secrets are sealed for another key")
	})
	t.Run("then a third key", func(t *testing.T) {
		e, old, next := lost(t)
		_, third := e.nextKey()
		e.says("/secrets-rekey", "todo: 2 secrets are sealed for the new key now")
		e.both("todo", "4 map[A:1 B:2]")
		e.sealedFor("todo", third)
		e.says("/secrets-retire/"+old, "deleted 2 sealed values.")
		e.says("/secrets-retire/"+next, "deleted 0 sealed values.")
	})
}

// It is saved nowhere, or only here, when it is cut short.
func TestReplacingTheKeyIsCutShort(t *testing.T) {
	e, _ := setupSealed(t)
	for _, app := range []string{"one", "two"} {
		e.publish(anna, app)
		e.mustSet(app, "KEY", app, runsWithIt)
	}
	old, next := e.nextKey()
	n := e.restarts("one") + e.restarts("two")
	e.exec(`CREATE FUNCTION no() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'cut short'; END $$`)
	e.exec(`CREATE TRIGGER no BEFORE INSERT ON secrets FOR EACH ROW WHEN (NEW.app = 'two') EXECUTE FUNCTION no()`)
	e.says("/secrets-rekey", "one: 1 secrets are sealed", "two: nothing done: ")
	e.sealedFor("one", next)
	e.mayNotRetire(old, "two: ")
	e.exec(`DROP TRIGGER no ON secrets`)
	e.says("/secrets-rekey", "one: nothing to do: ", "two: 1 secrets are sealed")
	e.both("one", "2 map[KEY:one]")
	e.both("two", "2 map[KEY:two]")

	// The order never gets there.
	_, third := e.nextKey()
	e.worker.refuseBy = map[string]int{"POST secrets": 500}
	e.says("/secrets-rekey", "one: nothing done: not today", "two: nothing done: not today")
	e.worker.refuseBy = nil
	if err := e.p.sendSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.both("one", "3 map[KEY:one]")
	e.says("/secrets-rekey", "one: 1 secrets are sealed", "two: 1 secrets are sealed")
	e.sealedFor("one", third)
	e.sealedFor("two", third)
	if e.restarts("one")+e.restarts("two") != n {
		t.Error("restarted")
	}
}

func TestAChangeWhileTheKeyIsReplaced(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", runsWithIt)
	old, next := e.nextKey()
	e.worker.before = func(r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/secrets/seal") {
			if status, text := e.set("todo", "KEY", "2"); status == 200 || !strings.Contains(text, "nother change to todo is under way") {
				t.Error(status, text)
			}
			if got := e.admin("POST", "/secrets-rekey"); got != "this or another command for secrets runs already" {
				t.Error(got)
			}
			if got := e.admin("POST", "/secrets-retire/"+old); got != "nothing was deleted: this or another command for secrets runs already" {
				t.Error(got)
			}
		}
	}
	e.says("/secrets-rekey", "todo: 1 secrets are sealed")
	e.worker.before = nil
	e.mustSet("todo", "KEY", "2", runsWithIt)
	e.both("todo", "3 map[KEY:2]")
	e.sealedFor("todo", next)
	if e.rows(old) != 0 {
		t.Error("the change left the old value")
	}
}

// One copy still has the old public key.
func TestACopyWithTheOldKey(t *testing.T) {
	first, _ := setupSealed(t)
	first.publish(anna, "todo")
	first.mustSet("todo", "A", "1", runsWithIt)
	first.mustSet("todo", "B", "2", runsWithIt)
	second := *first
	key := second.otherKey()
	second.p, second.url, _ = second.another()
	old, next := first.p.sealer.id, second.p.sealer.id
	first.worker.keys = map[string]hpke.PrivateKey{old: first.worker.keys[old], next: key}

	second.says("/secrets-rekey", "todo: 2 secrets are sealed")
	first.mustSet("todo", "A", "3", runsWithIt)
	second.mayNotRetire(old, "todo: ")
	second.says("/secrets-rekey", "todo: 2 secrets are sealed")
	second.both("todo", "5 map[A:3 B:2]")
	second.sealedFor("todo", next)
	second.says("/secrets-retire/"+old, "deleted 2 sealed values.")

	// From now on nothing more is sealed for it.
	first.unchanged(first.set("todo", "A", "4"))
	first.isDown(true)
	first.p.sendSecrets(t.Context())
	first.unchanged(first.set("todo", "A", "4"))
	first.isDown(false)
	first.publish(anna, "plain")
	first.plain("plain", map[string]string{"KEY": "1"})
	first.unchanged(first.set("plain", "B", "2"))
	for _, command := range []string{"/secrets-rekey", "/secrets-adopt", "/secrets-retire/" + next} {
		first.says(command, "the key in SECRETS_PUBLIC_KEY, "+old+", was retired")
	}
	if second.there("plain") != "plaintext map[KEY:1]" || second.rows(old) != 0 {
		t.Fatal(second.there("plain"), second.rows(old))
	}
	second.both("todo", "5 map[A:3 B:2]")
	second.mustSet("plain", "B", "2", runsWithIt)
	second.sealedFor("plain", next)
}

func TestReplacingTheKeyNeedsTheWorkerAndItsKeys(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", runsWithIt)
	e.must(anna, "create_app", args{"name": "early"})
	e.mustSet("early", "KEY", "2", saved)
	old, next := e.nextKey()
	same := func() {
		t.Helper()
		if here, _ := e.keysOf("todo"); here[0] != old || e.here("todo") != "1 map[KEY:1]" {
			t.Fatal(here, e.here("todo"))
		}
	}
	e.isDown(true)
	e.says("/secrets-rekey", "nothing was done for any app: the worker doesn't answer")
	e.mayNotRetire(old, "the worker doesn't answer")
	e.isDown(false)
	same()

	back := e.drop(next)
	e.says("/secrets-rekey", "nothing was done for any app: the worker doesn't hold the private key for SECRETS_PUBLIC_KEY, which is "+next)
	e.mayNotRetire(old, "doesn't hold the private key")
	same()
	back()

	back = e.drop(old)
	e.says("/secrets-rekey", "early: nothing done: the app server doesn't hold the key that its secrets are sealed for: "+old, "todo: nothing done: the app server doesn't hold the key")
	back()
	same()
	if e.there("early") != "unknown" {
		t.Error("made for nothing")
	}

	// No room for an app that the worker doesn't know.
	e.refusePuts(507)
	e.says("/secrets-rekey", "early: nothing done: not today", "todo: 1 secrets are sealed", "early: its newest secrets in the database are sealed for it")
	e.refusePuts(0)
	e.mayNotRetire(old, "early: ")
	e.says("/secrets-rekey", "early: 1 secrets are sealed")
	e.says("/secrets-retire/"+old, "deleted 2 sealed values.")
}

// All of these are for secrets-adopt, or arrive by themselves.
func TestReplacingTheKeyOfAnAppThatIsntSettled(t *testing.T) {
	e, _ := setupSealed(t)
	for _, app := range []string{"ahead", "behind", "plain"} {
		e.publish(anna, app)
	}
	e.mustSet("ahead", "KEY", "1", runsWithIt)
	backup, err := e.p.secretsOf(t.Context(), "ahead")
	if err != nil {
		t.Fatal(err)
	}
	e.mustSet("ahead", "KEY", "2", runsWithIt)
	e.restore("ahead", backup)
	e.mustSet("behind", "KEY", "1", runsWithIt)
	e.plain("plain", map[string]string{"KEY": "p"})
	old, next := e.nextKey()
	e.isDown(true)
	e.mustSet("behind", "B", "2", saved)
	e.isDown(false)

	adopt := "nothing done: the app server has secrets that aren't in the database, or newer ones. Run secrets-adopt, and then this again"
	e.says("/secrets-rekey", "ahead: "+adopt, "behind: 2 secrets are sealed for the new key now. The app server got them first, as it had older ones", "plain: "+adopt)
	e.both("behind", "3 map[B:2 KEY:1]")
	if here, there := e.here("ahead"), e.there("ahead"); here != "1 map[KEY:1]" || there != "2 map[KEY:2]" {
		t.Fatal(here, there)
	}
	e.mayNotRetire(old, "ahead: ", "plain: ")
	e.says("/secrets-adopt", "ahead: took 1", "plain: took 1")
	e.says("/secrets-rekey", "ahead: nothing to do", "plain: nothing to do")
	e.both("ahead", "3 map[KEY:2]")
	e.both("plain", "1 map[KEY:p]")
	for _, app := range []string{"ahead", "behind", "plain"} {
		e.sealedFor(app, next)
	}
	e.says("/secrets-retire/"+old, "deleted 2 sealed values.")
}

func TestFalseAnswersWhileTheKeyIsReplaced(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", runsWithIt)
	old, next := e.nextKey()
	e.mustSet("todo", "NEW", "2", runsWithIt) // its only row is for the new key
	other, err := e.p.sealer.seal("todo", "NEW", "false")
	if err != nil {
		t.Fatal(err)
	}
	for what, lie := range map[string]func(*secretSet){
		"another key":     func(s *secretSet) { s.Secrets["KEY"] = sealedSecret{old, s.Secrets["KEY"].Sealed} },
		"one less":        func(s *secretSet) { delete(s.Secrets, "KEY") },
		"one more":        func(s *secretSet) { s.Secrets["MORE"] = other },
		"too short":       func(s *secretSet) { s.Secrets["KEY"] = sealedSecret{next, []byte("x")} },
		"far ahead":       func(s *secretSet) { s.Revision += 7 },
		"behind":          func(s *secretSet) { s.Revision = 1 },
		"a changed value": func(s *secretSet) { s.Secrets["NEW"] = other },
	} {
		e.worker.lie = lie
		e.says("/secrets-rekey", "todo: nothing done: the app server gave an answer about secrets that makes no sense")
		set, err := e.p.secretsOf(t.Context(), "todo")
		if err != nil || set.Secrets["KEY"].Key != old || e.rows(old) != 1 || e.rows(next) != 1 {
			t.Fatal(what, set, err)
		}
		if here := e.here("todo"); !strings.HasSuffix(here, " map[KEY:1 NEW:2]") {
			t.Fatal(what, here)
		}
	}
	e.worker.lie = nil
	e.says("/secrets-rekey", "todo: 2 secrets are sealed")
	e.sealedFor("todo", next)
	if here := e.here("todo"); here != e.there("todo") || !strings.HasSuffix(here, " map[KEY:1 NEW:2]") {
		t.Fatal(here, e.there("todo"))
	}
}

func TestRetiringAKeyIsRefused(t *testing.T) {
	e, _ := setupSealed(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", runsWithIt)
	old, next := e.nextKey()
	e.says("/secrets-rekey", "todo: 1 secrets are sealed")
	a := e.worker.apps["todo"]

	e.mayNotRetire(next, "is the key in SECRETS_PUBLIC_KEY")
	e.mayNotRetire("0123456789abcdef", "neither the database nor the worker knows")
	e.mayNotRetire("KEY", "not the ID of a key")

	// What the worker has can't be told to be what is here.
	e.worker.old = true
	e.mayNotRetire(old, "todo: ")
	e.worker.old = false
	a.damaged = true
	e.mayNotRetire(old, "todo: the app server can't open its secrets: the copy is damaged")
	a.damaged = false
	was := a.sealed
	set, err := e.p.sealer.seal("todo", "KEY", "1")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*secretSet{{Revision: was.Revision, Secrets: map[string]sealedSecret{"KEY": set}}, {Revision: 1, Secrets: was.Secrets}, {Revision: 9, Secrets: was.Secrets}, nil} {
		a.sealed = s
		e.mayNotRetire(old, "todo: the app server has other secrets than the database")
	}
	a.sealed = was

	// Nobody can say which key these need.
	e.worker.apps["orphan"] = &fakeApp{sealed: was, secrets: map[string]string{}}
	e.mayNotRetire(old, `"orphan": `, "delete it")
	e.worker.apps["orphan"].sealed = nil
	e.says("/secrets-retire/"+old, "deleted 1 sealed values.")
	e.both("todo", "2 map[KEY:1]")

	e.cfg.SecretsPublicKey = ""
	e.start()
	e.mayNotRetire(old, "SECRETS_PUBLIC_KEY is not set")
	e.says("/secrets-rekey", "SECRETS_PUBLIC_KEY is not set")
}
