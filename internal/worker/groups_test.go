package worker

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestChooseWhomToEnd(t *testing.T) {
	const mb = 1 << 20
	for name, test := range map[string]struct {
		apps  []appMemory
		group string
		want  string
	}{
		"nobody above their promise": {apps: []appMemory{{"a", "u1", 100 * mb}, {"b", "u2", 128 * mb}}},
		"the only one above it":      {apps: []appMemory{{"a", "u1", 129 * mb}, {"b", "u2", 128 * mb}}, want: "a"},
		"the largest":                {apps: []appMemory{{"a", "u1", 200 * mb}, {"b", "u2", 300 * mb}}, want: "b"},
		"of the person with the most, not the largest app": {apps: []appMemory{
			{"a", "u1", 350 * mb}, {"b", "u2", 300 * mb}, {"c", "u2", 290 * mb}}, want: "b"},
		"unused promises count for a person": {apps: []appMemory{
			{"a", "u1", 300 * mb}, {"b", "u2", 350 * mb}, {"c", "u2", 28 * mb}}, want: "a"},
		"only within the full group": {apps: []appMemory{
			{"a", "u1", 500 * mb}, {"b", "u2", 150 * mb}, {"c", "u2", 20 * mb}, {"d", "u2", 300 * mb}}, group: "u2", want: "d"},
		"a full group, whose promises are more than it may use": {apps: []appMemory{
			{"a", "u1", 78 * mb}, {"b", "u1", 78 * mb}, {"c", "u1", 18 * mb}, {"d", "u1", 325 * mb}, {"e", "u1", 18 * mb}}, group: "u1", want: "d"},
	} {
		t.Run(name, func(t *testing.T) {
			for range 2 { // the order doesn't matter
				if got, _ := choose(test.apps, test.group, 128*mb); got.name != test.want {
					t.Errorf("chose %q, not %q", got.name, test.want)
				}
				slices.Reverse(test.apps)
			}
		})
	}
}

// Guard ends the app when its owner's group is full of memory that can't be
// taken back, and not when files fill it.
func TestGuard(t *testing.T) {
	const (
		files = "anon 100000000\nfile 900000000\nkernel 1\nsock 0\nactive_file 900000000\ninactive_file 0\n"
		own   = "anon 990000000\nfile 5000000\nkernel 5000000\nsock 1\nactive_file 0\ninactive_file 0\n"
		// Of a new group, for up to two seconds: only the total is right.
		late = "anon 0\nfile 0\nkernel 0\nsock 0\nactive_file 0\ninactive_file 0\n"
	)
	for _, test := range []struct{ name, stat, full, want string }{
		{"files", files, "group", ""},
		{"files at its own limit", files, "app", ""},
		{"the group", own, "group", "owner_memory"},
		{"its own limit", own, "app", "memory"},
		{"the group, not counted yet", late, "group", ""},
		{"its own limit, not counted yet", late, "app", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			sleep, _ := exec.LookPath("sleep")
			w, _, _ := testWorker(t, func(a *App) { a.Owner = 7 })
			app := exec.Command(sleep, "60")
			if err := app.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan struct{})
			defer func() { // before its directory goes
				app.Process.Kill()
				<-ended
			}()
			kernel(t, w, map[string]string{"memory.current": "1000000000\n", "memory.stat": test.stat})
			a := w.appStates()[0]
			for file, body := range map[string]string{"memory.high": "1000000000\n", "memory.current": "1000000001\n", "memory.stat": test.stat} {
				dir := w.groupDir(&a)
				if test.full == "app" {
					dir = w.sliceDir(&a)
				}
				os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600)
			}
			scope := filepath.Join(w.sliceDir(&a), "docker-1.scope")
			os.Mkdir(scope, 0o700)
			os.WriteFile(filepath.Join(scope, "cgroup.procs"), []byte(fmt.Sprintln(app.Process.Pid)), 0o600)
			go func() { // its memory comes back
				defer close(ended)
				app.Wait()
				os.WriteFile(filepath.Join(w.sliceDir(&a), "memory.current"), []byte("0\n"), 0o600)
			}()
			w.guard(t.Context())
			gone := syscall.Kill(app.Process.Pid, 0) != nil
			if gone != (test.want != "") {
				t.Errorf("ended: %v", gone)
			}
			if got := strings.Join(kinds(w), ","); got != test.want {
				t.Errorf("events are %q", got)
			}
		})
	}
}

func TestTenDeathsInAnHour(t *testing.T) {
	die := func(w *Worker, fake *fakeDocker, n int, version string) {
		var events strings.Builder
		for i := range n {
			fmt.Fprintf(&events, `{"Action":"die","timeNano":%d,"Actor":{"ID":"a%d","Attributes":{"name":"app-poll","apps.version":%q,"exitCode":"3"}}}`,
				time.Now().UnixNano(), i, version)
		}
		fake.mu.Lock()
		fake.events = events.String()
		fake.mu.Unlock()
		if err := w.look(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	begin := func(t *testing.T) (*Worker, *fakeDocker) {
		w, fake, _ := testWorker(t, func(a *App) { a.Versions[2].Live = true })
		fake.running, fake.state = "one", fmt.Sprintf(runningPoll, "")
		fake.output = []string{"2026-01-01T00:00:00Z why it died\n"}
		die(w, fake, 0, "1")
		return w, fake
	}
	poll := func(w *Worker) App { return w.appStates()[0] }

	t.Run("nine", func(t *testing.T) {
		w, fake := begin(t)
		die(w, fake, 9, "1")
		if poll(w).Stopped {
			t.Error("stopped")
		}
		w.apps["poll"].use.Deaths[0] -= 3601
		die(w, fake, 1, "1")
		if poll(w).Stopped {
			t.Error("stopped for one of more than an hour ago")
		}
	})
	t.Run("of a version that never ran", func(t *testing.T) {
		w, fake := begin(t)
		die(w, fake, 20, "2")
		if poll(w).Stopped || len(kinds(w)) != 0 {
			t.Errorf("%+v %q", poll(w), kinds(w))
		}
	})
	t.Run("because the server was full", func(t *testing.T) {
		w, fake := begin(t)
		w.apps["poll"].use.ended(time.Now(), "server_memory")
		die(w, fake, 20, "1")
		if poll(w).Stopped || len(kinds(w)) != 0 {
			t.Errorf("%+v %q", poll(w), kinds(w))
		}
	})
	t.Run("because it was itself", func(t *testing.T) {
		w, fake := begin(t)
		w.apps["poll"].use.ended(time.Now(), "memory")
		die(w, fake, 10, "1")
		if !poll(w).Crashed {
			t.Error("not stopped")
		}
	})
	t.Run("ten", func(t *testing.T) {
		w, fake := begin(t)
		die(w, fake, 10, "1")
		if a := poll(w); !a.Stopped || !a.Crashed || fake.running != "" {
			t.Fatalf("%+v", a)
		}
		if k := kinds(w); k[len(k)-1] != "crashes" {
			t.Errorf("events are %q", k)
		}
		var logs struct{ Log string }
		ask(t, w, "/v1/apps/poll/logs", 200, &logs)
		if !strings.Contains(logs.Log, "why it died") {
			t.Errorf("the log is %q", logs.Log)
		}
		caddy, _ := json.Marshal(w.caddyConfig(w.appStates()))
		if !strings.Contains(string(caddy), "kept crashing") {
			t.Error("visitors aren't told")
		}
		again, err := New(t.Context(), w.cfg, w.log)
		if err != nil {
			t.Fatal(err)
		}
		again.recoverApp(t.Context(), "poll")
		if a := poll(again); !a.Crashed || fake.running != "" {
			t.Errorf("after a restart of the worker: %+v", a)
		}
		// The fake app doesn't answer, but it has been started.
		again.cfg.StartTimeout.Duration = time.Millisecond
		rec := httptest.NewRecorder()
		again.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps/poll/start", nil))
		if a := poll(again); a.Crashed || a.Stopped || len(again.apps["poll"].use.Deaths) != 0 {
			t.Errorf("after a start: %+v", a)
		}
	})
}

func TestNoRoomForAnotherPromise(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	w.memory = 8 * w.cfg.Promise
	deploy := func(name string) error {
		_, _, err := w.accept(t.Context(), name, 3, Asked{})
		return err
	}
	for i := range 6 { // the mark is an eighth below the ceiling, and poll is there
		w.cfg.FirstPort, w.cfg.LastPort = 20001, 20200
		if err := deploy(fmt.Sprintf("app%d", i)); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := deploy("app6"); !isUserError(err) || !strings.Contains(err.Error(), "full") {
		t.Errorf("got %v", err)
	}
	if err := deploy("poll"); err != nil {
		t.Errorf("an app that is there: %v", err)
	}
	w.memory--
	delete(w.apps, "app5")
	if err := deploy("app6"); !isUserError(err) {
		t.Errorf("with too little memory for eight: %v", err)
	}
}
