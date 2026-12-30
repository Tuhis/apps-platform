package publisher

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakeCollector struct {
	down bool
	got  map[string][]string // by namespace/service
	at   []int64
}

func (c *fakeCollector) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if c.down {
		rw.WriteHeader(503)
		return
	}
	var b struct {
		ResourceLogs []struct {
			Resource  struct{ Attributes []otlpAttribute }
			ScopeLogs []struct{ LogRecords []otlpRecord }
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil || r.URL.Path != "/v1/logs" || r.Header.Get("Content-Type") != "application/json" {
		rw.WriteHeader(400)
		return
	}
	for _, l := range b.ResourceLogs {
		a := l.Resource.Attributes
		if len(a) != 2 || a[0].Key != "service.name" || a[1].Key != "service.namespace" {
			rw.WriteHeader(400)
			return
		}
		name := a[1].Value.S + "/" + a[0].Value.S
		for _, r := range l.ScopeLogs[0].LogRecords {
			c.got[name] = append(c.got[name], r.Body.S)
			at, _ := strconv.ParseInt(r.Time, 10, 64)
			c.at = append(c.at, at)
		}
	}
}

func setupLogs(t *testing.T) (*env, *fakeCollector) {
	e := setup(t)
	c := &fakeCollector{got: map[string][]string{}}
	s := httptest.NewServer(c)
	t.Cleanup(s.Close)
	e.cfg.LogsURL, e.p.cfg.LogsURL = s.URL, s.URL
	e.worker.output = map[string][]logLine{}
	return e, c
}

func (e *env) collect(works bool) {
	e.t.Helper()
	if err := e.p.collectLogs(e.t.Context()); (err == nil) != works {
		e.t.Fatal(err)
	}
}

func TestLogsAreCollectedOnce(t *testing.T) {
	e, c := setupLogs(t)
	e.publish(anna, "docker")
	e.publish(anna, "todo")
	begin := time.Now().Add(-time.Hour).UnixNano()
	add := func(app, unit, text string) {
		begin++
		e.worker.output[app] = append(e.worker.output[app], logLine{begin, unit, text})
	}
	add("todo", "comin", "\x1b[31mone\x1b[0m\u202e")
	add("docker", "", `{"telemetry.source":"k8s-logs"}`)
	add("nobody", "", "not an app the publisher knows")
	add("", "docker", "from Docker")
	add("", "sshd@5-10.0.0.1:22", "a login")
	add("", "made-up", "?")
	check := func(want string) {
		t.Helper()
		var all []string
		for name, lines := range c.got {
			all = append(all, name+"="+strings.Join(lines, ","))
		}
		slices.Sort(all)
		if got := strings.Join(all, " "); got != want {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	}

	c.down = true
	e.collect(false)
	check("")
	c.down = false
	e.collect(true)
	want := `apps-vm/docker=from Docker apps-vm/other=? apps-vm/sshd=a login apps/docker={"telemetry.source":"k8s-logs"} apps/todo=one`
	check(want)
	// Also after a restart, only what is new.
	e.p.Close()
	e.start()
	e.collect(true)
	check(want)
	add("todo", "", "two")
	add("", "docker", "more")
	e.collect(true)
	check(strings.NewReplacer("from Docker", "from Docker,more", "todo=one", "todo=one,two").Replace(want))
}

func TestLogLimit(t *testing.T) {
	e, c := setupLogs(t)
	e.publish(anna, "loud")
	e.publish(anna, "quiet")
	begin := time.Now().Add(-10 * time.Hour)
	for i := range 5000 { // in 5 s
		e.worker.output["loud"] = append(e.worker.output["loud"], logLine{Time: begin.Add(time.Duration(i) * time.Millisecond).UnixNano(), Text: "x"})
	}
	for i := range 5000 { // in 5000 s, collected at once after an outage
		e.worker.output["quiet"] = append(e.worker.output["quiet"], logLine{Time: begin.Add(time.Duration(i) * time.Second).UnixNano(), Text: strings.Repeat("y", 1000)})
	}
	c.down = true
	for range 5 { // trying again costs nothing
		e.collect(false)
	}
	c.down = false
	for range 3 {
		e.collect(true)
	}
	if n := len(c.got["apps/quiet"]); n != 5000 {
		t.Errorf("%d lines of the quiet app", n)
	}
	kept, left := 0, 0
	for _, l := range c.got["apps/loud"] {
		var n int
		if _, err := fmt.Sscanf(l, "[%d lines left out", &n); err == nil {
			left += n
		} else {
			kept++
		}
	}
	if kept != logBurst+5*logRate-1 && kept != logBurst+5*logRate || kept+left != 5000 || e.p.logsDropped.Load() != int64(left) {
		t.Errorf("kept %d, left out %d", kept, left)
	}
	// Long lines cost more.
	b, n := logBudget{left: logBurst}, 0
	for b.take(logLine{Text: strings.Repeat("z", 16<<10)}) {
		n++
	}
	if n != logBurst/65 {
		t.Error(n)
	}
}

// The VM may be lying.
func TestLogTimes(t *testing.T) {
	e, c := setupLogs(t)
	e.publish(anna, "todo")
	now := time.Now()
	e.worker.output["todo"] = []logLine{{Time: now.AddDate(1, 0, 0).UnixNano(), Text: "from the future"}}
	e.worker.output[""] = []logLine{{Time: 5, Unit: "comin", Text: "from long ago"}}
	e.collect(true)
	for _, at := range c.at {
		if d := time.Since(time.Unix(0, at)); d < -logsAhead || d > logsBack+time.Minute {
			t.Error(d)
		}
	}
	// A clock a little ahead is no lie, and its lines come once.
	c.got["apps/todo"] = nil
	e.worker.output["todo"] = []logLine{{Time: time.Now().Add(20 * time.Second).UnixNano(), Text: "ahead"}}
	e.publish(anna, "other")
	e.worker.output["other"] = e.worker.output["todo"]
	e.collect(true)
	e.collect(true)
	if n := len(c.got["apps/other"]); n != 1 {
		t.Error("came", n, "times")
	}
	// It must not hide what comes later.
	e.worker.output["todo"] = []logLine{{Time: time.Now().Add(2 * logsAhead).UnixNano(), Text: "now"}}
	e.collect(true)
	if !slices.Contains(c.got["apps/todo"], "now") {
		t.Error(c.got)
	}
}
