package publisher

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCollector struct {
	sync.Mutex
	down bool
	// Like a page the collector finds too large. It would refuse it every time.
	refuse string
	some   bool                // accepts all but two
	got    map[string][]string // by namespace/service
	at     []int64
}

func (c *fakeCollector) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	c.Lock()
	defer c.Unlock()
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
		for _, r := range l.ScopeLogs[0].LogRecords {
			if c.refuse != "" && strings.Contains(r.Body.S, c.refuse) {
				rw.WriteHeader(413)
				return
			}
		}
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
	if c.some {
		io.WriteString(rw, `{"partialSuccess":{"rejectedLogRecords":"2","errorMessage":"too old"}}`)
	}
}

func setupLogs(t *testing.T) (*env, *fakeCollector) {
	e := setup(t)
	c := &fakeCollector{got: map[string][]string{}}
	e.logsTo(c)
	e.worker.output = map[string][]logLine{}
	return e, c
}

func (e *env) logsTo(c *fakeCollector) {
	s := httptest.NewServer(c)
	e.t.Cleanup(s.Close)
	e.cfg.LogsURL, e.p.cfg.LogsURL = s.URL, s.URL
}

func (c *fakeCollector) lines(service string) []string {
	c.Lock()
	defer c.Unlock()
	return slices.Clone(c.got[service])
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
	add("", "comin-prune", "a branch less")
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
	want := `apps-vm/comin-prune=a branch less apps-vm/docker=from Docker apps-vm/other=? apps-vm/sshd=a login apps/docker={"telemetry.source":"k8s-logs"} apps/todo=one`
	check(want)
	// Also after a restart, only what is new.
	e.stop()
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
	// A refused page: the note about lines left out isn't one of them.
	c.refuse = "x"
	e.worker.output = map[string][]logLine{"loud": nil}
	for i := range 1000 {
		e.worker.output["loud"] = append(e.worker.output["loud"], logLine{Time: time.Now().UnixNano() + int64(i), Text: strings.Repeat("x", 2000)})
	}
	before := e.p.logsDropped.Load()
	e.collect(false)
	if n := e.p.logsDropped.Load() - before; n != 1000 {
		t.Errorf("counted %d of 1000", n)
	}
	e.p.logsDropped.Store(before)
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

// What the VM says now must not keep out what an honest one says later.
func TestLogsRecover(t *testing.T) {
	e, c := setupLogs(t)
	e.publish(anna, "todo")
	at := func(d time.Duration) int64 { return time.Now().Add(d).UnixNano() }
	e.worker.output[""] = []logLine{{Time: at(10 * 365 * 24 * time.Hour), Unit: "sshd", Text: "a lie"}}
	e.collect(true)
	e.worker.output[""] = []logLine{{Time: at(2 * logsAhead), Unit: "sshd", Text: "a login"}}
	e.collect(true)
	if !slices.Contains(c.got["apps-vm/sshd"], "a login") {
		t.Error(c.got)
	}

	c.refuse = "poison"
	e.worker.output["todo"] = []logLine{{Time: at(-3 * time.Second), Text: "poison"}}
	e.collect(false)
	e.worker.output["todo"] = append(e.worker.output["todo"], logLine{Time: at(0), Text: "after it"})
	e.collect(true)
	if got := strings.Join(c.got["apps/todo"], ","); got != "after it" || e.p.logsDropped.Load() != 1 {
		t.Errorf("%q, %d left out", got, e.p.logsDropped.Load())
	}

	// What is refused of one service costs the others nothing.
	e.worker.output[""] = []logLine{{Time: at(3 * logsAhead), Unit: "apps-caddy", Text: "poison"}, {Time: at(3 * logsAhead), Unit: "sshd", Text: "another login"}}
	e.collect(false)
	if !slices.Contains(c.got["apps-vm/sshd"], "another login") || e.p.logsDropped.Load() != 2 {
		t.Error(c.got, e.p.logsDropped.Load())
	}

	// Some were refused, and the collector says that they needn't come again.
	e.worker.output[""], c.some = nil, true
	e.worker.output["todo"] = []logLine{{Time: at(30 * time.Second), Text: "x"}, {Time: at(31 * time.Second), Text: "y"}, {Time: at(32 * time.Second), Text: "z"}}
	e.collect(true)
	if e.p.logsDropped.Load() != 4 {
		t.Error(e.p.logsDropped.Load())
	}
	c.some = false

	// Our own clock was wrong when the position was saved.
	e.p.db.Exec(`UPDATE log_positions SET position = $1 WHERE app = 'todo'`, at(1000*time.Hour))
	e.worker.output["todo"] = []logLine{{Time: at(0), Text: "still here"}}
	e.collect(true)
	if !slices.Contains(c.got["apps/todo"], "still here") {
		t.Error(c.got["apps/todo"])
	}
}

// An app can make Caddy log a lot. That must not cost a login its line.
func TestLogLimitIsPerService(t *testing.T) {
	e, c := setupLogs(t)
	now := time.Now().UnixNano()
	for i := range 4000 {
		e.worker.output[""] = append(e.worker.output[""], logLine{Time: now - 1e9 + int64(i), Unit: "apps-caddy", Text: "502"})
	}
	e.worker.output[""] = append(e.worker.output[""], logLine{Time: now, Unit: "sshd@7", Text: "a login"})
	for range 2 {
		e.collect(true)
	}
	if n := len(c.got["apps-vm/apps-caddy"]); n < logBurst || n >= 4000 || !slices.Contains(c.got["apps-vm/sshd"], "a login") {
		t.Error(n, c.got["apps-vm/sshd"])
	}
}
