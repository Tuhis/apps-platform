package publisher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What apps and the VM's services write goes to a log collector, for the
// operator. The VM can't reach that itself, and what it says is only a claim:
// the labels come from here, and so does the limit.

const (
	logsEvery = 15 * time.Second   // each time, Docker reads up to 30 MB per app
	logPages  = 3                  // of one source, before the next gets its turn
	logsBack  = 6 * 24 * time.Hour // Loki refuses lines older than a week

	logsAhead = time.Minute // how far the VM's clock may be ahead

	maxLogLine = 16 << 10 // as in the worker

	// The limit for one app, and for each of the VM's services. A line costs one, and one more for each 256 bytes:
	// so 50 short lines a second, or 12 KB/s. It counts by the lines' own
	// times, so that catching up after an outage drops nothing.
	logRate  = 50
	logBurst = 60 * logRate
)

type logLine struct {
	Time int64
	Unit string
	Text string
}

type logPage struct {
	Lines []logLine
	More  bool
}

type logBudget struct {
	left float64
	at   int64
}

func (b *logBudget) take(l logLine) bool {
	if l.Time > b.at {
		b.left = min(logBurst, b.left+float64(l.Time-b.at)/1e9*logRate)
		b.at = l.Time
	}
	cost := float64(1 + len(l.Text)/256)
	if b.left < cost {
		return false
	}
	b.left -= cost
	return true
}

// logSource is an app in the cloud (what one prints at home stays there), or with an empty name the VM itself.
type logSource struct {
	app   string
	after int64
}

// CollectLogs runs until ctx ends. Without a collector it does nothing.
func (p *Publisher) CollectLogs(ctx context.Context) {
	if p.cfg.LogsURL == "" {
		return
	}
	for {
		if err := p.collectLogs(ctx); err == nil {
			p.logsAt.Store(time.Now().Unix())
		} else if ctx.Err() == nil {
			p.log.Warn("collecting logs", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(logsEvery):
		}
	}
}

// collectLogs collects from every source once. One that fails doesn't keep the
// others waiting.
func (p *Publisher) collectLogs(ctx context.Context) error {
	sources, err := p.logSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		for range logPages {
			more, e := p.collectPage(ctx, &s)
			if e != nil {
				err = errors.Join(err, fmt.Errorf("of %q: %w", s.app, e))
			}
			if e != nil || !more {
				break
			}
		}
	}
	return err
}

func (p *Publisher) logSources(ctx context.Context) ([]logSource, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name, coalesce(position, 0) FROM (SELECT '' AS name UNION ALL SELECT name FROM apps WHERE live > 0 AND deleted IS NULL AND computer IS NULL)
		LEFT JOIN log_positions ON app = name ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []logSource
	for rows.Next() {
		var s logSource
		if err := rows.Scan(&s.app, &s.after); err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	return all, rows.Err()
}

func (p *Publisher) collectPage(ctx context.Context, s *logSource) (more bool, err error) {
	now := time.Now()
	oldest, newest := now.Add(-logsBack).UnixNano(), now.Add(logsAhead).UnixNano()
	begin := max(s.after, oldest)
	if s.after > newest { // our own clock was wrong when it was saved
		begin = oldest
	}
	page, err := p.worker.output(ctx, s.app, begin)
	if s.app != "" && isStatus(err, http.StatusNotFound) {
		return false, nil // the next deployment brings it back
	} else if err != nil {
		return false, err
	}
	if len(page.Lines) == 0 {
		return false, nil
	}

	after := begin
	lines := map[string][]logLine{} // by service
	budgets := map[string]logBudget{}
	dropped := map[string]int{}
	for _, l := range page.Lines {
		// Never far past now: that would hide what comes until then.
		l.Time = min(max(l.Time, oldest), newest)
		after = max(after, l.Time)
		service := s.app
		if s.app == "" {
			service = vmService(l.Unit)
		}
		b, ok := budgets[service]
		if !ok {
			if b, ok = p.logBudgets[[2]string{s.app, service}]; !ok {
				b.left = logBurst
			}
		}
		if len(l.Text) > maxLogLine {
			l.Text = l.Text[:maxLogLine]
		}
		if b.take(l) {
			l.Text = clean(l.Text)
			lines[service] = append(lines[service], l)
		} else {
			dropped[service]++
		}
		budgets[service] = b
	}
	for service, n := range dropped {
		lines[service] = append(lines[service], logLine{Time: after, Text: fmt.Sprintf("[%d lines left out here: more than %d a second]", n, logRate)})
	}
	var refused error
	for service, all := range lines { // each on its own: a refusal is for all of a request
		n, err := p.sendLogs(ctx, s.app, service, all)
		if errors.Is(err, errRefused) {
			// The same again would be refused again, and hold up what comes after.
			// So go on, but as a failure: the collector may be refusing everything.
			refused = errors.Join(refused, err)
			if dropped[service] > 0 {
				n-- // the note above
			}
		} else if err != nil {
			return false, err
		}
		dropped[service] += n
	}
	// A crash before this sends the same again, and Loki keeps one of each.
	if _, err := p.db.ExecContext(ctx, `INSERT INTO log_positions (app, position) VALUES ($1, $2)
		ON CONFLICT (app) DO UPDATE SET position = excluded.position`, s.app, after); err != nil {
		return false, err
	}
	// Only now, or trying again would cost twice.
	for service, b := range budgets {
		p.logBudgets[[2]string{s.app, service}] = b
	}
	for _, n := range dropped {
		p.logsDropped.Add(int64(n))
	}
	s.after = after
	return page.More && after > begin, refused
}

// Each value is a stream of its own in Loki, so the VM doesn't get to make them
// up.
var vmServices = []string{"apps-worker", "apps-caddy", "apps-tls", "comin", "comin-prune", "docker", "sshd"}

func vmService(unit string) string {
	name, _, _ := strings.Cut(unit, "@") // sshd has a unit per connection
	if !slices.Contains(vmServices, name) {
		return "other"
	}
	return name
}

type otlpValue struct {
	S string `json:"stringValue"`
}

type otlpAttribute struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

type otlpRecord struct {
	Time string    `json:"timeUnixNano"`
	Body otlpValue `json:"body"`
}

var errRefused = errors.New("the log collector refused them")

// sendLogs returns once the collector has accepted them, and how many it
// didn't. An app's have the namespace "apps" and the VM's own "apps-vm", so an
// app called docker can't pass for Docker.
func (p *Publisher) sendLogs(ctx context.Context, app, service string, lines []logLine) (lost int, err error) {
	namespace := "apps"
	if app == "" {
		namespace = "apps-vm"
	}
	var records []otlpRecord
	for _, l := range lines {
		records = append(records, otlpRecord{strconv.FormatInt(l.Time, 10), otlpValue{l.Text}})
	}
	type object = map[string]any
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false) // or each < takes six bytes
	if err := enc.Encode(object{"resourceLogs": []object{{
		"resource":  object{"attributes": []otlpAttribute{{"service.name", otlpValue{service}}, {"service.namespace", otlpValue{namespace}}}},
		"scopeLogs": []object{{"logRecords": records}},
	}}}); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.LogsURL+"/v1/logs", &body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return len(lines), fmt.Errorf("%w: %s", errRefused, resp.Status)
	default:
		return 0, fmt.Errorf("the log collector answered %s", resp.Status)
	}
	var answer struct {
		PartialSuccess struct {
			RejectedLogRecords json.Number // OTLP writes it as a string
			ErrorMessage       string
		}
	}
	json.Unmarshal(b, &answer)
	if n, _ := answer.PartialSuccess.RejectedLogRecords.Int64(); n > 0 {
		p.log.Warn("the log collector refused some lines", "service", service, "lines", n, "err", answer.PartialSuccess.ErrorMessage)
		return int(n), nil
	}
	return 0, nil
}

// output is what an app wrote after a time, or with an empty name what the VM's
// own services did.
func (c *workerClient) output(ctx context.Context, app string, after int64) (*logPage, error) {
	path := "/v1/journal"
	if app != "" {
		path = "/v1/apps" + appPath(app) + "/output"
	}
	page := &logPage{}
	return page, c.call(ctx, 20*time.Second, http.MethodGet, fmt.Sprintf("%s?after=%d", path, after), nil, page)
}
