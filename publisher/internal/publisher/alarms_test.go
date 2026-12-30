package publisher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// alarmStream is the worker's end: what a test sends on it goes to whoever
// listens. "hang up" ends the stream, and "last: " does so after a line.
type alarmStream struct {
	lines  chan string
	after  chan string // what each listener asked for
	drills chan string
}

func (s *alarmStream) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if name, ok := strings.CutPrefix(r.URL.Path, "/v1/drill/"); ok {
		s.drills <- name
		fmt.Fprint(rw, `{"ok":true}`)
		return
	}
	s.after <- r.URL.Query().Get("after")
	rw.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case l := <-s.lines:
			if l == "hang up" {
				return
			}
			l, last := strings.CutPrefix(l, "last: ")
			fmt.Fprintln(rw, l)
			rw.(http.Flusher).Flush()
			if last { // or it could take a line that is for the next listener
				return
			}
		}
	}
}

func setupAlarms(t *testing.T) (*env, *alarmStream) {
	e := setup(t)
	s := &alarmStream{lines: make(chan string), after: make(chan string, 100), drills: make(chan string, 100)}
	e.worker.Lock()
	e.worker.alarms = s
	e.worker.Unlock()
	return e, s
}

// watch runs a job of the leader until stop, or the end of the test.
func (e *env) watch(job func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); job(ctx) }()
	stop = func() { cancel(); <-ended }
	e.t.Cleanup(stop)
	return stop
}

func (e *env) listen() (stop func()) {
	e.p.alarmRetry = 5 * time.Millisecond
	return e.watch(e.p.WatchAlarms)
}

func line(kind, program, cursor string) string {
	b, _ := json.Marshal(map[string]any{"kind": kind, "program": program, "detail": "parent=\"x\"", "cursor": cursor, "time": 1})
	return string(b)
}

func (e *env) alarmMetrics() string {
	e.t.Helper()
	var b strings.Builder
	if err := e.p.writeAlarmMetrics(e.t.Context(), &b); err != nil {
		e.t.Fatal(err)
	}
	return b.String()
}

func (e *env) open(kind string, n int) {
	e.t.Helper()
	e.waitFor(fmt.Sprintf("%d of %s", n, kind), func() bool {
		return strings.Contains(e.alarmMetrics(), fmt.Sprintf("apps_alarm_unacknowledged{kind=%q} %d\n", kind, n))
	})
}

func TestAnAlarmStaysUntilItIsAcknowledged(t *testing.T) {
	e, s := setupAlarms(t)
	c := &fakeCollector{got: map[string][]string{}}
	e.logsTo(c)
	stop := e.listen()
	if after := <-s.after; after != "" {
		t.Error(after)
	}
	e.open("program", 0)
	s.lines <- line("program", "/run/evil\x1b[31m\u202e", "s=1;i=1")
	e.open("program", 1)
	e.waitFor("Loki", func() bool { return len(c.lines("apps-vm/apps-alarm")) == 1 })
	if got := c.lines("apps-vm/apps-alarm")[0]; got != `alarm 1, program: /run/evil parent="x"` {
		t.Errorf("%q", got)
	}

	// A new stream goes on after the last alarm, and so does another publisher.
	s.lines <- "hang up"
	if after := <-s.after; after != "s=1;i=1" {
		t.Error(after)
	}
	stop()
	e.start()
	e.listen()
	if after := <-s.after; after != "s=1;i=1" {
		t.Error(after)
	}
	e.open("program", 1)

	got := e.admin("GET", "/alarms")
	wantText(t, got, "1  "+time.Now().UTC().Format("2006-01-02 "), "  program\n\nWhat the VM says, between", "\n/run/evil\nparent=\"x\"\n--- ")
	if got := e.admin("POST", "/alarm-ack/2"); !strings.Contains(got, "no open alarm 2") {
		t.Error(got)
	}
	if got := e.admin("POST", "/alarm-ack/1"); got != "done" {
		t.Error(got)
	}
	e.open("program", 0)
	if got := e.admin("POST", "/alarm-ack/1"); !strings.Contains(got, "no open alarm 1") {
		t.Error(got)
	}
	wantText(t, e.admin("GET", "/alarms"), "  program  acknowledged ")
}

// Whoever owns the VM writes what the publisher reads here.
func TestAHostileAlarmStream(t *testing.T) {
	e, s := setupAlarms(t)
	e.listen()
	<-s.after
	s.lines <- line("killed", "runsc", "s=1;i=1")
	e.open("killed", 1)
	for _, bad := range []string{"rubbish", `[1]`, `{"kind":7}`, `{"detail":"` + strings.Repeat("x", 5000) + `"}`} {
		s.lines <- "last: " + bad
		if after := <-s.after; after != "s=1;i=1" {
			t.Errorf("after %.20s: %s", bad, after)
		}
	}
	s.lines <- line("cleared\nkilled", "", "")
	e.open("other", 1)
	for range 50 {
		s.lines <- line("program", "/run/evil", "s=1;i=9")
	}
	e.waitFor("the flood", func() bool { return strings.Contains(e.admin("GET", "/alarms"), "program  and 49 more") })
	e.open("program", 1)
	e.open("killed", 1)

	// Slowly, up to a hundred stay open.
	if _, err := e.p.db.Exec(`INSERT INTO alarms (time, kind, detail) SELECT 1, 'lost', '' FROM generate_series(1, 100)`); err != nil {
		t.Fatal(err)
	}
	s.lines <- line("lost", "", "s=1;i=9")
	e.waitFor("the count", func() bool { return strings.Contains(e.admin("GET", "/alarms"), "lost  and 1 more") })
	e.open("lost", 100)
	if got := e.alarmMetrics(); strings.Contains(got, "evil") || strings.Contains(got, "cleared") {
		t.Error(got)
	}
	e.publish(anna, "todo") // all else goes on
}

func TestAlarmHeartbeat(t *testing.T) {
	e, s := setupAlarms(t)
	e.p.alarmsAlive.Store(5)
	e.listen()
	<-s.after
	const name = "apps_alarm_stream_last_heartbeat_timestamp_seconds "
	wantText(t, e.alarmMetrics(), name+"5\n")
	s.lines <- `{}`
	e.waitFor("a heartbeat", func() bool { return !strings.Contains(e.alarmMetrics(), name+"5\n") })
	e.p.leading.Store(false)
	if strings.Contains(e.alarmMetrics(), name) {
		t.Error("only the leader knows")
	}
	e.p.leading.Store(true)
}

func TestAlarmDrill(t *testing.T) {
	e, s := setupAlarms(t)
	e.listen()
	<-s.after
	if err := e.p.drill(t.Context()); err != nil {
		t.Fatal(err)
	}
	name := <-s.drills
	wantText(t, e.alarmMetrics(), "apps_alarm_last_drill_timestamp_seconds 0\n")
	// Not every failure means a new one at once.
	if err := e.p.drill(t.Context()); err != nil || len(s.drills) > 0 {
		t.Error(err, len(s.drills))
	}
	s.lines <- line("program", "/tmp/1/drill-"+name, "s=1;i=1")
	e.waitFor("the drill", func() bool {
		return !strings.Contains(e.alarmMetrics(), "apps_alarm_last_drill_timestamp_seconds 0\n")
	})
	e.open("program", 0)
	// Its name covers nothing else.
	s.lines <- line("program", "/tmp/2/drill-"+name, "s=1;i=2")
	e.open("program", 1)
	if err := e.p.drill(t.Context()); err != nil || len(s.drills) > 0 {
		t.Error("again on the same day", err)
	}

	// The operator's own test looks like the real thing.
	if _, err := e.p.db.Exec(`UPDATE alarms SET acknowledged = 1`); err != nil {
		t.Fatal(err)
	}
	wantText(t, e.admin("POST", "/alarm-test"), "done")
	s.lines <- line("program", "/tmp/3/drill-"+<-s.drills, "s=1;i=3")
	e.open("program", 1)
}
