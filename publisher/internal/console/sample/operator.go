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
	return console.OperatorWho{Name: name, ID: "0b0b0b0b-0000-4000-8000-0000000000" + map[string]string{"alex": "0a", "sam": "0b", "robin": "0c", "mika": "0d", "toni": "0e"}[name], Role: role, Apps: apps, First: morning, NoAgent: name == "mika"}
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
	add("operator-app", &console.OperatorOne{OperatorFrame: operates("bird-count", "apps"), App: "bird-count", State: live, Version: 5, Owner: sam, Limits: limits, OpenTo: "Its author and two guests."})
	add("operator-app-stopped", &console.OperatorOne{OperatorFrame: operates("bird-count", "apps"), App: "bird-count", State: stopped, Owner: sam, Stopped: true, OpenTo: "Everyone who has access here.", NotYet: "Whether the last change is in force can’t be told right now.", Limits: []console.OperatorLimit{{Name: "Memory", Value: "Not known"}, {Name: "CPU", Value: "Not known"},
		{Name: "Data", Value: "5120 MB", Own: true, Notes: []string{"The app server gets it with the next deployment."}}}, Why: console.Words{From: "There are no numbers now. The app server says", Text: "the worker hasn't looked yet"}})
	add("operator-app-stranger", &console.OperatorOne{OperatorFrame: operates("old-poll", "apps"), App: "old-poll", State: live, Stranger: true})

	mika, robin, toni, alex := who("mika", "No role", "No apps."), who("robin", "Creator", "Two apps."), who("toni", "Viewer", "No apps."), who("alex", "Creator", "Four apps.")
	alex.Operator = true
	never := console.OperatorWho{ID: "0b0b0b0b-0000-4000-8000-00000000000f", Role: "Viewer", Apps: "No apps."}
	told := console.OperatorWho{Login: "noor", ID: "0b0b0b0b-0000-4000-8000-00000000000e", Role: "Viewer", Apps: "No apps."}
	add("operator-people", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: []console.Phrase{{Name: "mika", Text: " is waiting for a role."}}}, People: []console.OperatorWho{mika, alex, robin, sam, toni, never, told}})
	add("operator-people-nobody-waits", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: text("One person.", "Nobody is waiting for a role.")}, People: []console.OperatorWho{alex}})
	together := []console.OperatorLimit{{Name: "Memory", Value: "4096 MB", Own: true, Since: morning, Notes: []string{"They use 271 MB."}}, {Name: "Disk space", Value: "30720 MB", Notes: []string{"They use 700 MB."}}}
	add("operator-person", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: robin, Limits: together, Apps: []console.OperatorApp{{Name: "pizza-poll", State: stopped, By: "", Use: "Memory 0 of 512 MB"}, {Name: "song-swap", State: live, By: "", Use: "Memory 210 of 1024 MB"}}})
	inviter := robin
	inviter.Invites = 3
	paused := robin
	paused.Paused = morning
	add("operator-person-paused", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: paused, Limits: together, Apps: []console.OperatorApp{{Name: "pizza-poll", State: console.State{Kind: "stopped", Text: "Stopped while its author is paused"}, By: ""}}})
	gone := paused
	gone.Gone, gone.Deletion = true, morning.Add(7*24*time.Hour)
	add("operator-person-gone", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: gone, Limits: together})
	gone.Held = true
	add("operator-person-held", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: gone, Limits: together})
	unsure := robin
	unsure.Unsure = true
	add("operator-person-unsure", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: unsure, Limits: together})
	add("operator-person-invites", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: inviter, Limits: together, By: &alex,
		Invites: &console.OperatorInvites{Left: 3, Open: "1 link is open", Change: true, Came: []console.Phrase{{Name: "toni", Link: "/operator/people/toni"}, {Name: Awful, Link: "/operator/people/mika"}}}})
	add("operator-person-computers", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: robin, Limits: together, Computers: &console.OperatorComputers{May: 2, Connected: []string{"attic", Awful}, Change: true}})
	add("operator-person-no-computers", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: robin, Limits: together, Computers: &console.OperatorComputers{Change: true}})
	invited := toni
	invited.Role, invited.InvitedBy = "Creator", "robin"
	add("operator-people-invited", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: text("Two people.", "Nobody is waiting for a role.")}, People: []console.OperatorWho{inviter, invited}})
	never.Role = "No role"
	add("operator-person-never-here", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: never})
	add("operator-person-not-yet", &console.OperatorPerson{OperatorFrame: operates("a person", "people"), Who: told})

	change := func(tab, back string) console.OperatorChange {
		return console.OperatorChange{OperatorFrame: operates("change", tab), Back: back}
	}
	roles := change("people", "/operator/people/mika")
	roles.Who, roles.Heading, roles.Button = &mika, []console.Phrase{{Text: "What may"}, {Name: "mika", Text: " do?"}}, text("Give this role")
	roles.Choices = []console.OperatorChoice{{Value: "viewer", Name: "Viewer", Text: "Open apps", Chosen: true}, {Value: "creator", Name: "Creator", Text: "Also run code here", Chosen: false}, {Value: "none", Name: "Nothing", Text: "Sign in only", Chosen: false}}
	roles.Facts = append([]console.OperatorFact{{Text: text("With nothing, they can’t download copies of their apps’ data and source either."), Mind: true}}, facts("It counts from the next request.", notified)...)
	add("operator-role", &roles)

	given := change("people", "/operator/people/robin")
	given.Who, given.Heading, given.Button = &robin, []console.Phrase{{Text: "How many friends may"}, {Name: "robin", Text: " still invite?"}}, text("Save")
	given.Lines = [][]console.Phrase{text("Each one can make an account and publish apps here.")}
	given.Fields = []console.OperatorField{{Name: "invites", Label: "Invites left, 0 to 10", Now: "Now 3, and 1 has an open link", Value: "3"}}
	given.Facts = append(facts("An invite is used up when someone joins, and not before."), console.OperatorFact{Text: text("Below 1, all their open links end."), Mind: true})
	given.Facts = append(given.Facts, facts("They aren’t told, so tell them. They find it under Apps.", notified)...)
	add("operator-invites", &given)
	taken := roles
	taken.Who = &invited
	taken.Heading = []console.Phrase{{Text: "What may"}, {Name: "toni", Text: " do?"}}
	taken.Lines = [][]console.Phrase{{{Name: "robin", Link: "/operator/people/robin", Text: " invited them, and can still invite 3. With another link, they could come back with a new account."}}}
	add("operator-role-invited", &taken)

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
			{Name: "bird-count", State: console.State{Kind: "stopped", Text: "Version 6 didn’t work"}}, {Name: "pizza-poll", State: console.State{Kind: "unknown", Text: "Skipped, as it is stopped"}, Why: "An operator stopped it, or its author is paused. Start a rebuild again when it isn’t."},
			{Name: "plant-diary", State: console.State{Kind: "stopped", Text: "Failed before it got a version"}, Why: "Another change to plant-diary is under way. Try again in a minute."},
			{Name: "quiz-night", State: console.State{Kind: "stopped", Text: "Interrupted"}}, {Name: "song-swap", State: console.State{Kind: "unknown", Text: "Not reached"}}}}})

	add("operator-repairs-access", &console.OperatorRepairs{OperatorFrame: operates("repairs", "repairs"), Say: console.Say{Text: text("Who may do what differs from the record in four places."), Help: []string{"The app server has what the record says."}},
		Access: []console.OperatorAccess{{App: "bird-count", Whom: "Guest", Who: &robin, Give: "/operator/repairs/access/bird-count/give/x", Drop: "/operator/repairs/access/bird-count/drop/x"},
			{App: "quiz-night", Whom: "Everyone here", Give: "/operator/repairs/access/quiz-night/give/everyone", Drop: "/operator/repairs/access/quiz-night/drop/everyone"},
			{App: "song-swap", Whom: "Author", Who: &robin, Give: "/operator/repairs/access/song-swap/give/x"}},
		People: []console.OperatorPersonDiffers{{Who: toni, Text: "Role in OpenFGA: creator. Set last: viewer."}}})
	const key, oldKey, nextKey = "3f0a9c4417de52b8", "9b61e2d07c35af14", "c2d85f1b6e0947a3"
	inUse := console.OperatorKey{ID: key, Name: "In use", Text: []string{"Four apps’ secrets are sealed for it.", "The app server holds its private half."}}
	steps := func(adopt, rekey string) []console.OperatorStep {
		return []console.OperatorStep{{Text: "Take over what only the app server has", Now: adopt, Link: "/operator/repairs/key/adopt", Do: "Take over"}, {Text: "Seal all secrets for the key in use", Now: rekey, Link: "/operator/repairs/key/rekey", Do: "Seal again"}}
	}
	keys := func() console.OperatorFrame { return operates("the key for secrets", "repairs") }
	add("operator-keys", &console.OperatorKeys{OperatorFrame: keys(), Say: console.Say{Text: text("All secrets are sealed for the key in use."), Help: []string{"Old values are still there, sealed for an old key."}}, Steps: steps("No app needs it now", "No app needs it now"),
		Keys: []console.OperatorKey{inUse, {ID: oldKey, Name: "An old key", Text: []string{"Only older values are sealed for it, and no app’s newest.", "The app server holds its private half."}, Link: "/operator/repairs/key/retire/" + oldKey, Do: "Retire"}, {ID: nextKey, Name: "Only on the app server", Text: []string{"Nothing in the database is sealed for it. It may be the next key."}}},
		Run:  &console.OperatorRebuild{Heading: "The last run: sealing again", By: "alex", Started: morning, Ended: morning, Apps: []console.OperatorRebuilt{{Name: "bird-count", State: console.State{Kind: "live", Text: "Done"}, Why: "Two secrets are sealed for the new key now."}, {Name: "quiz-night", State: console.State{Kind: "live", Text: "Nothing to do"}, Why: "It has no secrets."}}}})
	add("operator-keys-none", &console.OperatorKeys{OperatorFrame: keys(), Say: console.Say{Text: text("No key for secrets is set."), Help: []string{"So only the app server keeps apps’ secrets, and there is nothing to take over, to seal again or to retire.", "With SECRETS_PUBLIC_KEY set, the database keeps them too, sealed so that only the app server can open them."}}})
	add("operator-keys-under-way", &console.OperatorKeys{OperatorFrame: keys(), Say: console.Say{Text: text("Some apps’ secrets are still sealed for an old key.")},
		Keys: []console.OperatorKey{inUse, {ID: oldKey, Name: "An old key", Text: []string{"One app’s secrets are sealed for it.", "The app server holds its private half.", "It can’t be retired yet: one app may need it."}, Link: "/operator/repairs/key/retire/" + oldKey, Do: "See why not"}},
		Run:  &console.OperatorRebuild{Heading: "Sealing again is under way", Started: morning, UnderWay: true, Apps: []console.OperatorRebuilt{{Name: "bird-count", State: console.State{Kind: "live", Text: "Done"}, Why: "Two secrets are sealed for the new key now."}, {Name: "quiz-night", State: console.State{Kind: "building", Text: "Its turn now"}}, {Name: "song-swap", State: console.State{Kind: "unknown", Text: "Waits for its turn"}}}}})
	add("operator-keys-cut-short", &console.OperatorKeys{OperatorFrame: keys(), Say: console.Say{Text: text("The secrets of two apps aren’t the same here and on the app server.")}, Keys: []console.OperatorKey{inUse}, Steps: steps("It would take over secrets of one app", "No app needs it now"),
		Unlike: []console.OperatorBlock{{App: "pizza-poll", Known: true, Text: "Some of its secrets are nowhere but on the app server, and not sealed. Take them over."}, {App: "plant-diary", Known: true, Text: "The app server can’t open its secrets. It says: the VM's copy of its secrets can't be read"}},
		Run: &console.OperatorRebuild{Heading: "The last run, taking over, was cut short", By: "alex", Started: morning, Apps: []console.OperatorRebuilt{{Name: "bird-count", State: console.State{Kind: "stopped", Text: "Failed"}, Why: "Another change to bird-count is under way. Try again in a minute."},
			{Name: "pizza-poll", State: console.State{Kind: "stopped", Text: "Interrupted"}}, {Name: "song-swap", State: console.State{Kind: "unknown", Text: "Not reached"}}}}})
	add("operator-keys-away", &console.OperatorKeys{OperatorFrame: keys(), Say: console.Say{Level: "warn", Text: text("The app server doesn’t answer."), Help: []string{"So what it has isn’t known now, and nothing can be done about apps’ secrets."}},
		Keys: []console.OperatorKey{{ID: key, Name: "In use", Text: []string{"Four apps’ secrets are sealed for it.", "Whether the app server holds its private half isn’t known now."}}}})
	rekey := change("repairs", "/operator/repairs/key")
	rekey.Heading, rekey.Button = text("Seal all secrets for the key in use?"), text("Seal them again")
	rekey.Lines = [][]console.Phrase{text("The app server opens every app’s secrets and seals them for the key " + key + ". One app after another."), text("Three apps need it.")}
	rekey.Facts = facts("No app is restarted.", "What is sealed for an old key stays until you retire that key.", "It goes on when you leave the page.", "If it is cut short, it can be started again.", notified)
	add("operator-key-rekey", &rekey)
	retire := change("repairs", "/operator/repairs/key")
	retire.Heading, retire.Button, retire.Type, retire.Danger = []console.Phrase{{Text: "Retire the key"}, {Name: oldKey, Text: "?"}}, text("Retire it"), "Type the key’s ID to retire it", true
	retire.Error = "That isn’t the ID of this key, so nothing is deleted."
	retire.Lines = [][]console.Phrase{text("This deletes five values sealed for it from the database, and can’t be undone."), text("Nothing can be sealed for this key again.")}
	retire.Facts = facts("No app’s newest secrets need it.", notified)
	add("operator-key-retire", &retire)
	add("operator-key-needed", &console.OperatorCant{OperatorFrame: keys(), Back: "/operator/repairs/key", Say: console.Say{Level: "warn", Text: text("This key can’t be retired yet."), Help: []string{"Nothing was deleted. Two apps may still need it:"}},
		Apps: []console.OperatorBlock{{App: "bird-count", Known: true, Text: "Its newest secrets in the database are sealed for it."}, {App: "old-poll", Known: true, Text: "Only the app server knows it and has secrets of it, and nobody can say for which key: delete it."}}})
	settle := change("repairs", "/operator/repairs")
	settle.App, settle.Who, settle.Heading, settle.Button = "bird-count", &robin, []console.Phrase{{Text: "Let"}, {Name: "robin"}, {Text: "in again?"}}, text("Let in")
	settle.Lines, settle.Facts = [][]console.Phrase{text("The record says that they can open it. Choose this if the record is right, and OpenFGA has lost it.")}, facts(notified)
	add("operator-let-in", &settle)

	guests := []console.Guest{{ID: robin.ID, Full: "Robin Aalto", Name: "robin", Shown: robin.ID}, {ID: never.ID, Name: never.ID, Notes: []string{"Never been here", "No role, so they can’t open it"}}}
	share := console.SharingForms{App: "bird-count", To: "/operator/apps/bird-count/access", Author: "sam", Guests: guests, CanAdd: []console.Guest{{ID: sam.ID, Full: "Sam Mäkelä", Name: "smakela", Shown: sam.ID}, {ID: toni.ID, Full: "Toni Berg", Name: "toni", Shown: toni.ID}}}
	add("operator-sharing", &console.OperatorSharing{Link: true, OperatorFrame: operates("who can open bird-count", "apps"), SharingForms: share})
	everyone := share
	everyone.Everyone, everyone.NotYet = true, "Not let in until you decide on Repairs who is right: robin."
	add("operator-sharing-everyone", &console.OperatorSharing{OperatorFrame: operates("who can open bird-count", "apps"), SharingForms: everyone})
	add("operator-ask", &console.OperatorAsk{OperatorFrame: operates("who gets in", "repairs"), Say: console.Say{Text: text("Who gets in now."), Help: []string{"What the access check answers about everyone with a role and every app. Asking changes nothing."}},
		Apps: []console.OperatorAsked{{App: "bird-count", Refused: []console.OperatorWho{toni, never}}, {App: "quiz-night"}}})
	unset := []console.OperatorUnset{{App: "bird-count", By: "sam"}, {App: "pizza-poll", By: "robin", Text: "Its author can’t publish any more, so choose for them."}}
	add("operator-close", &console.OperatorClose{OperatorFrame: operates("apps to close", "repairs"), Say: console.Say{Text: text("Two apps are open to everyone here, and nobody chose that."), Help: []string{"They are from before authors could choose."}}, Open: unset, Any: true,
		Closed: []console.OperatorUnset{{App: "quiz-night", By: "alex", Text: "Set by somebody since."}, {App: "song-swap", By: "robin"}}})
	add("operator-close-nothing", &console.OperatorClose{OperatorFrame: operates("apps to close", "repairs"), Say: console.Say{Text: text("Nothing to close."), Help: []string{"Somebody has chosen who can open each app, or it was invite-only from the start."}}})

	links := []console.OperatorLink{{App: "bird-count", By: sam, Made: morning, Joined: "Three people have joined through it"}, {App: "pizza-poll", By: robin, Made: morning, Joined: "Nobody has joined through it"}}
	add("operator-links", &console.OperatorLinks{OperatorFrame: operates("invite links", "apps"), Say: console.Say{Text: text("Two invite links are open."), Help: []string{"Whoever has one can join that app until its link ends."}}, Links: links,
		Joins: []console.OperatorJoin{{App: "bird-count", Name: "kim", Since: morning, Text: "Their account is being made"}, {App: "pizza-poll", Name: "toni", ID: toni.ID, Since: morning, Text: "Waits for the role"}}})
	add("operator-links-none", &console.OperatorLinks{OperatorFrame: operates("invite links", "apps"), Say: console.Say{Text: text("No open invite links.")}})
	add("operator-links-off", &console.OperatorLinks{OperatorFrame: operates("invite links", "apps"), Say: console.Say{Level: "warn", Text: text("Invite links are switched off."), Help: []string{"There is no key for them that works, so nobody can join, and links that were open let nobody in."}}})
	end := change("apps", "/operator/links")
	end.App, end.Heading, end.Button, end.Lines, end.Facts = "bird-count", []console.Phrase{{Text: "End the invite link of"}, {Name: "bird-count", Text: "?"}}, text("End the link"), [][]console.Phrase{text("Nobody can join through it any more. Its author can make a new one.")}, facts("Whoever joined through it stays a guest.", notified)
	add("operator-end-link", &end)

	creators := console.OperatorCreatorLinks{OperatorFrame: operates("invite creators", "people"), Say: console.Say{Text: text("Invite creators."), Help: []string{"Whoever has a link can make an account with it and publish apps, until its places are used up or 7 days are over."}}, Max: 10}
	add("operator-creator-links-none", &creators)
	some := creators
	some.Links = []console.OperatorCreatorLink{{ID: 3, By: sam, Until: morning, Used: "1 of 3 used", URL: "https://apps.example.com/join/-/3.c2FtcGxlLW5vdC1hLXJlYWwtbGluaw"}, {ID: 4, By: console.OperatorWho{Name: Awful, ID: sam.ID}, Until: morning, Used: "0 of 1 used"}}
	some.Joins = []console.OperatorJoin{{Name: "kim", Since: morning, Text: "Their account is being made"}, {Name: "toni", ID: toni.ID, Since: morning, Text: "Waits for the role"}}
	add("operator-creator-links", &some)
	creatorsOff := creators
	creatorsOff.Off, creatorsOff.Say = true, console.Say{Level: "warn", Text: text("Invite links are switched off."), Help: []string{"There is no key for them that works, so nobody can join, and links that were open let nobody in."}}
	add("operator-creator-links-off", &creatorsOff)
	endCreators := change("people", "/operator/creator-links")
	endCreators.Heading, endCreators.Button, endCreators.Lines, endCreators.Facts = text("End this link for creators?"), text("End the link"), [][]console.Phrase{{{Name: "sam", Text: " made it for three accounts, and 1 of 3 used."}}}, facts("Whoever joined through it stays a creator.", notified)
	add("operator-end-creator-link", &endCreators)

	alarms := []console.OperatorAlarm{{ID: 8, Title: "A program ran that has no business there", Time: morning, More: 3, Words: console.Words{From: "What the VM says", Text: "/tmp/some-program\nat 2026-12-09 08:14:58 UTC pid=4711 uid=1000"}},
		{ID: 7, Title: "The kernel dropped records", Time: morning, Words: console.Words{From: "What the VM says", Text: "lost=12"}}}
	old := alarms[1]
	old.ID, old.Acknowledged = 5, morning
	add("operator-alarms", &console.OperatorAlarms{OperatorFrame: operates("alarms", "alarms"), Say: console.Say{Level: "bad", Text: text("Two alarms are open."), Help: []string{"Something in the VM did what nothing there should. Find out what it was before you acknowledge it."}}, Open: alarms, More: 2, Closed: []console.OperatorAlarm{old}, Drill: morning})
	add("operator-alarms-none", &console.OperatorAlarms{OperatorFrame: operates("alarms", "alarms"), Say: console.Say{Text: text("No open alarms.")}, Drill: morning})
	add("operator-alarms-asleep", &console.OperatorAlarms{OperatorFrame: operates("alarms", "alarms"), Say: console.Say{Level: "warn", Text: text("No open alarms.", "The daily drill raised none."), Help: []string{"So the watch may not work, and an alarm may not get here."}}})
	ack := change("alarms", "/operator/alarms")
	ack.Alarm, ack.Heading, ack.Button, ack.Lines, ack.Facts = &alarms[0], text("Acknowledge this alarm?"), text("Acknowledge"), [][]console.Phrase{text("Do it once you know what it was. It stays on the list of those acknowledged lately.")}, facts(notified)
	add("operator-acknowledge", &ack)
	raise := change("alarms", "/operator/alarms")
	raise.Heading, raise.Button, raise.Lines, raise.Facts = text("Raise a test alarm?"), text("Raise it"), [][]console.Phrase{text("A harmless program starts in the VM that must raise an alarm. It goes the whole way, as a true one would.")}, facts("The alarm stays open until you acknowledge it.", notified)
	add("operator-test-alarm", &raise)

	awful := console.OperatorWho{Name: Awful, ID: "0b0b0b0b-0000-4000-8000-00000000000a", Role: "No role", Apps: "No apps.", First: morning}
	add("awful-operator-people", &console.OperatorPeople{OperatorFrame: operates("people", "people"), Say: console.Say{Text: []console.Phrase{{Name: Awful, Text: " is waiting for a role."}}}, People: []console.OperatorWho{awful, {Login: Awful, ID: awful.ID, Role: "Viewer", Apps: "No apps."}}})
	add("awful-operator-apps", &console.OperatorApps{OperatorFrame: operates("apps", "apps"), Say: console.Say{Text: text("One app from one person.")}, Apps: []console.OperatorApp{{Name: "a-name-that-is-as-long-as-one-can-be-1234", State: live, By: Awful, Use: "Memory 61 of 512 MB"}}, Strangers: []console.OperatorStranger{{Name: Awful, Valid: false}}})
	add("awful-operator-app", &console.OperatorOne{OperatorFrame: operates("app", "apps"), App: "a-name-that-is-as-long-as-one-can-be-1234", State: live, Version: 5, Owner: awful, Limits: limits, Why: console.Words{From: "There are no numbers now. The app server says", Text: Awful}})
	awfulNote := console.OperatorNote{ID: 13, Title: "Something went wrong", By: Awful, ByID: awful.ID, Time: morning, Words: console.Words{From: "The agent says", Text: Awful}}
	add("awful-operator-notes", &console.OperatorNotes{OperatorFrame: operates("notes", "notes"), Say: console.Say{Text: text("One note from an agent.")}, Notes: []console.OperatorNote{awfulNote}})
	awfulRole := roles
	awfulRole.Who, awfulRole.Heading, awfulRole.Back = &awful, []console.Phrase{{Text: "What may"}, {Name: Awful, Text: " do?"}}, "/operator/people/"+awful.ID
	add("awful-operator-role", &awfulRole)
	add("awful-operator-links", &console.OperatorLinks{OperatorFrame: operates("invite links", "apps"), Say: console.Say{Text: text("One invite link is open.")}, Links: []console.OperatorLink{{App: "a-name-that-is-as-long-as-one-can-be-1234", By: awful, Made: morning, Joined: "Nobody has joined through it"}},
		Joins: []console.OperatorJoin{{App: "a-name-that-is-as-long-as-one-can-be-1234", Name: Awful, ID: awful.ID, Since: morning, Text: "Waits for the role"}}})
	bad := []console.Guest{{ID: awful.ID, Full: Awful, Name: Awful, Shown: awful.ID, Notes: []string{Awful}}}
	add("awful-operator-sharing", &console.OperatorSharing{OperatorFrame: operates("app", "apps"), SharingForms: console.SharingForms{App: "a-name-that-is-as-long-as-one-can-be-1234", To: "/operator/apps/x/access", Author: Awful, Guests: bad, CanAdd: bad, NotYet: Awful}})
	add("awful-operator-repairs", &console.OperatorRepairs{OperatorFrame: operates("repairs", "repairs"), Say: console.Say{Text: text("Who may do what differs from the record in two places.")},
		Access: []console.OperatorAccess{{App: "a-name-that-is-as-long-as-one-can-be-1234", Whom: "Guest", Who: &awful, Give: "/x", Drop: "/y"}}, People: []console.OperatorPersonDiffers{{Who: awful, Text: "Role in OpenFGA: creator. Set last: viewer."}}})
	add("awful-operator-keys", &console.OperatorKeys{OperatorFrame: keys(), Say: console.Say{Text: text("The secrets of one app aren’t the same here and on the app server.")}, Keys: []console.OperatorKey{inUse}, Unlike: []console.OperatorBlock{{App: Awful, Text: Awful}},
		Run: &console.OperatorRebuild{Heading: "The last run: taking over", By: Awful, Started: morning, Ended: morning, Apps: []console.OperatorRebuilt{{Name: "a-name-that-is-as-long-as-one-can-be-1234", State: console.State{Kind: "stopped", Text: "Not settled yet"}, Why: Awful}}}})
	add("awful-operator-key-needed", &console.OperatorCant{OperatorFrame: keys(), Back: "/operator/repairs/key", Say: console.Say{Level: "warn", Text: text("This key can’t be retired yet.")}, Apps: []console.OperatorBlock{{App: Awful, Text: Awful}}})
	add("awful-operator-ask", &console.OperatorAsk{OperatorFrame: operates("who gets in", "repairs"), Say: console.Say{Text: text("Who gets in now.")}, Apps: []console.OperatorAsked{{App: "a-name-that-is-as-long-as-one-can-be-1234", Refused: []console.OperatorWho{awful}}}})
	add("awful-operator-alarms", &console.OperatorAlarms{OperatorFrame: operates("alarms", "alarms"), Say: console.Say{Level: "bad", Text: text("One alarm is open.")}, Open: []console.OperatorAlarm{{ID: 9223372036854775807, Title: "Something else", Time: morning, More: 9223372036854775807, Words: console.Words{From: "What the VM says", Text: Awful}}}})
}
