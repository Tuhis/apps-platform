package publisher

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The worker watches its VM for what looks like a breakout, and says so on a
// stream that the leader holds open. An alarm is stored at once and stays until
// the operator acknowledges it. So whoever takes the VM over can add false
// alarms, but can't take back a true one.

const (
	maxAlarmLine = 4 << 10
	// The worker gives a sign of life every five seconds.
	alarmSilence = 30 * time.Second

	// What comes faster, or on top of so many, is only counted.
	alarmEvery    = time.Minute
	maxOpenAlarms = 100
	keepAlarm     = 365 * 24 * time.Hour // once it is acknowledged

	drillEvery = 24 * time.Hour
	drillRetry = time.Hour
)

// The metrics have no other kinds, whatever the worker says.
var alarmKinds = []string{"program", "killed", "lost", "other"}

type alarmLine struct {
	Kind, Program, Detail, Cursor string
	Time                          int64 // in the VM, in nanoseconds
}

var cursorRE = regexp.MustCompile(`^s=[0-9a-f]{32};i=[0-9a-f]{1,16};b=[0-9a-f]{32};m=[0-9a-f]{1,16};t=([0-9a-f]{1,16});x=[0-9a-f]{1,16}$`)

// cursor is a place in the VM's journal, or "" if it makes no sense or is in the
// future. Going on from there would mean to hear of nothing.
func (l *alarmLine) cursor() string {
	m := cursorRE.FindStringSubmatch(l.Cursor)
	if m == nil {
		return ""
	}
	if at, err := strconv.ParseInt(m[1], 16, 64); err != nil || at > time.Now().Add(logsAhead).UnixMicro() {
		return ""
	}
	return l.Cursor
}

// WatchAlarms runs until ctx ends.
func (p *Publisher) WatchAlarms(ctx context.Context) {
	for {
		if err := p.listen(ctx); ctx.Err() == nil {
			p.log.Warn("listening for alarms", "err", err)
		}
		if !pause(ctx, p.alarmRetry) {
			return
		}
	}
}

// listen returns when the stream ends, and always with an error.
func (p *Publisher) listen(ctx context.Context) error {
	var saved string
	if err := p.db.QueryRowContext(ctx, `SELECT cursor FROM alarm_state`).Scan(&saved); err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	silent := time.AfterFunc(alarmSilence, func() { cancel(errors.New("the worker has gone silent")) })
	defer silent.Stop()
	stream, err := p.worker.alarms(ctx, saved)
	if saved != "" && isStatus(err, http.StatusBadRequest) {
		// The same again would be refused again. What came since is lost to us.
		if _, err := p.db.ExecContext(ctx, `UPDATE alarm_state SET cursor = ''`); err != nil {
			return err
		}
		return errors.Join(err, p.alarm(ctx, alarmLine{Kind: "other", Detail: "the worker refused to go on from where it was"}))
	}
	if err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	defer stream.Close()
	lines := bufio.NewScanner(stream)
	lines.Buffer(nil, maxAlarmLine)
	savedAt := time.Now()
	for lines.Scan() {
		var l alarmLine
		if err := json.Unmarshal(lines.Bytes(), &l); err != nil {
			return errors.New("the worker sent a line that makes no sense")
		}
		silent.Reset(alarmSilence)
		if l.Kind != "" {
			if err := p.alarm(ctx, l); err != nil {
				return err
			}
			continue
		}
		p.alarmsAlive.Store(time.Now().Unix())
		if c := l.cursor(); c != "" && time.Since(savedAt) > alarmSilence {
			if _, err := p.db.ExecContext(ctx, `UPDATE alarm_state SET cursor = $1`, c); err != nil {
				return err
			}
			savedAt = time.Now()
		}
	}
	return cmp.Or(context.Cause(ctx), lines.Err(), io.ErrUnexpectedEOF)
}

// alarm stores one. The database comes first: what follows may fail.
func (p *Publisher) alarm(ctx context.Context, l alarmLine) error {
	if !slices.Contains(alarmKinds, l.Kind) {
		l.Detail, l.Kind = "kind="+l.Kind+" "+l.Detail, "other"
	}
	l.Program, l.Detail, l.Cursor = clean(l.Program), clean(l.Detail), l.cursor()
	if l.Time != 0 {
		l.Detail = "at " + time.Unix(0, l.Time).UTC().Format(time.DateTime) + " UTC " + l.Detail
	}
	now := time.Now().Unix()
	var id int64 // 0 if it was only counted
	drill := false
	err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		id, drill = 0, false
		// Locks the row, in case another copy still thinks that it leads. The two can
		// then store the same alarm twice, a drill's too, but never lose one.
		var expected string
		if err := tx.QueryRowContext(ctx, `UPDATE alarm_state SET cursor = coalesce(nullif($1, ''), cursor) RETURNING drill`, l.Cursor).Scan(&expected); err != nil {
			return err
		}
		if expected != "" && l.Kind == "program" && strings.HasSuffix(l.Program, "/drill-"+expected) {
			drill = true // good for one: the name is no secret in the VM any more
			_, err := tx.ExecContext(ctx, `UPDATE alarm_state SET drill = '', drill_seen = $1`, now)
			return err
		}
		r, err := tx.ExecContext(ctx, `UPDATE alarms SET more = more + 1 WHERE id = (SELECT max(id) FROM alarms WHERE kind = $1 AND acknowledged IS NULL)
			AND (time > $2 OR (SELECT count(*) FROM alarms WHERE kind = $1 AND acknowledged IS NULL) >= $3)`, l.Kind, now-int64(alarmEvery.Seconds()), maxOpenAlarms)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n > 0 {
			return nil
		}
		return tx.QueryRowContext(ctx, `INSERT INTO alarms (time, kind, detail) VALUES ($1, $2, $3) RETURNING id`, now, l.Kind, strings.TrimSpace(l.Program+"\n"+l.Detail)).Scan(&id)
	})
	switch {
	case err != nil:
		return err
	case drill:
		p.log.Info("the drill raised its alarm")
		return nil
	case id == 0:
		pause(ctx, 10*time.Millisecond) // a flood waits in the VM
		return nil
	}
	p.log.Error("an alarm from the VM", "id", id, "kind", l.Kind)
	if p.cfg.LogsURL != "" {
		if _, err := p.sendLogs(ctx, "", "apps-alarm", []logLine{{Time: time.Now().UnixNano(), Text: fmt.Sprintf("alarm %d, %s: %s %s", id, l.Kind, l.Program, l.Detail)}}); err != nil {
			p.log.Warn("logging an alarm", "id", id, "err", err)
		}
	}
	return nil
}

// Drill makes the worker do something harmless once a day that must raise an
// alarm. If it does, only the time is kept. Otherwise a watch that no longer
// works would look like a quiet day.
func (p *Publisher) Drill(ctx context.Context) {
	for {
		if err := p.drill(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("starting the drill", "err", err)
		}
		if !pause(ctx, time.Minute) {
			return
		}
	}
}

func (p *Publisher) drill(ctx context.Context) error {
	name, now := drillName(), time.Now()
	r, err := p.db.ExecContext(ctx, `UPDATE alarm_state SET drill = $1, drill_tried = $2 WHERE drill_seen < $3 AND drill_tried < $4`,
		name, now.Unix(), now.Add(-drillEvery).Unix(), now.Add(-drillRetry).Unix())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil // not yet
	}
	return p.worker.drill(ctx, name)
}

func drillName() string { return strings.ToLower(rand.Text()) }

func (p *Publisher) alarmRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /alarms", func(rw http.ResponseWriter, r *http.Request) {
		text, err := p.alarms(r.Context())
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprint(rw, text)
	})
	mux.HandleFunc("POST /alarm-ack/{id}", func(rw http.ResponseWriter, r *http.Request) {
		more, err := p.acknowledge(context.WithoutCancel(r.Context()), operator, r.PathValue("id"), nil)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if more > 0 {
			fmt.Fprintf(rw, "done, with the %d that were counted with it. Compare that with what you saw\n", more)
			return
		}
		fmt.Fprintln(rw, "done")
	})
	mux.HandleFunc("POST /alarm-test", func(rw http.ResponseWriter, r *http.Request) {
		if err := p.testAlarm(r.Context(), operator); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		fmt.Fprintln(rw, "done. An alarm should follow at once: acknowledge it afterwards")
	})
}

// testAlarm is like the drill, but nobody expects it. So it goes all the way.
func (p *Publisher) testAlarm(ctx context.Context, by User) error {
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		return p.audit(ctx, tx, by, "", "alarm.tested", "", news(by, "is raising an alarm as a test"))
	}); err != nil {
		return err
	}
	return p.worker.drill(ctx, "test"+drillName())
}

type storedAlarm struct {
	id, time, more, acknowledged int64 // the last is 0 if it is open
	kind, detail                 string
}

// storedAlarms is what is open, and what was acknowledged lately, the newest
// first. Or one of them, whichever it is.
func (p *Publisher) storedAlarms(ctx context.Context, id int64) (all []storedAlarm, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, time, kind, detail, more, coalesce(acknowledged, 0) FROM alarms
		WHERE id = $1 OR $1 = 0 AND (acknowledged IS NULL OR id IN (SELECT id FROM alarms WHERE acknowledged IS NOT NULL ORDER BY id DESC LIMIT 20))
		ORDER BY acknowledged IS NOT NULL, id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a storedAlarm
		if err := rows.Scan(&a.id, &a.time, &a.kind, &a.detail, &a.more, &a.acknowledged); err != nil {
			return nil, err
		}
		all = append(all, a)
	}
	return all, rows.Err()
}

func (p *Publisher) alarms(ctx context.Context) (string, error) {
	all, err := p.storedAlarms(ctx, 0)
	if err != nil {
		return "", err
	}
	at := func(unix int64) string { return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04:05") + " UTC" }
	var b strings.Builder
	for _, a := range all {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "%d  %s  %s", a.id, at(a.time), a.kind)
		if a.more > 0 {
			fmt.Fprintf(&b, "  and %d more", a.more)
		}
		if a.acknowledged > 0 {
			fmt.Fprintf(&b, "  acknowledged %s", at(a.acknowledged))
		}
		b.WriteString(untrusted("What the VM says", a.detail))
	}
	if b.Len() == 0 {
		b.WriteString("No alarms.")
	}
	b.WriteString("\n")
	return b.String(), nil
}

func alarmNumber(id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n < 1 {
		return 0, refuse("an alarm's number is needed, as `admin alarms` shows it")
	}
	return n, nil
}

// acknowledge closes an alarm. With seen, it does so only if no more than that
// were counted with it.
func (p *Publisher) acknowledge(ctx context.Context, by User, id string, seen *int64) (more int64, err error) {
	n, err := alarmNumber(id)
	if err != nil {
		return 0, err
	}
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE alarms SET acknowledged = unixepoch() WHERE id = $1 AND acknowledged IS NULL RETURNING more`, n).Scan(&more)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse("there is no open alarm %d", n)
		} else if err != nil {
			return err
		}
		if seen != nil && more != *seen {
			return retry("More of this kind came meanwhile, so it is still open. Look again.")
		}
		return p.audit(ctx, tx, by, "", "alarm.acknowledged", fmt.Sprintf("alarm %d", n), news(by, "acknowledged alarm %d", n))
	})
	return more, err
}

// writeAlarmMetrics has every kind, so that a missing one means something. Any
// copy knows them, but only the leader hears the stream.
func (p *Publisher) writeAlarmMetrics(ctx context.Context, w io.Writer) error {
	open := map[string]int64{}
	rows, err := p.db.QueryContext(ctx, `SELECT kind, count(*) FROM alarms WHERE acknowledged IS NULL GROUP BY kind`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var n int64
		if err := rows.Scan(&kind, &n); err != nil {
			return err
		}
		open[kind] = n
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var drilled int64
	if err := p.db.QueryRowContext(ctx, `SELECT drill_seen FROM alarm_state`).Scan(&drilled); err != nil {
		return err
	}
	fmt.Fprint(w, "# HELP apps_alarm_unacknowledged Alarms from the VM that the operator hasn't acknowledged.\n# TYPE apps_alarm_unacknowledged gauge\n")
	for _, kind := range alarmKinds {
		fmt.Fprintf(w, "apps_alarm_unacknowledged{kind=%q} %d\n", kind, open[kind])
	}
	fmt.Fprintf(w, "# HELP apps_alarm_last_drill_timestamp_seconds When a drill last raised its alarm, or 0.\n# TYPE apps_alarm_last_drill_timestamp_seconds gauge\napps_alarm_last_drill_timestamp_seconds %d\n", drilled)
	if p.leading.Load() {
		fmt.Fprintf(w, "# HELP apps_alarm_stream_last_heartbeat_timestamp_seconds When the worker's stream of alarms last gave a sign of life, or when this copy began to lead.\n# TYPE apps_alarm_stream_last_heartbeat_timestamp_seconds gauge\napps_alarm_stream_last_heartbeat_timestamp_seconds %d\n", p.alarmsAlive.Load())
	}
	return nil
}

// alarms opens the stream of what came after a cursor.
func (c *workerClient) alarms(ctx context.Context, after string) (io.ReadCloser, error) {
	path := "/v1/alarms"
	if after != "" {
		path += "?after=" + url.QueryEscape(after)
	}
	return c.stream(ctx, path)
}

func (c *workerClient) drill(ctx context.Context, name string) error {
	return c.call(ctx, 20*time.Second, http.MethodPost, "/v1/drill/"+url.PathEscape(name), nil, nil)
}
