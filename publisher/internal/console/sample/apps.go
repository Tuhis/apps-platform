package sample

import (
	"fmt"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func tile(name, kind, text string) console.Tile {
	t := console.Tile{Name: name, Link: "/apps/" + name, State: console.State{Kind: kind, Text: text}, Gray: text == "Not known"}
	if kind == "live" || kind == "building" {
		t.Open = "https://" + name + ".apps.example.com"
	}
	t.Sharers = &console.Sharers{}
	return t
}

func named(name, text string) console.Phrase {
	return console.Phrase{Name: name, Link: "/apps/" + name, Text: text}
}

func together(level, warning string) []console.SharedBar {
	return []console.SharedBar{
		{Meter: console.Meter{Name: "Memory", Value: "655 of 2048 MB", Limited: true, Percent: 31}, Shares: []console.Share{
			{Name: "chore-wheel", Text: "121 MB", Color: 1, X: "0.00%", Width: "5.91%"}, {Name: "plant-diary", Text: "438 MB", Color: 2, X: "5.91%", Width: "21.39%"}, {Name: "quiz-night", Text: "96 MB", Color: 3, X: "27.30%", Width: "4.69%"}}},
		{Meter: console.Meter{Name: "Disk space", Value: "26112 of 30720 MB", Limited: true, Percent: 85, Level: level, Warning: warning}, Shares: []console.Share{
			{Name: "chore-wheel", Text: "6144 MB", Color: 1, X: "0.00%", Width: "20.00%"}, {Name: "plant-diary", Text: "13824 MB", Color: 2, X: "20.00%", Width: "45.00%"}, {Name: "quiz-night", Text: "3072 MB", Color: 3, X: "65.00%", Width: "10.00%"},
			{Name: "trip-split", Text: "1536 MB", Color: 4, X: "75.00%", Width: "5.00%"}, {Text: "1536 MB", X: "80.00%", Width: "5.00%"}}},
	}
}

func init() {
	list := frame("Your apps", "apps")
	viewer := console.Frame{Brand: "ioio-vibe", Title: "Your apps", User: "robin", Current: "apps", Viewer: true}
	facts := []string{"To publish your own, ask the operator to make you a creator.", "Whoever publishes here can see your name and username, so that they can share an app with you. Their AI agents can find you by them. The apps you open get both too."}
	former := []string{"You can’t change these any more, but you can download their data and source."}
	theirs := func(name, by string) console.Tile {
		return console.Tile{Name: name, By: by, Link: "https://" + name + ".apps.example.com"}
	}
	down := func(name, by string) console.Tile {
		return console.Tile{Name: name, By: by, Gray: true, State: console.State{Kind: "unknown", Text: "Not running right now"}}
	}
	three := []console.Tile{theirs("bird-count", "sam"), theirs("pizza-poll", "robin"), theirs("song-swap", "robin")}
	some := &console.Shared{Tiles: three}
	alone := func(tiles ...console.Tile) *console.Shared { return &console.Shared{Tiles: tiles, Alone: true} }
	var many []console.Tile
	for i := range 30 {
		many = append(many, theirs(fmt.Sprintf("%s-%d", three[i%3].Name, i/3+1), three[i%3].By))
	}
	const cantTell = "Which apps you can open can’t be told right now."
	running := []console.Tile{tile("chore-wheel", "live", "Running"), tile("plant-diary", "live", "Running"), tile("quiz-night", "live", "Running"), tile("trip-split", "live", "Running")}
	say := func(text string) console.Say { return console.Say{Text: []console.Phrase{{Text: text}}} }

	add("apps", &console.Apps{Frame: list, Say: say("All four apps are running."), Tiles: running, More: true, Together: together("high", "close to the limit")})
	add("apps-passkey", &console.Apps{Frame: list, Say: say("All four apps are running."), Tiles: running, More: true, Passkey: true, Invites: &console.InvitesRow{Title: "Invite a friend", Text: "You can invite 2", Do: "Invite"}})
	add("apps-stopped", &console.Apps{Frame: list, More: true,
		Say: console.Say{Level: "bad", Text: []console.Phrase{named("trip-split", " crashed too often, so it was stopped."), {Text: "The other three are running."}},
			Help: []string{"Ask your agent to read its log and fix the cause. If the cause was elsewhere, such as a service that was down, it only has to be started again."}},
		Also:     []console.Also{{App: "plant-diary", Text: " ran out of memory in the last day, and started again by itself."}, {Text: "Your apps are close to their shared limit for disk space."}},
		Tiles:    []console.Tile{tile("chore-wheel", "building", "Building version 8"), running[1], running[2], tile("trip-split", "stopped", "Stopped after crashes")},
		Together: together("high", "close to the limit")})
	add("apps-two-stopped", &console.Apps{Frame: list,
		Say: console.Say{Level: "bad", Text: []console.Phrase{named("quiz-night", " and"), named("trip-split", " aren’t running, and they should be."), {Text: "The other three are running."}},
			Help: []string{"Ask your agent to read their logs, to fix the cause and to deploy them again. If that doesn’t help, tell the operator."}},
		Tiles: []console.Tile{tile("bird-count", "live", "Running"), running[0], running[1], tile("quiz-night", "stopped", "Stopped"), tile("trip-split", "stopped", "Not on the app server")}})
	add("apps-limit", &console.Apps{Frame: list, Say: console.Say{Level: "warn", Text: []console.Phrase{named("plant-diary", " ran out of memory in the last day, and started again by itself.")},
		Help: []string{"Memory runs out mostly when an app keeps a whole file or a growing list in memory. Your agent can look for that."}}, Tiles: running[:2], More: true})
	add("apps-server-away", &console.Apps{Frame: list, More: true,
		Say:   console.Say{Level: "warn", Text: []console.Phrase{{Text: "The app server doesn’t answer right now."}}, Help: []string{"Your apps may be away too. Nothing is lost, and there is nothing you need to do."}},
		Tiles: []console.Tile{tile("chore-wheel", "unknown", "Not known"), tile("plant-diary", "unknown", "Not known"), tile("quiz-night", "stopped", "Stopped by the operator")},
		Old:   []console.OldUse{{Name: "chore-wheel", Text: "Memory 121 of 512 MB, data 3.2 of 1024 MB", Age: "12 minutes ago"}, {Name: "plant-diary", Text: "Memory 438 of 512 MB, data 96 of 1024 MB", Age: "12 minutes ago"}}})
	add("apps-use-not-known", &console.Apps{Frame: list, Say: say("Both apps are running."), Tiles: running[:2], More: true, Unknown: console.Words{From: "The app server says", Text: "it hasn't looked yet"}})
	add("apps-new", &console.Apps{Frame: list, Say: console.Say{Text: []console.Phrase{named("song-swap", " is on its way.")}}, Tiles: []console.Tile{{Name: "song-swap", Link: "/apps/song-swap", State: console.State{Kind: "building", Text: "Building version 1"}}}, More: true})
	add("apps-shared", &console.Apps{Frame: list, Say: say("All four apps are running."), Tiles: running, More: true, Shared: some, Together: together("", "")})
	add("apps-shared-not-known", &console.Apps{Frame: list, Say: say("Both apps are running."), Tiles: running[:2], More: true, Shared: &console.Shared{Note: cantTell + " Try again in a few minutes."}})
	add("apps-former-creator", &console.Apps{Frame: viewer, Say: console.Say{Text: []console.Phrase{{Text: "Both apps are running."}}, Help: former}, Tiles: running[:2], Shared: some, Together: together("", ""), Facts: facts})
	add("apps-viewer", &console.Apps{Frame: viewer, Say: say("Three apps are shared with you."), Shared: alone(three...), Facts: facts})
	add("apps-viewer-stopped", &console.Apps{Frame: viewer, Say: say("Three apps are shared with you."), Shared: alone(three[0], down("pizza-poll", "robin"), three[2]), Facts: facts})
	add("apps-viewer-many", &console.Apps{Frame: viewer, Say: say("30 apps are shared with you."), Shared: alone(many...), Facts: facts})
	add("apps-viewer-none", &console.Apps{Frame: viewer, Say: console.Say{Text: []console.Phrase{{Text: "Nothing is shared with you yet."}}, Help: []string{"When someone here shares an app with you, it shows up on this page."}}, Facts: facts})
	add("apps-viewer-server-away", &console.Apps{Frame: viewer, Say: console.Say{Level: "warn", Text: []console.Phrase{{Text: "The app server doesn’t answer right now."}}, Help: []string{"The apps may be away too. Nothing is lost, and there is nothing you need to do."}}, Shared: alone(three...), Facts: facts})
	add("apps-viewer-not-known", &console.Apps{Frame: viewer, Say: console.Say{Level: "warn", Text: []console.Phrase{{Text: cantTell}}, Help: []string{"Try again in a few minutes."}}, Facts: facts})
	awful := []console.Tile{{Name: Awful, By: Awful, Link: "https://x.apps.example.com"}, down(Awful, Awful), theirs("a-name-with-as-many-letters-as-there-are", "someone-with-a-very-long-username"), theirs("x-1", "דנה")}
	add("awful-apps-viewer", &console.Apps{Frame: viewer, Say: say("Four apps are shared with you."), Shared: alone(awful...), Facts: facts})
	bad := console.State{Kind: "stopped", Text: "Stopped"}
	add("awful-apps", &console.Apps{Frame: console.Frame{Brand: "ioio-vibe", Title: "Your apps", User: Awful, Current: "apps"}, More: true,
		Say:      console.Say{Level: "bad", Text: []console.Phrase{{Name: Awful, Link: "/apps/x", Text: " and"}, {Name: Awful, Link: "/apps/y", Text: " aren’t running, and they should be."}}},
		Also:     []console.Also{{App: Awful, Text: " ran out of memory in the last day, and started again by itself."}},
		Tiles:    []console.Tile{{Name: Awful, Link: "/apps/x", State: bad}, {Name: Awful, Link: "/apps/y", Open: "https://y.apps.example.com", State: bad}},
		Shared:   &console.Shared{Tiles: awful, Note: Awful},
		Together: []console.SharedBar{{Meter: console.Meter{Name: "Memory", Value: "655 of 2048 MB", Limited: true, Percent: 31}, Shares: []console.Share{{Name: Awful, Text: "655 MB", Color: 1, X: "0.00%", Width: "31.98%"}}}},
		Unknown:  console.Words{From: "The app server says", Text: Awful}, Old: []console.OldUse{{Name: Awful, Text: "Memory 121 of 512 MB", Age: "2 hours ago"}}})

	add("connect", &console.Connect{Frame: frame("Your agent", "agent")})
	add("connect-no-apps", &console.Connect{Frame: list})
	first := frame("Your first app", "apps")
	guide := func(name string, g console.Guide) {
		g.Frame, g.Address = first, "https://apps.example.com"
		if g.Idea.Key == "" {
			g.Idea = console.IdeaOf("")
		}
		add("guide-"+name, &g)
	}
	guide("choose", console.Guide{Step: console.StepChoose})
	for _, a := range console.Agents {
		guide("connect-"+a.Key, console.Guide{Step: console.StepConnect, Agent: console.AgentOf(a.Key)})
		guide("ask-"+a.Key, console.Guide{Step: console.StepAsk, Agent: console.AgentOf(a.Key)})
	}
	guide("ask", console.Guide{Step: console.StepAsk, Idea: console.IdeaOf("own")})
	born := func(kind, text string) *console.Tile { t := tile("film-night", kind, text); return &t }
	guide("named", console.Guide{Step: console.StepOpen, App: born("unknown", "Nothing published yet")})
	guide("building", console.Guide{Step: console.StepOpen, Agent: console.AgentOf("claude-code"), App: born("building", "Building version 1")})
	guide("failed", console.Guide{Step: console.StepOpen, Failed: true, App: born("stopped", "No version has worked yet")})
	guide("live", console.Guide{Step: console.StepOpen, Live: true, App: born("live", "Running")})
	guide("shared", console.Guide{Step: console.StepChoose, Shared: some, Invites: &console.InvitesRow{Title: "Invite a friend", Text: "You can invite 2 more", Do: "Invite"}})
	guide("awful", console.Guide{Step: console.StepOpen, Live: true, App: &console.Tile{Name: Awful, Link: "/apps/x", Open: "https://x.apps.example.com", State: console.State{Kind: "live", Text: "Running"}}})
	invite := &console.InvitesRow{Title: "Invite a friend", Text: "You can invite 2 more", Do: "Invite"}
	add("apps-invites", &console.Apps{Frame: list, Say: say("All four apps are running."), Tiles: running, More: true, Shared: some, Invites: invite, Together: together("", "")})
	add("apps-invites-used", &console.Apps{Frame: list, Say: say("Both apps are running."), Tiles: running[:2], More: true, Invites: &console.InvitesRow{Title: "Your invites", Text: "None left. 2 friends joined", Do: "See"}})
	add("connect-invites", &console.Connect{Frame: list, Invites: invite})
	add("connect-shared", &console.Connect{Frame: list, Shared: some})
	add("connect-shared-many", &console.Connect{Frame: list, Shared: &console.Shared{Tiles: many, Note: "The app server doesn’t answer right now. The apps may be away too. Nothing is lost, and there is nothing you need to do."}})
}
