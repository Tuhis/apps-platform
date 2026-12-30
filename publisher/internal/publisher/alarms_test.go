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
	refuse int // so many listeners
}

func (s *alarmStream) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if name, ok := strings.CutPrefix(r.URL.Path, "/v1/drill/"); ok {
		s.drills <- name
		fmt.Fprint(rw, `{"ok":true}`)
		return
	}
	s.after <- r.URL.Query().Get("after")
	if s.refuse > 0 {
		s.refuse--
		rw.WriteHeader(400)
		return
	}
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

// cursor is the n-th place in a journal, of now.
func cursor(n int) string { return cursorAt(n, time.Now()) }

func cursorAt(n int, at time.Time) string {
	return fmt.Sprintf("s=%032x;i=%x;b=%032x;m=1f;t=%x;x=2e", 1, n, 2, at.UnixMicro())
}

func line(kind, program, cursor string) string {
	b, _ := json.Marshal(map[string]any{"kind": kind, "program": program, "detail": "parent=\"x\"", "cursor": cursor, "time": 1700000000000000001})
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

func (e *env) openAlarms(kind string, n int) {
	e.t.Helper()
	e.waitFor(fmt.Sprintf("%d of %s", n, kind), func() bool {
		return strings.Contains(e.alarmMetrics(), fmt.Sprintf("apps_alarm_unacknowledged{kind=%q} %d\n", kind, n))
	})
}

func TestAnAlarmStaysUntilItIsAcknowledged(t *testing.T) {
	e, s := setupAlarms(t)
	c := &fakeCollector{got: map[string][]string{}}
	e.logsTo(c)
	first := cursor(1)
	stop := e.listen()
	if after := <-s.after; after != "" {
		t.Error(after)
	}
	e.openAlarms("program", 0)
	s.lines <- line("program", "/run/evil\x1b[31m\u202e", first)
	e.openAlarms("program", 1)
	e.waitFor("Loki", func() bool { return len(c.lines("apps-vm/apps-alarm")) == 1 })
	if got := c.lines("apps-vm/apps-alarm")[0]; got != `alarm 1, program: /run/evil at 2023-11-14 22:13:20 UTC parent="x"` {
		t.Errorf("%q", got)
	}

	// A new stream goes on after the last alarm, and so does another publisher.
	s.lines <- "hang up"
	if after := <-s.after; after != first {
		t.Error(after)
	}
	stop()
	e.start()
	e.listen()
	if after := <-s.after; after != first {
		t.Error(after)
	}
	e.openAlarms("program", 1)

	got := e.admin("GET", "/alarms")
	wantText(t, got, "1  "+time.Now().UTC().Format("2006-01-02 "), "  program\n\nWhat the VM says, between", "\n/run/evil\nat 2023-11-14 22:13:20 UTC parent=\"x\"\n--- ")
	if got := e.admin("POST", "/alarm-ack/2"); !strings.Contains(got, "no open alarm 2") {
		t.Error(got)
	}
	if got := e.admin("POST", "/alarm-ack/1"); got != "done" {
		t.Error(got)
	}
	e.openAlarms("program", 0)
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
	first := cursor(1)
	s.lines <- line("killed", "runsc", first)
	e.openAlarms("killed", 1)
	for _, bad := range []string{"rubbish", `[1]`, `{"kind":7}`, `{"detail":"` + strings.Repeat("x", 5000) + `"}`} {
		s.lines <- "last: " + bad
		if after := <-s.after; after != first {
			t.Errorf("after %.20s: %s", bad, after)
		}
	}
	s.lines <- line("cleared\nkilled", "", "")
	e.openAlarms("other", 1)
	for range 50 {
		s.lines <- line("program", "/run/evil", cursor(9))
	}
	e.waitFor("the flood", func() bool { return strings.Contains(e.admin("GET", "/alarms"), "program  and 49 more") })
	e.openAlarms("program", 1)
	e.openAlarms("killed", 1)

	// Nor does it move the place to go on from to where nothing comes.
	for _, bad := range []string{"--file=x", "s=1;i=1", cursorAt(3, time.Now().Add(time.Hour)), strings.Replace(cursor(3), "t=", "t=fffffff", 1)} {
		s.lines <- "last: " + line("program", "/run/evil", bad)
		if after := <-s.after; !strings.Contains(after, ";i=9;") {
			t.Errorf("after %s: %s", bad, after)
		}
	}

	// Slowly, up to a hundred stay open.
	if _, err := e.p.db.Exec(`INSERT INTO alarms (time, kind, detail) SELECT 1, 'lost', '' FROM generate_series(1, 100)`); err != nil {
		t.Fatal(err)
	}
	s.lines <- line("lost", "", cursor(9))
	e.waitFor("the count", func() bool { return strings.Contains(e.admin("GET", "/alarms"), "lost  and 1 more") })
	e.openAlarms("lost", 100)
	if got := e.alarmMetrics(); strings.Contains(got, "evil") || strings.Contains(got, "cleared") {
		t.Error(got)
	}
	if got := e.admin("GET", "/alarms"); !strings.Contains(got, "\n1  ") && !strings.HasPrefix(got, "1  ") {
		t.Error("the first alarm isn't shown any more")
	}
	if got := e.admin("POST", "/alarm-ack/3"); !strings.HasPrefix(got, "done, with the 53 that") {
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
	s.lines <- line("program", "/tmp/1/drill-"+name, cursor(1))
	e.waitFor("the drill", func() bool {
		return !strings.Contains(e.alarmMetrics(), "apps_alarm_last_drill_timestamp_seconds 0\n")
	})
	e.openAlarms("program", 0)
	// Its name covers nothing else.
	s.lines <- line("program", "/tmp/2/drill-"+name, cursor(2))
	e.openAlarms("program", 1)
	if err := e.p.drill(t.Context()); err != nil || len(s.drills) > 0 {
		t.Error("again on the same day", err)
	}

	// The operator's own test looks like the real thing.
	if _, err := e.p.db.Exec(`UPDATE alarms SET acknowledged = 1`); err != nil {
		t.Fatal(err)
	}
	wantText(t, e.admin("POST", "/alarm-test"), "done")
	s.lines <- line("program", "/tmp/3/drill-"+<-s.drills, cursor(3))
	e.openAlarms("program", 1)
}

// Such as after a hostile one, or one whose journal is another's.
func TestAWorkerThatRefusesTheCursor(t *testing.T) {
	e, s := setupAlarms(t)
	s.refuse = 1
	if _, err := e.p.db.Exec(`UPDATE alarm_state SET cursor = 'nonsense'`); err != nil {
		t.Fatal(err)
	}
	e.listen()
	if after := <-s.after; after != "nonsense" {
		t.Error(after)
	}
	if after := <-s.after; after != "" {
		t.Error(after)
	}
	e.openAlarms("other", 1)
}
