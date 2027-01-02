package publisher

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// An app's page.

func (p *Publisher) showApp(rw http.ResponseWriter, r *http.Request, u User, viewer bool, d *appPageData) error {
	f, err := p.frame(r.Context(), u, d.Name, "apps")
	if err != nil {
		return err
	}
	if d.Panel != nil { // which isn't loaded again under one's hands
		f.Title = "Who can open " + d.Name
	} else if f.Follow, err = p.following(r.Context(), "/apps/"+url.PathEscape(d.Name)+"/state", []Status{d.Status}, nil, nil); err != nil {
		return err
	}
	lastDay, err := p.hitsSince(r.Context(), d.Name, time.Now().Add(-24*time.Hour).Unix())
	if err != nil {
		return err
	}
	pg := &console.App{Frame: f, Name: d.Name, State: d.withVersion(), Former: viewer, Panel: d.panel(lastDay, viewer), Data: d.Live != 0,
		// The operator has to release it first.
		Fixed: d.Stopped || viewer}
	if d.Panel == nil { // or the panel has said it
		pg.Notice = notice(rw, r, d.Name)
	}
	if d.runs() {
		pg.Open = d.URL
	}
	pg.Server = "app server"
	if d.home != nil {
		pg.Server, pg.Computer, pg.Opens = "computer "+d.home.name, d.home.name, d.home.opens(d.Name, "It")
	}
	showUse(pg, d.Page, d.Use != nil)
	if pg.Panel != nil { // which has said it already
		pg.Help = slices.DeleteFunc(pg.Help, func(s string) bool {
			return slices.Contains(pg.Panel.Help, s) || pg.Panel.Send != "" && s == curly(eventKinds["crashes"].help)
		})
	}
	if pg.Share = d.Panel; !viewer {
		pg.Sharers = d.Shared.sharers()
	}
	pg.Everyone = d.Shared.Everyone
	for _, g := range d.Shared.Guests {
		pg.Guests = append(pg.Guests, g.Called())
	}
	pg.NotYet = d.Shared.notInForce(untilLooked)
	switch pg.Secrets = d.Secrets; {
	case d.State == workerAway:
		pg.NoSecrets = d.where("Not known while the app server doesn’t answer.")
	case d.Stopped: // also if the app server is away
		pg.NoSecrets = d.where("None that the app server tells of.")
	default:
		pg.NoSecrets = "None. When the app needs one, your agent gives you a link to enter it."
	}
	if pg.NotThere = curly(d.where(d.SecretsNote)); d.sealed && d.Away {
		pg.NotThere = d.where("The app server doesn’t answer, so the app may not have the newest of these yet.")
	}
	if d.SecretsError != "" {
		pg.NotOpened = console.Words{From: d.where("The app server says"), Text: d.SecretsError}
	}
	for _, v := range d.Recent {
		shown := console.Version{Number: v.Version.Version, State: d.stateOf(v.Version), Time: v.Created, Source: v.Source, Back: !viewer && d.canGoBackTo(v.Version)}
		if v.State == "failed" {
			shown.Failed = console.Words{From: "What went wrong", Text: v.Error}
		}
		pg.Versions = append(pg.Versions, shown)
	}
	p.show(rw, http.StatusOK, pg)
	return nil
}

// withVersion is the state, and which version it is about.
func (s *Status) withVersion() console.State {
	state := s.shown()
	switch {
	case s.Live == 0:
	case state.Kind != "building":
		state.Text += fmt.Sprintf(", version %d", s.Live)
	case s.runs():
		state.Text += fmt.Sprintf(". Version %d still runs", s.Live)
	}
	return state
}

// panel is what is wrong with an app, on its own page.
func (s *Status) panel(lastDay []Event, viewer bool) *console.Say {
	t := s.trouble(lastDay)
	if s.home != nil && s.home.cutOff {
		say := &console.Say{Level: "bad", Text: []console.Phrase{{Text: "The computer " + s.home.name + " was cut off."}}}
		if say.Help = []string{"Nobody can open this app any more, and it can’t be changed. What it has saved is still on the computer. Delete the app here when you no longer need its name."}; viewer {
			say.Help = []string{"Nobody can open this app any more."}
		}
		return say
	}
	if t == nil && s.State == workerAway && s.home != nil {
		return &console.Say{Level: "warn", Text: []console.Phrase{{Text: "The computer " + s.home.name + " doesn’t answer."}},
			Help: []string{awaySince(s.home) + " The app is back when the computer is on and connected. Until then it can’t be changed, and what stands here is from before."}}
	}
	if t == nil && s.State == workerAway {
		say := &console.Say{Level: "warn", Text: []console.Phrase{{Text: "The app server doesn’t answer right now."}},
			Help: []string{"So nobody can say how this app is, and it can’t be changed. What stands here is from before. Try again in a few minutes."}}
		if s.sealed {
			say.Help = []string{"So nobody can say how this app is, and only its secrets can be changed. The rest of what stands here is from before. Try again in a few minutes."}
		}
		return say
	}
	if t == nil {
		return nil
	}
	say := &console.Say{Level: t.Level, Text: []console.Phrase{{Text: "It" + curly(t.Text)}}}
	if !viewer { // what to do is for who can
		say.Help = []string{curly(t.Help)}
		if t.Rank == troubleCrashed && s.State == crashed {
			say.Send, say.Do = "/apps/"+url.PathEscape(s.Name)+"/start", "Start it again"
		}
	}
	return say
}

func (s *Status) stateOf(v Version) string {
	switch {
	case v.State == "failed":
		return "didn’t work"
	case v.State == "queued":
		return "waits for its turn"
	case v.State == "building":
		return "being built"
	case v.State == "starting":
		return "starting"
	case v.Version != s.Live:
		return ""
	case s.runs():
		return "running"
	case s.shown().Kind == "stopped":
		return "stopped"
	}
	return "" // nobody knows
}

// showUse is about the app's use and limits. now says that the worker told it
// just now, and not the history.
func showUse(pg *console.App, use *appUsePage, now bool) {
	held := false // the history doesn't have it
	for _, b := range use.Bars {
		pg.Meters = append(pg.Meters, asMeter(b))
		held = held || now && b.Name == "CPU" && b.Limited
	}
	if held {
		pg.Meters = append(pg.Meters, console.Meter{Name: "Held back by CPU", Value: fmt.Sprintf("%d\u00a0%%", use.HeldBack), Of: "of the last hour", Limited: true, Percent: use.HeldBack})
	}
	pg.IOWait, pg.Age, pg.Old, pg.Missing, pg.MayAsk = use.IOWait, use.Age, use.Old, use.Missing, use.MayAsk
	pg.Why = console.Words{From: "The " + pg.Server + " says", Text: use.Why}
	pg.Month = use.Span.Days > 1
	for _, c := range use.Charts {
		pg.Charts = append(pg.Charts, asChart(c))
		pg.Hit = pg.Hit || len(c.Marks) > 0
	}
	for _, row := range use.Table {
		pg.Table = append(pg.Table, console.UseRow(row))
	}
	for _, e := range use.Events {
		pg.Events = append(pg.Events, console.Event{Time: e.Time(), Text: e.String()})
	}
	for _, help := range use.Help {
		pg.Help = append(pg.Help, curly(help))
	}
}

func asMeter(b bar) console.Meter {
	value, of, _ := strings.Cut(b.Text, " ") // "438 of 512 MB", or "438 MB"
	return console.Meter{Name: b.Name, Value: value, Of: of, Limited: b.Limited, Percent: b.Percent, Level: b.Level, Warning: capital(b.Warning())}
}

// markLabels is what stands beside a chart's only mark.
var markLabels = map[string]string{"memory": "Ran out of memory", "data": "Full"}

func asChart(c chart) console.Chart {
	places := func(all []tick) (some []console.Place) {
		for _, t := range all {
			some = append(some, console.Place{X: t.At, Y: t.Down, Width: t.Width, Text: t.Text})
		}
		return some
	}
	shown := console.Chart{ID: c.ID, Title: c.Title, Summary: c.Summary, Large: c.ID == "memory", Highest: c.Highest, Mean: c.Mean, Area: below(c.Highest), Limit: c.Limit,
		Levels: places(c.Levels), Times: places(c.Ticks), Points: places(c.Columns), Marks: places(c.Marks)}
	if len(shown.Marks) == 1 && markLabels[c.ID] != "" {
		var x float64
		fmt.Sscanf(shown.Marks[0].X, "%f", &x)
		shown.Label = &console.Place{X: shown.Marks[0].X, Y: shown.Marks[0].Y, Text: markLabels[c.ID], Left: x > 50}
	}
	return shown
}

// below closes each part of a line down to zero, so that a gap stays one.
func below(line string) string {
	var b strings.Builder
	for part := range strings.SplitSeq(line, "M") {
		if part == "" {
			continue
		}
		first, _, _ := strings.Cut(part, " ")
		last, _, _ := strings.Cut(part[strings.LastIndex(part, "L")+1:], " ") // the first, if it is alone
		fmt.Fprintf(&b, "M%sL%s 1000L%s 1000Z", part, last, first)
	}
	return b.String()
}
