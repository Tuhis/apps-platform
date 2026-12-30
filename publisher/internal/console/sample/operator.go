package sample

import (
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

var (
	live     = console.State{Kind: "live", Text: "Running"}
	building = console.State{Kind: "building", Text: "Building version 8"}
	stopped  = console.State{Kind: "stopped", Text: "Stopped by the operator"}
	downNow  = console.State{Kind: "stopped", Text: "Stopped after crashes"}
	unknown  = console.State{Kind: "unknown", Text: "Not known"}
	morning  = time.Date(2026, 12, 9, 8, 15, 0, 0, time.UTC)
)

func operates(title, tab string) console.OperatorFrame {
	f := frame("Operator: "+title, "operator")
	f.Operator = true
	return console.OperatorFrame{Frame: f, Tab: tab}
}

func text(s ...string) (all []console.Phrase) {
	for _, t := range s {
		all = append(all, console.Phrase{Text: t})
	}
	return all
}

func who(name, role, apps string) console.OperatorWho {
	return console.OperatorWho{Name: name, ID: "0b0b0b0b-0000-4000-8000-0000000000" + map[string]string{"alex": "0a", "sam": "0b", "robin": "0c", "mika": "0d", "toni": "0e"}[name], Role: role, Apps: apps, First: morning}
}

func facts(s ...string) (all []console.OperatorFact) {
	for _, t := range s {
		all = append(all, console.OperatorFact{Text: text(t)})
	}
	return all
}

const notified = "The operator’s phone gets a notification, as for every change made here."

func init() {
	apps := []console.OperatorApp{{Name: "bird-count", State: live, By: "sam", Use: "Memory 61 of 512 MB"}, {Name: "chore-wheel", State: building, By: "alex", Use: "Memory 121 of 512 MB"}, {Name: "pizza-poll", State: stopped, By: "robin", Use: "Memory 0 of 512 MB"},
		{Name: "plant-diary", State: live, By: "alex", Use: "Memory 438 of 512 MB"}, {Name: "quiz-night", State: live, By: "alex", Use: "Memory 96 of 512 MB"}, {Name: "song-swap", State: live, By: "robin", Use: "Memory 210 of 1024 MB"}, {Name: "trip-split", State: downNow, By: "alex", Use: "Memory 0 of 512 MB"}}
	add("operator-apps", &console.OperatorApps{OperatorFrame: operates("apps", "apps"), Say: console.Say{Text: text("Seven apps from three people.", "Two are stopped.")}, Apps: apps})
	add("operator-apps-strangers", &console.OperatorApps{OperatorFrame: operates("apps", "apps"), Say: console.Say{Text: text("One app from one person.", "One is missing on the app server."), Help: []string{"Repairs can bring back what the app server has lost."}},
		Apps: []console.OperatorApp{{Name: "bird-count", State: console.State{Kind: "stopped", Text: "Not on the app server"}, By: "sam", Use: ""}}, Strangers: []console.OperatorStranger{{Name: "old-poll", Valid: true}, {Name: "What is THIS", Valid: false}}, More: 3})
	add("operator-apps-away", &console.OperatorApps{OperatorFrame: operates("apps", "apps"), Say: console.Say{Level: "warn", Text: text("Two apps from two people.", "The app server doesn’t answer."), Help: []string{"So how they are isn’t known now. Changes that need it don’t work until it is back."}},
		Apps: []console.OperatorApp{{Name: "bird-count", State: unknown, By: "sam", Use: ""}, {Name: "song-swap", State: unknown, By: "robin", Use: ""}}})
	add("operator-apps-none", &console.OperatorApps{OperatorFrame: operates("apps", "apps"), Say: console.Say{Text: text("No apps yet.")}})

	limits := []console.OperatorLimit{{Name: "Memory", Value: "512 MB", Notes: []string{"Uses 61 MB, at most 88 MB in the last hour."}}, {Name: "CPU", Value: "1 core", Notes: []string{"Uses 0.01 cores."}},
		{Name: "Data", Value: "5120 MB", Own: true, Since: morning, Notes: []string{"Uses 1.5 MB."}}}
	sam := who("sam", "Creator", "One app.")
	add("operator-app", &console.OperatorOne{OperatorFrame: operates("bird-count", "apps"), App: "bird-count", State: live, Version: 5, Owner: sam, Limits: limits})
	add("operator-app-stopped", &console.OperatorOne{OperatorFrame: operates("bird-count", "apps"), App: "bird-count", State: stopped, Owner: sam, Stopped: true, Limits: []console.OperatorLimit{{Name: "Memory", Value: "Not known"}, {Name: "CPU", Value: "Not known"},
		{Name: "Data", Value: "5120 MB", Own: true, Notes: []string{"The app server gets it with the next deployment."}}}, Why: console.Words{From: "There are no numbers now. The app server says", Text: "the worker hasn't looked yet"}})
	add("operator-app-stranger", &console.OperatorOne{OperatorFrame: operates("old-poll", "apps"), App: "old-poll", State: live, Stranger: true})

	mika, robin, toni, alex := who("mika", "No role", "No apps."), who("robin", "Creator", "Two apps."), who("toni", "Viewer", "No apps."), who("alex", "Creator", "Four apps.")
	alex.Operator = true
	never := console.OperatorWho{ID: "0b0b0b0b-0000-4000-8000-00000000000f", Role: "Viewer", Apps: "No apps."}
	add("operator-people", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: []console.Phrase{{Name: "mika", Text: " is waiting for a role."}}}, People: []console.OperatorWho{mika, alex, robin, sam, toni, never}})
	add("operator-people-nobody-waits", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: text("One person.", "Nobody is waiting for a role.")}, People: []console.OperatorWho{alex}})
	together := []console.OperatorLimit{{Name: "Memory", Value: "4096 MB", Own: true, Since: morning, Notes: []string{"They use 271 MB."}}, {Name: "Disk space", Value: "30720 MB", Notes: []string{"They use 700 MB."}}}
	add("operator-person", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: robin, Limits: together, Apps: []console.OperatorApp{{Name: "pizza-poll", State: stopped, By: "", Use: "Memory 0 of 512 MB"}, {Name: "song-swap", State: live, By: "", Use: "Memory 210 of 1024 MB"}}})
	never.Role = "No role"
	add("operator-person-never-here", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: never})

	change := func(tab, back string) console.OperatorChange {
		return console.OperatorChange{OperatorFrame: operates("change", tab), Back: back}
	}
	roles := change("people", "/operator/people/mika")
	roles.Who, roles.Heading, roles.Button = &mika, []console.Phrase{{Text: "What may"}, {Name: "mika", Text: " do?"}}, text("Give this role")
	roles.Choices = []console.OperatorChoice{{Value: "viewer", Name: "Viewer", Text: "Open apps", Chosen: true}, {Value: "creator", Name: "Creator", Text: "Also run code here", Chosen: false}, {Value: "none", Name: "Nothing", Text: "Sign in only", Chosen: false}}
	roles.Facts = append([]console.OperatorFact{{Text: text("With nothing, they can’t download copies of their apps’ data and source either."), Mind: true}}, facts("It counts from the next request.", notified)...)
	add("operator-role", &roles)

	op := change("people", "/operator/people/sam")
	op.Who, op.Heading, op.On, op.Danger, op.Button = &sam, []console.Phrase{{Text: "Make"}, {Name: "sam", Text: " an operator?"}}, "on", true, text("Make them an operator")
	op.Lines = [][]console.Phrase{text("An operator can do everything on these pages: give and take roles, change limits, stop and delete anyone’s apps, and make others an operator or take that from them, also from you.")}
	op.Type, op.Error, op.Facts = "Type their name, or their ID, to go on", "That is neither their name nor their ID, so nothing is changed.", facts("It counts from the next request.", notified)
	add("operator-make-operator", &op)

	lim := change("apps", "/operator/apps/bird-count")
	lim.App, lim.Heading, lim.Button, lim.Other = "bird-count", text("What may it use?"), text("Change the limits"), "Back to everyone’s defaults"
	lim.Lines = [][]console.Phrase{text("A field that stays empty changes nothing.")}
	lim.Fields = []console.OperatorField{{Name: "memory", Label: "Memory, in MB", Now: "Now 512 MB, everyone’s default"}, {Name: "cpu", Label: "CPU, in thousandths of a core", Now: "Now 1 core, everyone’s default"}, {Name: "data", Label: "Data, in MB", Now: "Now 5120 MB"}}
	lim.Facts = facts("They last through new versions and a rebuild.", notified)
	add("operator-limits", &lim)

	del := change("apps", "/operator/apps/bird-count")
	del.App, del.Heading, del.Button, del.Danger, del.Type = "bird-count", []console.Phrase{{Text: "Delete"}, {Name: "bird-count", Text: "?"}}, []console.Phrase{{Text: "Delete"}, {Name: "bird-count"}}, true, "Type bird-count to delete it"
	del.Lines = [][]console.Phrase{{{Text: "Its versions, data and secrets go with it."}, {Text: "It belongs to"}, {Name: "sam", Text: ", who isn’t asked."}}}
	del.Facts = append([]console.OperatorFact{{Text: text("Its data can still be brought back for 14 days, on the app server."), Mind: true}}, facts(notified)...)
	add("operator-delete", &del)

	notes := []console.OperatorNote{
		{ID: 12, Title: "Something is missing", By: "sam", ByID: sam.ID, App: "bird-count", Was: "Version 5 worked then, and the newest was 5", Time: morning, Words: console.Words{From: "The agent says", Text: "The person wants a daily summary at 7:00. Nothing here can start an app’s task at a set time.\n\nClient: some-agent/1.2"}},
		{ID: 11, Title: "Unclear instruction", By: "robin", ByID: robin.ID, Time: morning, Words: console.Words{From: "The agent says", Text: "It isn’t said whether a rollback also brings back removed secrets."}}}
	add("operator-notes", &console.OperatorNotes{OperatorFrame: operates("notes", "notes"), Say: console.Say{Text: text("Two notes from agents.")}, Notes: notes, More: 2})
	add("operator-notes-none", &console.OperatorNotes{OperatorFrame: operates("notes", "notes"), Say: console.Say{Text: text("No notes from agents."), Help: []string{"Agents write here when the platform itself gets in their way."}}})
	cl := change("notes", "/operator/notes")
	cl.Note, cl.Heading, cl.Button, cl.Lines = &notes[0], text("Close this note?"), text("Close and remove"), [][]console.Phrase{text("It is removed for good. Its agent isn’t told.")}
	add("operator-close-note", &cl)

	add("operator-repairs", &console.OperatorRepairs{OperatorFrame: operates("repairs", "repairs"), Say: console.Say{Text: text("Nothing to repair."), Help: []string{"The app server has what the record says."}}})
	add("operator-repairs-under-way", &console.OperatorRepairs{OperatorFrame: operates("repairs", "repairs"), Say: console.Say{Text: text("The record and the app server disagree on two apps."), Help: []string{"A rebuild brings back what the app server has lost."}},
		Differences: []console.Also{{App: "song-swap", Text: "The app server has lost it."}, {App: "old-poll", Text: "Only the app server knows it."}},
		Run: &console.OperatorRebuild{Heading: "A rebuild is under way", By: "alex", Started: morning, UnderWay: true, Apps: []console.OperatorRebuilt{
			{Name: "bird-count", State: console.State{Kind: "live", Text: "Live again, as version 6"}, Lost: 2}, {Name: "quiz-night", State: console.State{Kind: "building", Text: "Version 4 is on its way"}, Lost: 1}, {Name: "song-swap", State: console.State{Kind: "unknown", Text: "Waits for its turn"}}}}})
	add("operator-repairs-cut-short", &console.OperatorRepairs{OperatorFrame: operates("repairs", "repairs"), Say: console.Say{Level: "warn", Text: text("The app server doesn’t answer."), Help: []string{"So what it has isn’t known now."}},
		Run: &console.OperatorRebuild{Heading: "The last rebuild was cut short", Started: morning, Apps: []console.OperatorRebuilt{
			{Name: "bird-count", State: console.State{Kind: "stopped", Text: "Version 6 didn’t work"}}, {Name: "pizza-poll", State: console.State{Kind: "unknown", Text: "Skipped, as an operator stopped it"}, Why: "After a release, start a rebuild again."},
			{Name: "plant-diary", State: console.State{Kind: "stopped", Text: "Failed before it got a version"}, Why: "Another change to plant-diary is under way. Try again in a minute."},
			{Name: "quiz-night", State: console.State{Kind: "stopped", Text: "Interrupted"}}, {Name: "song-swap", State: console.State{Kind: "unknown", Text: "Not reached"}}}}})

	awful := console.OperatorWho{Name: Awful, ID: "0b0b0b0b-0000-4000-8000-00000000000a", Role: "No role", Apps: "No apps.", First: morning}
	add("awful-operator-people", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: []console.Phrase{{Name: Awful, Text: " is waiting for a role."}}}, People: []console.OperatorWho{awful}})
	add("awful-operator-apps", &console.OperatorApps{OperatorFrame: operates("apps", "apps"), Say: console.Say{Text: text("One app from one person.")}, Apps: []console.OperatorApp{{Name: "a-name-that-is-as-long-as-one-can-be-1234", State: live, By: Awful, Use: "Memory 61 of 512 MB"}}, Strangers: []console.OperatorStranger{{Name: Awful, Valid: false}}})
	add("awful-operator-app", &console.OperatorOne{OperatorFrame: operates("app", "apps"), App: "a-name-that-is-as-long-as-one-can-be-1234", State: live, Version: 5, Owner: awful, Limits: limits, Why: console.Words{From: "There are no numbers now. The app server says", Text: Awful}})
	awfulNote := console.OperatorNote{ID: 13, Title: "Something went wrong", By: Awful, ByID: awful.ID, Time: morning, Words: console.Words{From: "The agent says", Text: Awful}}
	add("awful-operator-notes", &console.OperatorNotes{OperatorFrame: operates("notes", "notes"), Say: console.Say{Text: text("One note from an agent.")}, Notes: []console.OperatorNote{awfulNote}})
	awfulRole := roles
	awfulRole.Who, awfulRole.Heading, awfulRole.Back = &awful, []console.Phrase{{Text: "What may"}, {Name: Awful, Text: " do?"}}, "/operator/people/"+awful.ID
	add("awful-operator-role", &awfulRole)
}
