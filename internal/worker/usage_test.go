package worker

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// kernel writes what it would show for the app's slice.
func kernel(t *testing.T, w *Worker, files map[string]string) {
	t.Helper()
	e, _ := w.entry("poll")
	a := w.get(e)
	os.MkdirAll(w.sliceDir(&a), 0o700)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(w.sliceDir(&a), name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func quotaReport(t *testing.T, w *Worker, body string) {
	os.WriteFile(filepath.Join(w.cfg.AppData, "bin/xfs_quota"), []byte("#!/bin/sh\necho '"+body+"'\n"), 0o755)
}

func kinds(w *Worker) (kinds []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.usage()[0].Events {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func TestEventsNameTheLimitThatWasHit(t *testing.T) {
	calm := map[string]string{"memory.events": "low 0\nhigh 0\nmax 9\noom 1\noom_kill 1\n", "pids.events": "max 2\n"}
	for name, test := range map[string]struct {
		files map[string]string
		used  string
		exit  string
		want  []string
	}{
		"nothing":                {want: nil},
		"its own memory":         {files: map[string]string{"memory.events": "max 20\noom 2\noom_kill 3\n"}, exit: "137", want: []string{"memory"}},
		"memory of a group":      {files: map[string]string{"memory.events": "max 9\noom 1\noom_kill 2\n"}, exit: "137", want: []string{"server_memory"}},
		"near its memory":        {files: map[string]string{"memory.events": "max 500\noom 1\noom_kill 1\n"}, want: nil},
		"threads":                {files: map[string]string{"pids.events": "max 3\n"}, exit: "2", want: []string{"pids"}},
		"its data":               {used: "#1001 511900 0 512000 00 [--------]", want: []string{"data"}},
		"a mistake of its own":   {exit: "3", want: []string{"exited"}},
		"a new slice since boot": {files: map[string]string{"memory.events": "max 0\noom 0\noom_kill 0\n", "pids.events": "max 0\n"}, want: nil},
	} {
		t.Run(name, func(t *testing.T) {
			w, fake, _ := testWorker(t, nil)
			quotaReport(t, w, "#1001 100 0 512000 00 [--------]")
			kernel(t, w, calm)
			if err := w.look(t.Context()); err != nil {
				t.Fatal(err)
			}
			w.apps["poll"].use.history.Events, w.apps["poll"].use.explained = nil, time.Time{} // from the first look
			b, _ := json.Marshal(w.apps["poll"].use.history)
			os.WriteFile(w.historyFile("poll"), b, 0o600)
			kernel(t, w, test.files)
			if test.used != "" {
				quotaReport(t, w, test.used)
			}
			if test.exit != "" {
				fake.events = fmt.Sprintf(`{"Action":"die","timeNano":%d,"Actor":{"ID":"a","Attributes":{"name":"app-poll","apps.version":"1","exitCode":%q}}}`,
					time.Now().UnixNano(), test.exit)
			}
			for range 2 { // each only once
				if err := w.look(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if got := kinds(w); !reflect.DeepEqual(got, test.want) {
				t.Errorf("events are %q, not %q", got, test.want)
			}
			// They outlive the worker, and aren't told again.
			again, err := New(t.Context(), w.cfg, w.log)
			if err != nil {
				t.Fatal(err)
			}
			fake.events = ""
			if err := again.look(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := kinds(again); !reflect.DeepEqual(got, test.want) {
				t.Errorf("after a restart, events are %q, not %q", got, test.want)
			}
		})
	}
}

// XFS sets space aside for a file that grows, and counts it as used.
func TestSpaceSetAsideIsNotFull(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	quotaReport(t, w, "#1001 512000 0 512000 00 [--------]")
	script := "#!/bin/sh\n[ \"$2\" = 'prealloc -s -p 1001' ] || exit 9\necho '#!/bin/sh\necho \"#1001 400000 0 512000 00 [--------]\"' > " + filepath.Join(w.cfg.AppData, "bin/xfs_quota") + "\n"
	os.WriteFile(filepath.Join(w.cfg.AppData, "bin/xfs_spaceman"), []byte(script), 0o755)
	if err := w.look(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := w.usage()[0]; len(got.Events) != 0 || got.Data != 400000<<10 {
		t.Errorf("%+v", got)
	}
}

func TestWhatTheWorkerStoppedDidNotCrash(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	since := time.Unix(1000, 0)
	event := func(action, id string, sec int64) string {
		return fmt.Sprintf(`{"Action":%q,"timeNano":%d,"Actor":{"ID":%q,"Attributes":{"name":"app-poll","apps.version":"1","exitCode":"1"}}}`, action, sec*1e9, id)
	}
	// The signal came before the last look, the end after it.
	fake.events = event("die", "old", 990) + event("kill", "stopped", 995) + event("die", "stopped", 1001) + event("die", "crashed", 1002)
	exits, err := w.docker.exits(t.Context(), since, time.Unix(1015, 0))
	if err != nil || !reflect.DeepEqual(exits, map[string][]exit{"app-poll": {{1, "1"}}}) {
		t.Errorf("exits are %v, %v", exits, err)
	}
}

func TestUsage(t *testing.T) {
	w, _, _ := testWorker(t, func(a *App) {
		a.Owner = 7
		a.Versions[1].Size = 1000
	})
	ask(t, w, "/v1/usage", 503, nil)
	quotaReport(t, w, "#0 5 0 0 00 [--------]\n#1001 100 0 512000 00 [--------]")
	kernel(t, w, map[string]string{
		"memory.current": "5000\n", "memory.stat": "anon 1\ninactive_file 700\nactive_file 300\n",
		"cpu.stat": "usage_usec 1000000\n", "cpu.pressure": "some avg10=0.00 total=9\nfull avg10=0.00 total=2000000\n", "io.pressure": "some avg10=0.00 total=0\n",
	})
	if err := w.look(t.Context()); err != nil {
		t.Fatal(err)
	}
	e := w.apps["poll"]
	e.use.at = e.use.at.Add(-10 * time.Second)
	kernel(t, w, map[string]string{"memory.current": "3000\n", "cpu.stat": "usage_usec 6000000\n", "cpu.pressure": "full avg10=0.00 total=5600000\n"})
	if err := w.look(t.Context()); err != nil {
		t.Fatal(err)
	}
	var r report
	ask(t, w, "/v1/usage", 200, &r)
	a := r.Apps[0]
	if a.Owner != 7 || a.Memory != 2000 || a.MilliCPU < 450 || a.MilliCPU > 500 || a.HeldBack != 0.001 || a.Data != 102400 || a.Disk != 103400 || a.Limits != (Limits{512, 1000, 500}) {
		t.Errorf("poll is %+v", a)
	}
	if want := []ownerUse{{7, OwnerLimits{2048, 30720}, OwnerLimits{}, 2000, 103400}}; !reflect.DeepEqual(r.Owners, want) {
		t.Errorf("owners are %+v", r.Owners)
	}
	rec := httptest.NewRecorder()
	w.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if n := strings.Count(rec.Body.String(), `app="poll"`); n != 10 {
		t.Errorf("%d series for an app:\n%s", n, rec.Body)
	}
}

const runningPoll = `{"State":{"Running":true},"Config":{"Labels":{"apps.version":"1"}},"HostConfig":{"CgroupParent":%q,"Memory":536870912,"NanoCpus":1000000000}}`

func put(t *testing.T, w *Worker, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	w.Handler().ServeHTTP(rec, httptest.NewRequest("PUT", "/v1/apps/poll/limits", strings.NewReader(body)))
	return rec
}

func TestLimitsChangeWithoutARestart(t *testing.T) {
	w, fake, quotas := testWorker(t, func(a *App) { a.Owner, a.Versions[2].Live = 7, true })
	fake.running, fake.state = "one", fmt.Sprintf(runningPoll, "apps-u7-a1001.slice")
	kernel(t, w, map[string]string{"memory.current": "300000000\n"})
	for body, want := range map[string]int{
		`{"owner":7,"limits":{"memory_mb":2000}}`:         400,
		`{"owner":7,"owner_limits":{"memory_mb":999999}}`: 400,
		`{"owner":-1}`:                           400,
		`nonsense`:                               400,
		`{"owner":7,"limits":{"memory_mb":128}}`: 409, // it uses more
	} {
		if rec := put(t, w, body); rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := put(t, w, `{"owner":7,"limits":{"memory_mb":1000,"data_mb":5},"owner_limits":{"memory_mb":4096}}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	calls := strings.Join(fake.calls, "\n")
	if !strings.Contains(quotas(), "bhard=5m") {
		t.Errorf("quotas were %s", quotas())
	}
	units, _ := os.ReadFile(filepath.Join(w.cfg.AppData, "systemctl"))
	if !strings.Contains(string(units), "MemoryHigh=1000M MemoryMax=1179648000") {
		t.Errorf("slices: %s", units)
	}
	if !strings.Contains(calls, "POST /containers/app-poll/update") || strings.Contains(calls, "/stop") || strings.Contains(calls, "create") {
		t.Errorf("Docker was asked\n%s", calls)
	}
	// They are the app's: another version doesn't bring others, and the worker
	// still knows them after a restart.
	again, err := New(t.Context(), w.cfg, w.log)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := again.entry("poll")
	a := again.get(e)
	if got := a.limitsWith(2, again.cfg.DefaultLimits); got != (Limits{1000, 1000, 5}) {
		t.Errorf("limits are %+v", got)
	}
	if again.owners[7].MemoryMB != 4096 {
		t.Errorf("the person's limits are %+v", again.owners)
	}
}

// A container from before the publisher told whose it is stays where it is, and
// moves once.
func TestAppMovesToItsOwnersGroupOnce(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	fake.running, fake.state = "one", fmt.Sprintf(runningPoll, "")
	if err := w.recoverApp(t.Context(), "poll"); err != nil {
		t.Fatal(err)
	}
	if calls := strings.Join(fake.calls, "\n"); strings.Contains(calls, "/stop") || strings.Contains(calls, "create") {
		t.Fatalf("restarted without an owner:\n%s", calls)
	}
	e, _ := w.entry("poll")
	w.update(e, func(a *App) { a.Owner = 7 })
	if err := w.recoverApp(t.Context(), "poll"); err != nil {
		t.Fatal(err)
	}
	host, _ := fake.created["HostConfig"].(map[string]any)
	if host["CgroupParent"] != "apps-u7-a1001.slice" {
		t.Fatalf("created %v", fake.created)
	}
	fake.state, fake.calls = fmt.Sprintf(runningPoll, "apps-u7-a1001.slice"), nil
	if err := w.recoverApp(t.Context(), "poll"); err != nil {
		t.Fatal(err)
	}
	if calls := strings.Join(fake.calls, "\n"); strings.Contains(calls, "/stop") || strings.Contains(calls, "create") {
		t.Errorf("restarted again:\n%s", calls)
	}
}

// Limits that come with a version which doesn't start are not the app's.
func TestFailedDeployChangesNoLimits(t *testing.T) {
	w, _, _ := testWorker(t, func(a *App) {
		a.Set = &Limits{MemoryMB: 256}
		a.Versions[2].Set = &Limits{MemoryMB: 64}
	})
	e, _ := w.entry("poll")
	e.op.Lock()
	defer e.op.Unlock()
	if _, err := w.switchTo(t.Context(), e, 2); err == nil {
		t.Fatal("the app that exits was accepted")
	}
	if got := w.list()[0].Limits; got != (Limits{256, 1000, 1024}) {
		b, _ := json.Marshal(w.get(e))
		t.Errorf("limits are %+v: %s", got, b)
	}
}
