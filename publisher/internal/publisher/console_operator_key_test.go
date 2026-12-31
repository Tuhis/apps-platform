package publisher

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// operatedKey is setupSealed with olga as an operator and anna as a creator.
func operatedKey(t *testing.T) (*env, *lockedBuffer) {
	t.Helper()
	e, log := setupSealed(t)
	e.visit(olga)
	e.admin("POST", "/operator/id-olga/on")
	return e, log
}

// press sends a form that must work, and waits for the run that it starts.
func (e *env) press(path string, form url.Values) {
	e.t.Helper()
	if status, to, text := e.send(olga, path, form, nil); status != 303 || to != keyPage {
		e.t.Fatalf("%s: %d %s %s", path, status, to, plainText(text))
	}
	e.waitFor("the run", func() bool {
		s, err := e.p.lastSecretsRun(e.t.Context())
		return err == nil && (s == nil || !s.ended.IsZero())
	})
}

// refusedOn sends a form that must change nothing.
func (e *env) refusedOn(path string, form url.Values, status int, want ...string) {
	e.t.Helper()
	rows, news := e.count(`SELECT count(*) FROM secrets`), len(e.news())
	got, _, text := e.send(olga, path, form, nil)
	text = plainText(text)
	for _, w := range want {
		if got != status || !strings.Contains(text, w) {
			e.t.Fatalf("%s: %d, want %d and %q: %s", path, got, status, w, text)
		}
	}
	if e.count(`SELECT count(*) FROM secrets`) != rows || len(e.news()) != news {
		e.t.Fatalf("%s changed something", path)
	}
}

func TestTheKeyIsReplacedOnThePages(t *testing.T) {
	e, log := operatedKey(t)
	const value = "s3cret-value-9"
	for _, app := range []string{"todo", "poll", "none"} {
		e.publish(anna, app)
	}
	e.mustSet("todo", "SPECIAL_KEY", value, runsWithIt)
	e.plain("poll", map[string]string{"PLAIN_ONE": value + "1", "PLAIN_TWO": "2"})
	old, next := e.nextKey()
	all := []string{} // every page that was seen
	see := func(path string, want ...string) string {
		t.Helper()
		text := e.see(path, want...)
		all = append(all, text)
		return text
	}
	see("/operator/repairs", "The key that they are sealed for")
	see(keyPage, "The secrets of one app aren’t the same here and on the app server.", "In use "+next+" No apps’ secrets are sealed for it. The app server holds its private half.",
		"An old key "+old+" One app’s secrets are sealed for it.", "It can’t be retired yet: two apps may need it. See why not",
		"poll Some of its secrets are nowhere but on the app server", "It would take over secrets of one app", "One app needs it")

	news := e.news()
	see(keyPage+"/adopt", "Take over what only the app server has?", "It would take over secrets of one app.")
	e.press(keyPage+"/adopt", nil)
	see(keyPage, "The last run: taking over", "by olga", "none Nothing to do It has no secrets.", "poll Done Took two secrets from the app server.", "todo Nothing to do There was nothing to take over. Its secrets are sealed for another key, "+old)
	see(keyPage+"/retire/"+old, "This key can’t be retired yet.", "todo Its newest secrets in the database are sealed for it.")
	e.refusedOn(keyPage+"/retire/"+old, url.Values{"typed": {old}}, 409, "This key can’t be retired yet.", "Nothing was deleted. One app may still need it:", "todo Its newest secrets")

	see(keyPage+"/rekey", "Seal all secrets for the key in use?", "One app needs it.")
	e.press(keyPage+"/rekey", nil)
	see(keyPage, "All secrets are sealed for the key in use.", "The last run: sealing again", "poll Nothing to do Its secrets are sealed for this key already.", "todo Done One secret is sealed for the new key now.", "Only older values are sealed for it, and no app’s newest.")
	e.sealedFor("todo", next)
	e.sealedFor("poll", next)

	path := keyPage + "/retire/" + old
	see(path, "Retire the key "+old, "This deletes one value sealed for it", "can’t be undone", "Type the key’s ID")
	for _, typed := range []string{"", next, old[:15], strings.ToUpper(old) + "x", "todo"} {
		e.refusedOn(path, url.Values{"typed": {typed}}, 400, "That isn’t the ID of this key, so nothing is deleted.")
	}
	e.refusedOn(path, nil, 400, "so nothing is deleted.")
	e.press(path, url.Values{"typed": {" " + old + " "}})
	see(keyPage, "Retired "+old+" The app server still holds its private half, which can be removed there.")
	if e.rows(old) != 0 {
		t.Fatal(e.rows(old))
	}
	e.both("todo", "2 map[SPECIAL_KEY:"+value+"]")

	for event, want := range map[string][]string{
		"secrets.adopt_started": {"id-olga: run 1"}, "secrets.rekey_started": {"id-olga: run 2"}, "secrets.adopted": {"id-olga: 2 secrets, revision 1"},
		"secrets.resealed": {"id-olga: 1 secrets, revision 2, key " + next}, "secrets.key_retired": {"id-olga: " + old + ", 1 values"},
	} {
		if got := e.audited(event); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q", event, got)
		}
	}
	want := append(news, "olga (id-olga) started taking over the secrets that only the app server has", "olga (id-olga) started sealing the secrets of all apps for the key "+next,
		"olga (id-olga) retired the key "+old+" for secrets, and deleted 1 sealed values")
	if got := e.news(); !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	e.traces(log, value)
	for _, text := range all {
		for _, never := range []string{value, "SPECIAL_KEY", "PLAIN_ONE", "PLAIN_TWO"} {
			if strings.Contains(text, never) {
				t.Errorf("%s is on a page: %s", never, text)
			}
		}
	}
	// The command's run is stored too, and says what it always said.
	e.says("/secrets-rekey", "todo: nothing to do: ", "done")
	see(keyPage, "Started with the command")
}

func TestOnlyAnOperatorTouchesTheKey(t *testing.T) {
	e, _ := operatedKey(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", runsWithIt)
	old, _ := e.nextKey()
	paths := []string{keyPage, keyPage + "/adopt", keyPage + "/rekey", keyPage + "/retire/" + old}
	form := url.Values{"typed": {old}}
	n := e.count(`SELECT count(*) FROM audit`)
	for _, path := range paths {
		if status, text := e.browse(anna, "GET", path, nil, nil); status != 404 || !strings.Contains(text, "There is nothing at this address.") || strings.Contains(text, old) {
			t.Errorf("%s: %d %s", path, status, text)
		}
		if status, _, _ := e.send(anna, path, form, nil); status != 404 {
			t.Errorf("%s by a creator: %d", path, status)
		}
		for _, h := range []map[string]string{{"Sec-Fetch-Site": "same-site"}, {"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "", "Origin": "https://todo.apps.example.com"}} {
			if status, _, _ := e.send(olga, path, form, h); status != 403 {
				t.Errorf("%s from elsewhere: %d", path, status)
			}
		}
		e.see(path) // which changes nothing
	}
	if s, err := e.p.lastSecretsRun(t.Context()); s != nil || err != nil || e.count(`SELECT count(*) FROM audit`) != n || e.count(`SELECT count(*) FROM retired_keys`) != 0 {
		t.Fatal(s, err)
	}
}

func TestThePageOfTheKeyOffersOnlyWhatCanWork(t *testing.T) {
	e, _ := operatedKey(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "KEY", "1", runsWithIt)
	old, next := e.nextKey()
	forms := map[string]url.Values{"/adopt": nil, "/rekey": nil, "/retire/" + old: {"typed": {old}}}
	nothing := func(status int, says, refusal string) {
		t.Helper()
		if text := e.see(keyPage, says); strings.Contains(text, "What you can do") || strings.Contains(text, "See why not") {
			t.Fatal(text)
		}
		if _, text := e.browse(olga, "GET", keyPage, nil, nil); strings.Contains(text, keyPage+"/") {
			t.Fatal(text)
		}
		for path, form := range forms {
			e.see(keyPage+path, says)
			if _, text := e.browse(olga, "GET", keyPage+path, nil, nil); strings.Contains(text, "<form method") {
				t.Fatal(text)
			}
			if form == nil || status == 400 {
				e.refusedOn(keyPage+path, form, status, refusal)
			}
		}
		if s, err := e.p.lastSecretsRun(t.Context()); s != nil || err != nil {
			t.Fatal(s, err)
		}
	}
	e.isDown(true)
	nothing(400, "The app server doesn’t answer.", "The app server doesn't answer.")
	e.isDown(false)
	back := e.drop(next)
	for path, form := range forms {
		e.see(keyPage+path, "The app server doesn’t hold the private key for SECRETS_PUBLIC_KEY.")
		e.refusedOn(keyPage+path, form, map[bool]int{true: 400, false: 409}[form != nil], "orker doesn't hold the private key for SECRETS_PUBLIC_KEY")
	}
	back()
	e.see(keyPage, "What you can do", "See why not")

	// The key in use can't be retired, nor one that nobody knows.
	e.refusedOn(keyPage+"/retire/"+next, url.Values{"typed": {next}}, 400, "is the key in SECRETS_PUBLIC_KEY")
	e.see(keyPage+"/retire/"+next, "This key is in use.")
	e.refusedOn(keyPage+"/retire/0123456789abcdef", url.Values{"typed": {"0123456789abcdef"}}, 400, "nor the worker knows")
	e.refusedOn(keyPage+"/retire/KEY", url.Values{"typed": {"KEY"}}, 400, "not the ID of a key")

	// One for which nothing is sealed yet may be the next one.
	e.worker.Lock()
	const later = "00000000000000aa"
	e.worker.keys[later] = nil
	e.worker.Unlock()
	if text := e.see(keyPage, "Only on the app server "+later+" Nothing in the database is sealed for it. It may be the next key."); strings.Contains(text, "Retire: "+later) {
		t.Fatal(text)
	}
	e.see(keyPage+"/retire/"+later, "If it is the next key, don’t")

	// Without a key, which is how it starts.
	e.cfg.SecretsPublicKey = ""
	e.start()
	nothing(409, "No key for secrets is set.", "SECRETS_PUBLIC_KEY is not set, so nothing was done for any app")
	e.refusedOn(keyPage+"/retire/"+old, url.Values{"typed": {old}}, 400, "SECRETS_PUBLIC_KEY is not set")
}

// The publisher stops in the middle. The other copy tells, and starts it again.
func TestARunOverTheSecretsThatWasCutShort(t *testing.T) {
	e, _ := operatedKey(t)
	for _, app := range []string{"a-one", "b-two", "c-three"} {
		e.publish(anna, app)
		e.mustSet(app, "KEY", app, runsWithIt)
	}
	old, next := e.nextKey()
	other := *e
	other.p, other.url, _ = e.another()

	reached, goOn := make(chan struct{}), make(chan struct{})
	n := 0
	e.worker.Lock()
	e.worker.before = func(r *http.Request) {
		if r.Method == "POST" && strings.Contains(r.URL.Path, "secrets") {
			if n++; n == 2 {
				close(reached)
				<-goOn
			}
		}
	}
	e.worker.Unlock()
	run, err := e.p.startSecretsRun(t.Context(), "rekey", olga.user())
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	done := run.do(func(format string, args ...any) { said = append(said, format) })
	<-reached
	page := other.see(keyPage, "Sealing again is under way", "a-one Done", "b-two Its turn now", "c-three Waits for its turn", "It goes on when you leave.")
	if strings.Contains(page, "What you can do") {
		t.Fatal(page)
	}
	// There is one at a time, whoever starts it, and no retirement meanwhile.
	for path, form := range map[string]url.Values{"/adopt": nil, "/rekey": nil, "/retire/" + old: {"typed": {old}}} {
		other.refusedOn(keyPage+path, form, 400, "is under way already")
	}
	if got := other.admin("POST", "/secrets-adopt"); !strings.Contains(got, "runs already") {
		t.Fatal(got)
	}
	closed := make(chan error)
	go func() { closed <- e.p.Close() }()
	<-e.p.closing.Done()
	close(goOn)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	<-done
	if !slices.Contains(said, "cut short: run this again") || slices.Contains(said, "done") {
		t.Fatal(said)
	}
	e.worker.Lock()
	e.worker.before = nil
	e.worker.Unlock()
	want := []string{"The last run, sealing again, was cut short", "a-one Done", "b-two Interrupted", "c-three Not reached", "What you can do"}
	other.see(keyPage, want...)
	// Somebody else's lock of the same name doesn't make it look alive.
	lock, err := other.p.holdSecrets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	other.see(keyPage, want...)
	release(lock, secretsLock)

	other.press(keyPage+"/rekey", nil)
	other.see(keyPage, "The last run: sealing again", "a-one Nothing to do", "b-two Done", "c-three Done")
	for _, app := range []string{"a-one", "b-two", "c-three"} {
		other.sealedFor(app, next)
	}
}

// What the worker says is cut and escaped, and an error names no secret.
func TestHostileTextOnThePageOfTheKey(t *testing.T) {
	e, _ := operatedKey(t)
	e.publish(anna, "todo")
	e.mustSet("todo", "SPECIAL_KEY", "1", runsWithIt)
	e.publish(anna, "many")
	e.mustSet("many", "SPECIAL_KEY", "1", runsWithIt)
	old, _ := e.nextKey()

	e.worker.refuseBy = map[string]int{"POST secrets": 500}
	e.press(keyPage+"/rekey", nil)
	e.see(keyPage, "todo Failed The app server refused. The publisher’s log says why.")
	e.worker.refuseBy = nil

	awful := `<b>"x"` + strings.Repeat("W", 200)
	e.worker.Lock()
	e.worker.lie = func(s *secretSet) { // an answer that makes no sense
		for name, one := range s.Secrets {
			one.Key = strings.Repeat("0", 16)
			s.Secrets[name] = one
		}
	}
	e.worker.apps[awful] = &fakeApp{sealed: e.worker.apps["todo"].sealed, secrets: map[string]string{}}
	e.worker.Unlock()
	e.press(keyPage+"/rekey", nil)
	_, page := e.browse(olga, "GET", keyPage, nil, nil)
	_, why := e.browse(olga, "GET", keyPage+"/retire/"+old, nil, nil)
	for name, text := range map[string]string{"the page": page, "the refusal": why} {
		if !strings.Contains(text, "&lt;b&gt;") || strings.Contains(text, `<b>"x"`) || strings.Contains(text, strings.Repeat("W", 60)) || strings.Contains(text, "SPECIAL_KEY") {
			t.Errorf("%s: %s", name, text)
		}
	}
	if !strings.Contains(page, "that makes no sense. Nothing was changed.") {
		t.Error(plainText(page))
	}
	long := workerApp{SecretsError: "<script>\nx " + strings.Repeat("y", 900)}.cantOpen()
	if len([]rune(long)) > 280 || strings.Contains(long, "\n") {
		t.Error(long)
	}
}
