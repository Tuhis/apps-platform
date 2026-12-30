package publisher

import (
	"bytes"
	"context"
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

// What apps and the VM's services write goes to a log collector, for the
// operator. The VM can't reach that itself, and what it says is only a claim:
// the labels come from here, and so does the limit.

const (
	logsEvery = 15 * time.Second   // each time, Docker reads up to 30 MB per app
	logPages  = 3                  // of one source, before the next gets its turn
	logsBack  = 6 * 24 * time.Hour // Loki refuses lines older than a week

	logsAhead = time.Minute // how far the VM's clock may be ahead

	// The limit for one app. A line costs one, and one more for each 256 bytes:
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
	Lines  []logLine
	Cursor string
	More   bool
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

// logSource is an app, or with an empty name the VM itself.
type logSource struct{ app, position string }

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
	rows, err := p.db.QueryContext(ctx, `SELECT name, coalesce(position, '') FROM (SELECT '' AS name UNION ALL SELECT name FROM apps WHERE live > 0 AND deleted IS NULL)
		LEFT JOIN log_positions ON app = name ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []logSource
	for rows.Next() {
		var s logSource
		if err := rows.Scan(&s.app, &s.position); err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	return all, rows.Err()
}

func (p *Publisher) collectPage(ctx context.Context, s *logSource) (more bool, err error) {
	now := time.Now()
	oldest, newest := now.Add(-logsBack).UnixNano(), now.Add(logsAhead).UnixNano()
	var page *logPage
	position := s.position
	if s.app == "" {
		if page, err = p.worker.journal(ctx, s.position); err != nil {
			return false, err
		}
		if page.Cursor != "" {
			position = page.Cursor
		}
	} else {
		after, _ := strconv.ParseInt(s.position, 10, 64)
		after = max(after, oldest)
		if page, err = p.worker.output(ctx, s.app, after); isStatus(err, http.StatusNotFound) {
			return false, nil // the next deployment brings it back
		} else if err != nil {
			return false, err
		}
		// Never back, and never far past now: that would hide what comes until then.
		for _, l := range page.Lines {
			after = max(after, min(l.Time, newest))
		}
		position = strconv.FormatInt(after, 10)
	}
	if len(page.Lines) == 0 {
		return false, nil
	}

	budget, ok := p.logBudgets[s.app]
	if !ok {
		budget.left = logBurst
	}
	var kept []logLine
	dropped := 0
	for _, l := range page.Lines {
		l.Time = min(max(l.Time, oldest), newest)
		if !budget.take(l) {
			dropped++
			continue
		}
		l.Text = clean(l.Text)
		kept = append(kept, l)
	}
	if dropped > 0 {
		kept = append(kept, logLine{Time: min(max(page.Lines[len(page.Lines)-1].Time, oldest), newest),
			Unit: "apps-worker", Text: fmt.Sprintf("[%d lines left out here: more than %d a second]", dropped, logRate)})
	}
	if err := p.sendLogs(ctx, s.app, kept); err != nil {
		return false, err
	}
	// A crash before this sends the same again, and Loki keeps one of each.
	if _, err := p.db.ExecContext(ctx, `INSERT INTO log_positions (app, position) VALUES (?, ?)
		ON CONFLICT (app) DO UPDATE SET position = excluded.position`, s.app, position); err != nil {
		return false, err
	}
	p.logBudgets[s.app] = budget // only now: or trying again would cost twice
	p.logsDropped.Add(int64(dropped))
	more = page.More && position != s.position
	s.position = position
	return more, nil
}

// Each value is a stream of its own in Loki, so the VM doesn't get to make them
// up.
var vmServices = []string{"apps-worker", "apps-caddy", "apps-tls", "comin", "docker", "sshd"}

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

// sendLogs returns once the collector has accepted them. An app's have the
// namespace "apps" and the VM's own "apps-vm", so an app called docker can't
// pass for Docker.
func (p *Publisher) sendLogs(ctx context.Context, app string, lines []logLine) error {
	records := map[string][]otlpRecord{}
	for _, l := range lines {
		service := app
		if app == "" {
			service = vmService(l.Unit)
		}
		records[service] = append(records[service], otlpRecord{strconv.FormatInt(l.Time, 10), otlpValue{l.Text}})
	}
	namespace := "apps"
	if app == "" {
		namespace = "apps-vm"
	}
	type object = map[string]any
	var resources []object
	for service, r := range records {
		resources = append(resources, object{
			"resource":  object{"attributes": []otlpAttribute{{"service.name", otlpValue{service}}, {"service.namespace", otlpValue{namespace}}}},
			"scopeLogs": []object{{"logRecords": r}},
		})
	}
	body, err := json.Marshal(object{"resourceLogs": resources})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.LogsURL+"/v1/logs", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the log collector answered %s", resp.Status)
	}
	return nil
}

func (c *workerClient) output(ctx context.Context, app string, after int64) (*logPage, error) {
	page := &logPage{}
	return page, c.do(ctx, 20*time.Second, http.MethodGet, fmt.Sprintf("%s/output?after=%d", appPath(app), after), nil, page)
}

var cursorRE = regexp.MustCompile(`^[a-z0-9=;]{0,300}$`) // as in the worker

func (c *workerClient) journal(ctx context.Context, after string) (*logPage, error) {
	page := &logPage{}
	if err := c.call(ctx, 20*time.Second, http.MethodGet, "/v1/journal?after="+url.QueryEscape(after), nil, page); err != nil {
		return nil, err
	}
	if !cursorRE.MatchString(page.Cursor) {
		return nil, errors.New("the worker answered with a bad cursor")
	}
	return page, nil
}
