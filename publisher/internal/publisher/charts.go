package publisher

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The charts are SVG in the page. The console allows no scripts and no inline
// styles, so positions are attributes, and console.css has the rest.

// bar is how much of a limit is used. Without a limit it is only words.
type bar struct {
	Name    string
	Text    string
	Percent int64 // 0 to 100
	Limited bool
	Level   string // "", "high" or "full"
}

func newBar(name, text string, used, limit int64) bar {
	b := bar{Name: name, Text: text, Limited: limit > 0}
	if limit <= 0 {
		return b
	}
	b.Percent = min(100*used/limit, 100)
	switch {
	case b.Percent >= 99:
		b.Level = "full"
	case b.Percent >= 80:
		b.Level = "high"
	}
	return b
}

func (b bar) Warning() string {
	return map[string]string{"high": "close to the limit", "full": "at the limit"}[b.Level]
}

func ofCores(milli, limit int64) string {
	if limit == 0 {
		return cores(milli)
	}
	return strings.TrimSuffix(strings.TrimSuffix(cores(milli), "s"), " core") + " of " + cores(limit)
}

func (a *AppUse) memoryBar() bar {
	return newBar("Memory", ofLimit(a.Memory, a.Limits.MemoryMB), a.Memory, a.Limits.MemoryMB<<20)
}
func (a *AppUse) dataBar() bar {
	return newBar("Data", ofLimit(a.Data, a.Limits.DataMB), a.Data, a.Limits.DataMB<<20)
}
func (a *AppUse) cpuBar() bar {
	return newBar("CPU", ofCores(a.MilliCPU, a.Limits.MilliCPU), a.MilliCPU, a.Limits.MilliCPU)
}

// share is one app's part of what a person's apps use together.
type share struct {
	Name     string // empty for what is left of deleted apps
	Text     string
	Color    int
	X, Width string // percent
}

type sharedBar struct {
	bar
	Shares []share
}

func newSharedBar(name string, used, limitMB int64, apps []Status, of func(*AppUse) int64) sharedBar {
	s := sharedBar{bar: newBar(name, ofLimit(used, limitMB), used, limitMB<<20)}
	whole := float64(max(used, limitMB<<20, 1))
	x := 0.0
	add := func(name string, n int64, color int) {
		width := 100 * float64(n) / whole
		s.Shares = append(s.Shares, share{name, inMB(n) + " MB", color, percent(x), percent(width)})
		x += width
	}
	rest := used
	for i, a := range apps {
		if a.Use != nil {
			add(a.Name, of(a.Use), i%maxApps+1)
			rest -= of(a.Use)
		}
	}
	if rest >= 1<<20 {
		add("", rest, 0)
	}
	return s
}

func percent(f float64) string { return fmt.Sprintf("%.2f%%", f) }

// span is the time that the charts cover.
type span struct {
	Days  int
	from  int64
	step  int64 // of a point, in seconds
	count int64
	row   int64 // of the table
	tick  int64 // on the axis
}

func newSpan(days string, now time.Time) span {
	s := span{Days: 1, step: 600, count: 144, row: 3600, tick: 6 * 3600}
	if days == "30" {
		s = span{Days: 30, step: 4 * 3600, count: 180, row: 24 * 3600, tick: 6 * 24 * 3600}
	}
	s.from = (now.Unix()/s.step + 1 - s.count) * s.step
	return s
}

func (s span) x(t int64) float64 { return float64(t-s.from) / float64(s.count*s.step) }

func (s span) label(t int64) string {
	at := time.Unix(t, 0).UTC()
	if s.Days > 1 || t%86400 == 0 {
		return at.Format("2 Jan")
	}
	return at.Format("15:04")
}

type chart struct {
	ID, Title      string
	Summary        string // the same in words
	Highest, Mean  string // paths, in thousandths of the plot
	Limit          string
	Levels, Ticks  []tick
	Marks, Columns []tick
}

// tick is a place on an axis, a mark, or a column to point at.
type tick struct {
	At, Width string
	Y         int64  // in pixels
	Down      string // the same as Y, in percent of the plot: the new console has plots of two sizes
	Text      string
}

// Where the plot is in the drawing, as in console.html.
const (
	plotTop    = 8
	plotHeight = 140
	lineHeight = 14
)

// draw makes the chart of one thing. What isn't in points is a gap.
func (s span) draw(id, title string, points []point, of func(point) measured, show func(int64) string, hits []Event, atHit func(Event) int64) chart {
	c := chart{ID: id, Title: title}
	if len(points) == 0 {
		return c
	}
	var top, limit, highest, when, sum int64
	for _, o := range points {
		m := of(o)
		top, limit = max(top, m.Highest, m.Limit), m.Limit
		if m.Highest >= highest {
			highest, when = m.Highest, o.Time
		}
		sum += m.Average
	}
	for _, e := range hits {
		top = max(top, atHit(e))
	}
	scale := limit
	if scale == 0 {
		scale = max(top, 1)
	}
	room := float64(max(top, 1)) * 1.05
	y := func(v int64) float64 { return 1 - float64(v)/room }
	pixels := func(v int64) int64 { return plotTop + int64(plotHeight*y(v)) }
	down := func(v int64) string { return percent(100 * y(v)) }
	path := func(v func(measured) int64) string {
		var b strings.Builder
		for i, o := range points {
			// The line breaks where nothing was measured. A point alone is a dot.
			draw := "L"
			if i == 0 || o.Time-points[i-1].Time > s.step {
				draw = "M"
			}
			x, y := 1000*s.x(o.Time+s.step/2), 1000*y(v(of(o)))
			fmt.Fprintf(&b, "%s%.1f %.1f", draw, x, y)
			if draw == "M" {
				b.WriteString("h0")
			}
		}
		return b.String()
	}
	c.Highest, c.Mean = path(func(m measured) int64 { return m.Highest }), path(func(m measured) int64 { return m.Average })
	c.Levels = []tick{{Y: pixels(scale), Down: down(scale), Text: show(scale)}}
	for _, v := range []int64{0, scale / 2} { // unless a low limit leaves no room
		if at := pixels(v); !slices.ContainsFunc(c.Levels, func(t tick) bool { return max(at-t.Y, t.Y-at) < lineHeight }) {
			c.Levels = append(c.Levels, tick{Y: at, Down: down(v), Text: show(v)})
		}
	}
	if limit > 0 {
		var b strings.Builder
		var last int64
		for i, o := range points {
			if l := of(o).Limit; l != last && l > 0 { // the operator changed it
				if at := 1000 * y(l); i == 0 {
					fmt.Fprintf(&b, "M0 %.1f", at)
				} else if x := 1000 * s.x(o.Time); last == 0 {
					fmt.Fprintf(&b, "M%.1f %.1f", x, at)
				} else {
					fmt.Fprintf(&b, "H%.1fV%.1f", x, at)
				}
				last = l
			}
		}
		c.Limit = b.String() + "H1000"
	}
	for t := (s.from/s.tick + 1) * s.tick; t < s.from+s.count*s.step; t += s.tick {
		if x := s.x(t); x > 0.05 && x < 0.95 { // the text would be cut
			c.Ticks = append(c.Ticks, tick{At: percent(100 * x), Text: s.label(t)})
		}
	}
	width := percent(100 / float64(s.count))
	for _, o := range points {
		m := of(o)
		c.Columns = append(c.Columns, tick{At: percent(100 * s.x(o.Time)), Width: width,
			Text: fmt.Sprintf("%s: highest %s, average %s", time.Unix(o.Time, 0).UTC().Format(timeFormat), show(m.Highest), show(m.Average))})
	}
	// One mark for a point, however often it was hit.
	times := map[int64]int{}
	for _, e := range hits {
		times[e.At/s.step]++
	}
	for _, e := range hits {
		n := times[e.At/s.step]
		if delete(times, e.At/s.step); n == 0 || e.At < s.from || s.x(e.At) > 1 {
			continue
		}
		text := e.Time().UTC().Format(timeFormat) + ": " + e.String()
		if n > 1 {
			text += fmt.Sprintf(", and %d more around then", n-1)
		}
		c.Marks = append(c.Marks, tick{At: percent(100 * s.x(e.At)), Y: pixels(atHit(e)), Down: down(atHit(e)), Text: text})
	}

	c.Summary = fmt.Sprintf("Highest %s, on %s. Average %s.", show(highest), time.Unix(when, 0).UTC().Format("2 Jan at 15:04 UTC"), show(sum/int64(len(points))))
	if limit > 0 {
		c.Summary += " The limit is " + show(limit) + "."
	}
	if len(c.Marks) > 0 {
		c.Summary += " The app hit it, at the marks."
	}
	return c
}

// missing says for how long nothing was measured since the first point.
func (s span) missing(points []point) string {
	if len(points) == 0 {
		return ""
	}
	last := s.from + (s.count-1)*s.step
	n := (last-points[0].Time)/s.step - int64(len(points))
	if points[len(points)-1].Time == last { // or it is yet to come
		n++
	}
	if n <= 0 {
		return ""
	}
	return "Where a line is broken, nothing was measured: " + roughly(time.Duration(n*s.step)*time.Second) + " in all."
}

func roughly(d time.Duration) string {
	n, unit := int(d.Minutes()), "minute"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d.Hours()/24), "day"
	case d >= 2*time.Hour:
		n, unit = int(d.Hours()), "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// useRow is a line of the table that has the charts' numbers.
type useRow struct{ Time, Memory, CPU, Data string }

func (s span) table(points []point) (rows []useRow) {
	for i := 0; i < len(points); {
		t := points[i].Time / s.row * s.row
		var m, c, d measured
		n := int64(0)
		for ; i < len(points) && points[i].Time < t+s.row; i++ {
			for to, from := range map[*measured]measured{&m: points[i].Memory, &c: points[i].CPU, &d: points[i].Data} {
				to.Highest, to.Average = max(to.Highest, from.Highest), to.Average+from.Average
			}
			n++
		}
		at := time.Unix(t, 0).UTC().Format("2 Jan 15:04")
		if s.Days > 1 {
			at = s.label(t)
		}
		cell := func(m measured, show func(int64) string) string {
			return show(m.Highest) + " (" + show(m.Average/n) + ")"
		}
		rows = append(rows, useRow{at, cell(m, showBytes), cell(c, cores), cell(d, showBytes)})
	}
	slices.Reverse(rows)
	return rows
}

func showBytes(n int64) string { return inMB(n) + " MB" }

// appUsePage is the part of an app's page about its use and limits.
type appUsePage struct {
	Bars []bar
	HeldBack,
	IOWait int64 // percent
	Why     string // there is nothing newer, in the worker's words
	Age     string
	Old     bool
	Span    span
	Charts  []chart
	Missing string
	Table   []useRow
	Events  []Event
	Help    []string
	MayAsk  bool // for more
}

// maxShownEvents is for the page. The charts mark the others.
const maxShownEvents = 10

func (p *Publisher) appUse(ctx context.Context, app string, live *AppUse, days string, viewer bool) (*appUsePage, error) {
	now := time.Now()
	g := &appUsePage{Span: newSpan(days, now)}
	use, at := live, now
	if use == nil {
		var err error
		if use, at, err = p.lastUse(ctx, app); err != nil {
			return nil, err
		}
	}
	if use != nil {
		g.Bars = []bar{use.memoryBar(), use.cpuBar(), use.dataBar()}
		g.HeldBack, g.IOWait = int64(100*use.HeldBack+0.5), int64(100*use.IOWait+0.5)
		g.Age, g.Old = "less than a minute old", now.Sub(at) > pointEvery
		if now.Sub(at) >= time.Minute {
			g.Age = roughly(now.Sub(at)) + " old"
		}
	}
	points, err := p.history(ctx, app, g.Span.from, g.Span.step)
	if err != nil {
		return nil, err
	}
	hits, err := p.hitsSince(ctx, app, now.Add(-keepPoints).Unix())
	if err != nil {
		return nil, err
	}
	of := func(kinds ...string) (some []Event) {
		for _, e := range hits {
			if slices.Contains(kinds, e.Kind) {
				some = append(some, e)
			}
		}
		return some
	}
	mb := func(e Event) int64 { return e.Value << 20 }
	if len(points) > 0 {
		s := g.Span
		g.Charts = []chart{
			s.draw("memory", "Memory", points, func(o point) measured { o.Memory.Limit <<= 20; return o.Memory }, showBytes, of("memory"), mb),
			s.draw("cpu", "CPU", points, func(o point) measured { return o.CPU }, cores, nil, nil),
			s.draw("data", "Data", points, func(o point) measured { o.Data.Limit <<= 20; return o.Data }, showBytes, of("data"), mb),
		}
		g.Missing, g.Table = s.missing(points), s.table(points)
	}
	g.Events = hits[:min(len(hits), maxShownEvents)]
	for _, e := range g.Events {
		k := eventKinds[e.Kind]
		if viewer { // it is for who can change the app
			break
		}
		if g.MayAsk = g.MayAsk || k.limit != ""; !slices.Contains(g.Help, k.help) {
			g.Help = append(g.Help, k.help)
		}
	}
	return g, nil
}

type appRow struct {
	Status
	URL  string
	Bars []bar
	Hit  string // the limits it hit in the last day
	Old  string // how old the bars are, if that isn't now
}

type appList struct {
	Why      string // there is no use, in the worker's words
	Apps     []appRow
	Together []sharedBar
}

func (p *Publisher) appList(ctx context.Context, u User) (*appList, error) {
	apps, together, err := p.Apps(ctx, u)
	if err != nil {
		return nil, err
	}
	l := &appList{}
	if together != nil && together.Why != "" {
		l.Why = together.Why
	} else if together != nil {
		l.Together = []sharedBar{
			newSharedBar("Memory", together.Memory, together.Limits.MemoryMB, apps, func(a *AppUse) int64 { return a.Memory }),
			newSharedBar("Disk space", together.Disk, together.Limits.DiskMB, apps, func(a *AppUse) int64 { return a.Disk }),
		}
	}
	for _, a := range apps {
		row := appRow{Status: a, URL: p.appURL(a.Name)}
		use := a.Use
		if use == nil {
			var at time.Time
			if use, at, err = p.lastUse(ctx, a.Name); err != nil {
				return nil, err
			} else if use != nil {
				row.Old = roughly(time.Since(at)) + " ago"
			}
		}
		if use != nil {
			row.Bars = []bar{use.memoryBar(), use.dataBar()}
		}
		hits, err := p.hitsSince(ctx, a.Name, time.Now().Add(-24*time.Hour).Unix())
		if err != nil {
			return nil, err
		}
		var what []string
		for _, e := range hits {
			if limit := eventKinds[e.Kind].limit; limit != "" && !slices.Contains(what, limit) {
				what = append(what, limit)
			}
		}
		row.Hit = strings.Join(what, ", ")
		l.Apps = append(l.Apps, row)
	}
	return l, nil
}
