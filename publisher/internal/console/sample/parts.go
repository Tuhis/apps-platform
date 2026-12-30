package sample

import (
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func parts(name, link, text string) *console.Parts {
	return &console.Parts{Frame: frame("Components", "apps"),
		Say: []console.Say{
			{Text: []console.Phrase{{Text: "All four apps are running."}}},
			{Level: "warn", Text: []console.Phrase{{Name: name, Link: link, Text: " ran out of memory."}}, Help: []string{"Your agent can look for that."}},
			{Level: "bad", Text: []console.Phrase{{Name: name, Link: link, Text: " is stopped."}, {Text: "The other three are running."}}, Help: []string{"Ask your agent to read its log.", "Or start it again."}},
		},
		Also: []console.Also{{App: name, Text: " ran out of memory, and started again by itself."}, {App: "quiz-night", Text: " still runs version 2."}},
		Tiles: []console.Tile{
			{Name: name, Link: link, Open: "https://plant-diary.apps.example.com", State: console.State{Kind: "live", Text: "Running"}},
			{Name: "quiz-night", Link: "/apps/quiz-night", State: console.State{Kind: "building", Text: "Building version 8"}},
			{Name: "trip-split", Link: "/apps/trip-split", State: console.State{Kind: "stopped", Text: "Stopped"}},
			{Name: "chore-wheel", Link: "/apps/chore-wheel", State: console.State{Kind: "unknown", Text: "Not known"}, Gray: true},
			{Name: "pizza-poll", Link: "https://pizza-poll.apps.example.com", Under: "by " + text},
		},
		Meters: []console.Meter{
			{Name: "Memory", Value: "438", Of: "of 512 MB", Limited: true, Percent: 86, Level: "high", Warning: "Close to the limit"},
			{Name: "Data", Value: "1,024", Of: "of 1,024 MB", Limited: true, Percent: 100, Level: "full", Warning: "At the limit"},
			{Name: "CPU", Value: "0.1", Of: "of 1 core", Limited: true, Percent: 10},
			{Name: "Disk space", Value: "300", Of: "MB"},
		},
		Words: console.Words{From: "The app server says", Text: text},
		When:  time.Date(2026, 12, 30, 19, 40, 0, 0, time.UTC)}
}

func init() {
	add("components", parts("plant-diary", "/apps/plant-diary", "alex"))
	add("awful-components", parts(Awful, "/apps/x", Awful))
}
