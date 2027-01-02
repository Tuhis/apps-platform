package sample

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

var noon = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return noon.Add(-time.Duration(n) * 26 * time.Hour) }

func init() {
	add("app", hit(144))
	month := hit(24)
	month.Month, month.Panel = true, nil
	for i := range month.Charts {
		for j, day := range []string{"5 Nov", "11 Nov", "17 Nov", "23 Nov", "29 Nov"} {
			month.Charts[i].Times = append(month.Charts[i].Times[:j:j], console.Place{X: fmt.Sprintf("%d%%", 8+20*j), Text: day})
		}
	}
	add("app-30-days", month)

	fresh := app("quiz-night", "building", "Version 1 waits for its turn")
	fresh.Open, fresh.Meters, fresh.Charts, fresh.Table, fresh.Secrets, fresh.Data = "", nil, nil, nil, nil, false
	fresh.Versions = []console.Version{{Number: 1, State: "waits for its turn", Time: noon, Source: true}}
	add("app-first-build", fresh)

	empty := app("song-swap", "unknown", "Nothing published yet")
	empty.Open, empty.Meters, empty.Charts, empty.Table, empty.Secrets, empty.Data, empty.Versions = "", nil, nil, nil, nil, false, nil
	add("app-without-versions", empty)

	building := app("plant-diary", "building", "Building version 13. Version 12 still runs")
	building.Versions = append([]console.Version{{Number: 13, State: "being built", Time: noon, Source: true}}, building.Versions...)
	add("app-building", building)

	away := app("chore-wheel", "unknown", "Not known, version 12")
	away.Panel = &console.Say{Level: "warn", Text: []console.Phrase{{Text: "The app server doesn’t answer right now."}},
		Help: []string{"So nobody can say how this app is, and it can’t be changed. What stands here is from before. Try again in a few minutes."}}
	away.Open, away.Meters, away.Old, away.Age, away.Secrets, away.NoSecrets = "", away.Meters[:3], true, "3 hours old", nil, "Not known while the app server doesn’t answer."
	away.Missing = "Where a line is broken, nothing was measured: 3 hours in all."
	away.Versions[0].State, away.Versions[1].Back, away.Versions[3].Back = "", false, false
	add("app-server-away", away)

	stopped := app("bird-count", "stopped", "Stopped by the operator, version 12")
	stopped.Panel = &console.Say{Level: "bad", Text: []console.Phrase{{Text: "It was stopped by the operator."}},
		Help: []string{"Nobody can open it, and it can’t be changed until the operator releases it. Ask them why."}}
	stopped.Open, stopped.Fixed, stopped.Versions[0].State = "", true, "stopped"
	stopped.Versions[1].Back, stopped.Versions[3].Back = false, false
	add("app-stopped-by-the-operator", stopped)

	add("app-crashed", crashed())

	silent := app("pizza-poll", "live", "Running, version 12")
	silent.Meters, silent.Charts, silent.Table = nil, nil, nil
	silent.Why = console.Words{From: "The app server says", Text: "the worker hasn't looked yet"}
	silent.Notice = "WEATHER_API_KEY is set."
	add("app-without-numbers", silent)

	unsent := hit(24)
	unsent.NotThere = "The app server doesn’t have the newest secrets yet. They are sent again by themselves."
	unsent.NotOpened = console.Words{From: "The app server says", Text: "the key 0123456789abcdef isn't here"}
	add("app-with-unsent-secrets", unsent)

	former := hit(24)
	former.Versions[1].Back, former.Versions[3].Back = false, false
	former.Sharers, former.Former, former.Fixed, former.Help, former.MayAsk, former.Panel.Help = nil, true, true, nil, false, nil
	add("app-of-a-former-creator", former)

	awful := hit(24)
	awful.User, awful.Name, awful.Title, awful.Secrets = Awful, Awful, Awful, []string{"A" + strings.Repeat("_VERY_LONG_NAME", 4)}
	awful.Why = console.Words{From: "The app server says", Text: Awful}
	awful.Versions[2].Failed.Text = Awful + "\n" + Awful
	add("awful-app", awful)
}

// app is one that is well. Its charts have few points, as the browser tests look
// at each: only the first sample has as many as a real day.
func app(name, kind, state string) *console.App {
	return appWith(24, name, kind, state)
}

func appWith(points int, name, kind, state string) *console.App {
	a := &console.App{Frame: frame(name, "apps"), Name: name, Open: "https://" + name + ".example.com", State: console.State{Kind: kind, Text: state}, Age: "less than a minute old", Data: true, Server: "app server",
		Meters: []console.Meter{{Name: "Memory", Value: "238", Of: "of 512 MB", Limited: true, Percent: 46}, {Name: "CPU", Value: "0.1", Of: "of 1 core", Limited: true, Percent: 10},
			{Name: "Data", Value: "212", Of: "of 1024 MB", Limited: true, Percent: 20}, {Name: "Held back by CPU", Value: "2\u00a0%", Of: "of the last hour", Limited: true, Percent: 2}},
		Secrets: []string{"MAIL_PASSWORD", "WEATHER_API_KEY"}, Guests: []string{"ben", "kaarina-from-next-door"},
		Sharers: &console.Sharers{Guests: []console.Guest{{ID: "id-ben", Full: "Ben Ahlgren", Name: "ben"}, {ID: "id-kaarina", Full: "Kaarina Mäkinen", Name: "kaarina-from-next-door"}}},
		Versions: []console.Version{{Number: 12, State: "running", Time: daysAgo(2), Source: true}, {Number: 11, Time: daysAgo(3), Source: true, Back: true},
			{Number: 10, State: "didn’t work", Time: daysAgo(4), Source: true, Failed: console.Words{From: "What went wrong", Text: "the app didn't answer on port 8080 within 30 seconds"}},
			{Number: 9, Time: daysAgo(9), Back: true}}}
	a.Charts = []console.Chart{
		plot(points, "memory", "Memory", 512, " MB", func(x float64) float64 { return 200 + 120*x + 15*math.Sin(40*x) }),
		plot(points, "cpu", "CPU", 1, " core", func(x float64) float64 { return 0.1 + 0.5*math.Pow(math.Sin(15*x), 20) }),
		plot(points, "data", "Data", 1024, " MB", func(x float64) float64 { return 190 + 22*x }),
	}
	for i := range 24 {
		a.Table = append(a.Table, console.UseRow{Time: noon.Add(-time.Duration(i) * time.Hour).Format("2 Jan 15:04"), Memory: "238 MB (211 MB)", CPU: "0.6 cores (0.12 cores)", Data: "212 MB (212 MB)"})
	}
	return a
}

// hit is an app that ran out of memory in the last day.
func hit(points int) *console.App {
	a := appWith(points, "plant-diary", "live", "Running, version 12")
	a.Panel = &console.Say{Level: "warn", Text: []console.Phrase{{Text: "It ran out of memory in the last day, and started again by itself."}},
		Help: []string{"Memory runs out mostly when an app keeps a whole file or a growing list in memory. Your agent can look for that."}}
	a.Meters[0] = console.Meter{Name: "Memory", Value: "438", Of: "of 512 MB", Limited: true, Percent: 85, Level: "high", Warning: "Close to the limit"}
	m := &a.Charts[0]
	m.Marks = []console.Place{{X: "79.51%", Y: "4.76%", Text: "2026-12-03 07:04 UTC: Ran out of memory (512 MB)"}}
	m.Label = &console.Place{X: "79.51%", Y: "4.76%", Text: "Ran out of memory", Left: true}
	m.Summary = "Highest 512 MB, on 3 Dec at 07:00 UTC. Average 271 MB. The limit is 512 MB. The app hit it, at the marks."
	a.Hit, a.MayAsk = true, true
	a.Events = []console.Event{{Time: noon.Add(-5 * time.Hour), Text: "Ran out of memory (512 MB)"}, {Time: noon.Add(-60 * time.Hour), Text: "Ended by itself, with exit code 1"}}
	a.Help = []string{"When an app ends by itself, its log says why. Ask your agent to read it."}
	return a
}

func crashed() *console.App {
	a := app("trip-split", "stopped", "Stopped after crashes, version 12")
	a.Panel = &console.Say{Level: "bad", Text: []console.Phrase{{Text: "It crashed too often, so it was stopped."}},
		Help: []string{"Ask your agent to read its log and fix the cause. If the cause was elsewhere, such as a service that was down, it only has to be started again."},
		Send: "/apps/trip-split/start", Do: "Start it again"}
	a.Open, a.Versions[0].State = "", "stopped"
	a.Events = []console.Event{{Time: noon, Text: "Stopped after 10 crashes in an hour"}}
	return a
}

// plot draws a day, with a gap of three hours.
func plot(n int, id, title string, limit float64, unit string, use func(x float64) float64) console.Chart {
	c := console.Chart{ID: id, Title: title, Large: id == "memory", Limit: "M0 47.6H1000", Summary: fmt.Sprintf("Highest %.3g%s, on 3 Dec at 11:50 UTC. Average %.3g%s. The limit is %g%s.", use(1), unit, use(0.5), unit, limit, unit)}
	y := func(v float64) float64 { return 1000 * (1 - v/limit/1.05) }
	for _, v := range []float64{limit, 0, limit / 2} {
		c.Levels = append(c.Levels, console.Place{Y: fmt.Sprintf("%.2f%%", y(v)/10), Text: fmt.Sprintf("%g%s", v, unit)})
	}
	for i, at := range []string{"18:00", "4 Dec", "06:00", "12:00"} {
		c.Times = append(c.Times, console.Place{X: fmt.Sprintf("%d%%", 20+25*i), Text: at})
	}
	gap, after := n*5/18, n*7/18+n/72
	start, last := 0.0, 0.0
	for i := range n {
		x := float64(i) / float64(n)
		if i >= gap && i < after {
			continue
		}
		c.Points = append(c.Points, console.Place{X: fmt.Sprintf("%.2f%%", 100*x), Width: fmt.Sprintf("%.2f%%", 100/float64(n)), Text: fmt.Sprintf("Point %d: highest %.3g%s, average %.3g%s", i, use(x), unit, 0.8*use(x), unit)})
		at, how := 1000*x+500/float64(n), "L"
		if i == 0 || i == after {
			if i > 0 {
				c.Area += fmt.Sprintf("L%.1f 1000L%.1f 1000Z", last, start)
			}
			start, how = at, "M"
		}
		high := use(x)
		if id == "memory" && i == n*114/144 {
			high = limit
		}
		c.Highest += fmt.Sprintf("%s%.1f %.1f", how, at, y(high))
		c.Mean += fmt.Sprintf("%s%.1f %.1f", how, at, y(0.8*use(x)))
		c.Area += fmt.Sprintf("%s%.1f %.1f", how, at, y(high))
		last = at
	}
	c.Area += fmt.Sprintf("L%.1f 1000L%.1f 1000Z", last, start)
	return c
}
