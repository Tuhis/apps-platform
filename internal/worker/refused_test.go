package worker

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
)

func TestTally(t *testing.T) {
	var c tally
	for i, step := range []struct{ now, want map[string]uint64 }{
		{map[string]uint64{"old": 7}, map[string]uint64{}}, // from before the worker started
		{map[string]uint64{"old": 9, "new": 3}, map[string]uint64{"old": 2, "new": 3}},
		{map[string]uint64{"old": 9, "new": 3}, map[string]uint64{}},
		{map[string]uint64{"old": 9, "new": 1}, map[string]uint64{"new": 1}}, // it began again
	} {
		if got := c.since(step.now); !maps.Equal(got, step.want) {
			t.Errorf("step %d: %v, want %v", i, got, step.want)
		}
	}
}

// What happened before the worker started makes no event.
func TestRefusalsAreReported(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	dir := t.TempDir()
	w.cfg.CaddyBusyLog, w.cfg.Domain = filepath.Join(dir, "log/busy.log"), "apps.example"
	os.Mkdir(filepath.Join(dir, "log"), 0o700)
	fake.networks = `[{"Name":"app-poll","Id":"0123456789abcdef"},{"Name":"apps-build","Id":"fedcba9876543210"}]`
	busy := ""
	refuse := func(connections, requests int) {
		t.Helper()
		os.WriteFile(filepath.Join(w.cfg.AppData, "bin/nft"), fmt.Appendf(nil, `#!/bin/sh
echo '{"nftables":[{"set":{"name":"refused","elem":[{"elem":{"val":"br-0123456789ab","counter":{"packets":%d,"bytes":1}}},
{"elem":{"val":"br-fedcba987654","counter":{"packets":99,"bytes":1}}}]}}]}'
`, connections), 0o755)
		busy += strings.Repeat(`{"request":{"host":"poll.apps.example"}}`+"\n", requests)
		os.WriteFile(w.cfg.CaddyBusyLog, []byte(busy), 0o600)
		if err := w.look(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	quotaReport(t, w, "#1001 100 0 512000 00 [--------]")
	refuse(5, 6)
	if got := kinds(w); got != nil {
		t.Fatalf("the first look found %q", got)
	}
	want := func(want ...string) {
		t.Helper()
		if got := eventsOf(w); !slices.Equal(got, want) {
			t.Errorf("events are %q, not %q", got, want)
		}
	}
	refuse(8, 10)
	refuse(8, 0)
	want("connections 512", "requests 10")
	refuse(9, 3) // soon after
	want("connections 512", "requests 13")
	// Started again, it gets events of its own, also if the worker restarts.
	if err := w.start(t.Context(), w.get(w.apps["poll"]), 1); err != nil {
		t.Fatal(err)
	}
	refuse(9, 4)
	want("connections 512", "requests 13", "requests 4")
	var kept history
	if err := files.ReadJSON(w.historyFile("poll"), &kept); err != nil || kept.Began == 0 {
		t.Errorf("%+v, %v", kept, err)
	}
	w.apps["poll"].use.Began -= 10 // what comes in the same second isn't added
	// One part that fails doesn't hide the others.
	os.Remove(filepath.Join(w.cfg.AppData, "bin/nft"))
	busy += `{"request":{"host":"poll.apps.example"}}` + "\n"
	os.WriteFile(w.cfg.CaddyBusyLog, []byte(busy), 0o600)
	if err := w.look(t.Context()); err != nil {
		t.Fatal(err)
	}
	want("connections 512", "requests 13", "requests 5")
}

func eventsOf(w *Worker) (got []string) {
	for _, e := range w.usage()[0].Events {
		got = append(got, fmt.Sprint(e.Kind, " ", e.Value))
	}
	return got
}

func TestRepeatsAreOneEvent(t *testing.T) {
	var u watched
	begin := time.Unix(1_000_000, 0)
	at := func(after time.Duration) time.Time { return begin.Add(after) }
	u.refused(at(0), "requests", 5)
	u.refused(at(0), "connections", 3)
	u.add(at(time.Minute), "exited", 1)
	u.refused(at(9*time.Minute), "requests", 2)
	u.refused(at(9*time.Minute), "connections", 4)
	u.refused(at(10*time.Minute), "requests", 7) // since the first, not the last
	u.refused(at(11*time.Minute), "requests", 1)
	want := []Event{{1_000_000, "requests", 7}, {1_000_000, "connections", 512}, {1_000_060, "exited", 1}, {1_000_600, "requests", 8}}
	if !slices.Equal(u.Events, want) {
		t.Errorf("%v, want %v", u.Events, want)
	}
	// Nor across a start of the app.
	u.Began = 1_000_700
	u.refused(at(12*time.Minute), "requests", 3)
	u.refused(at(13*time.Minute), "requests", 1)
	if want = append(want, Event{1_000_720, "requests", 4}); !slices.Equal(u.Events, want) {
		t.Errorf("%v, want %v", u.Events, want)
	}
	// An hour at a limit leaves room for what else happens.
	u = watched{}
	u.add(at(0), "memory", 512)
	for s := time.Duration(0); s < time.Hour; s += 15 * time.Second {
		u.refused(at(s), "requests", 1)
		u.refused(at(s), "connections", 1)
	}
	if len(u.Events) != 13 || u.Events[0].Kind != "memory" || u.Counts["requests"] != 6 {
		t.Errorf("%v, counted %v", u.Events, u.Counts)
	}
}

func TestParseRefused(t *testing.T) {
	got, err := parseRefused([]byte(`{"nftables": [{"metainfo": {"version": "1.1.6"}}, {"set": {"family": "inet", "name": "refused", "table": "apps-limits",
		"type": "ifname", "elem": [{"elem": {"val": "br-0123456789ab", "counter": {"packets": 12, "bytes": 720}}}]}}]}`))
	if err != nil || !maps.Equal(got, map[string]uint64{"br-0123456789ab": 12}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := parseRefused([]byte(`{"nftables": [{"set": {"name": "refused"}}]}`)); err != nil || len(got) != 0 {
		t.Errorf("an empty set: %v, %v", got, err)
	}
}

func TestBusyLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "busy.log")
	w := &Worker{cfg: &Config{Domain: "apps.example", CaddyBusyLog: path}}
	add := func(path, s string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.WriteString(s)
	}
	line := func(host string) string { return fmt.Sprintf(`{"level":"error","request":{"host":%q}}`+"\n", host) }
	want := func(n map[string]uint64) {
		t.Helper()
		if got, err := w.requestsRefused(); err != nil || !maps.Equal(got, n) {
			t.Errorf("%v, %v, want %v", got, err, n)
		}
	}
	want(nil) // no file
	half := line("poll.apps.example")
	add(path, line("poll.apps.example")+line("Quiz.apps.example:8080")+line("elsewhere")+line("../x.apps.example")+"garbage\n"+half[:20])
	want(map[string]uint64{"poll": 1, "quiz": 1})
	add(path, half[20:])
	want(map[string]uint64{"poll": 1})
	// The file is full, and Caddy begins another.
	add(path, line("poll.apps.example"))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	add(path, line("poll.apps.example")+line("quiz.apps.example"))
	want(map[string]uint64{"poll": 2, "quiz": 1})
	want(nil)
}

func TestCaddyLimitsRequests(t *testing.T) {
	w := &Worker{cfg: &Config{Domain: "apps.example", MaxRequests: 100, CaddyBusyLog: "/run/busy.log"}}
	b, err := json.Marshal(w.caddyConfig([]App{{Name: "poll", Port: 20001, Current: 1}, {Name: "old", Port: 20002, Current: 1, Stopped: true}}))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Logging struct {
			Logs map[string]struct {
				Exclude []string
				Encoder struct{ Fields map[string]any }
			}
		}
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []struct {
						Handle []struct {
							Handler   string
							Upstreams []struct {
								Dial        string
								MaxRequests int `json:"max_requests"`
							}
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	proxied := 0
	for _, r := range c.Apps.HTTP.Servers["apps"].Routes {
		for _, h := range r.Handle {
			if h.Handler != "reverse_proxy" {
				continue
			}
			proxied++
			if len(h.Upstreams) != 1 || h.Upstreams[0].Dial != "127.0.0.1:20001" || h.Upstreams[0].MaxRequests != 100 {
				t.Errorf("%+v", h.Upstreams)
			}
		}
	}
	if proxied != 1 {
		t.Errorf("%d apps are served", proxied)
	}
	if d := c.Logging.Logs["default"]; strings.Join(d.Exclude, " ") != "http.log.access" {
		t.Errorf("requests are in the main log: %+v", d)
	}
	for _, f := range []string{"request>uri", "request>headers", "request>remote_ip", "request>client_ip"} {
		if c.Logging.Logs["busy"].Encoder.Fields[f] == nil {
			t.Errorf("the log has the visitor's %s", f)
		}
	}
}
