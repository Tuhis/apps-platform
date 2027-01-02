package sample

import (
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func init() {
	f := func(title string) console.Frame { return console.Frame{Title: title} }
	const app, open, to = "plant-diary", "https://plant-diary.apps.example.com/", "/join/plant-diary/abc"
	invites := f("alex invites you to plant-diary")
	add("join", &console.Join{Frame: invites, App: app, From: "alex", New: to + "/new"})
	add("join-nobody-new", &console.Join{Frame: invites, App: app, From: "alex"})
	known := invites
	known.User = "robin"
	add("joining", &console.Joining{Frame: known, App: app, For: app, From: "alex"})
	add("joined", &console.Joined{Frame: f("You can open plant-diary"), App: app, Open: open})
	add("join-new", &console.JoinNew{Frame: f("Choose a username"), App: app, To: to + "/new", Form: "ABC"})
	add("join-new-again", &console.JoinNew{Frame: f("Choose a username"), App: app, To: to + "/new", Form: "ABC", Name: "robin", Wrong: "This username is in use. Choose another."})
	add("joined-new", &console.JoinedNew{Frame: f("Your account"), App: app, Open: open, Name: "robin", Password: "not-a-real-password-1234", Soon: true})
	add("join-failed", &console.JoinFailed{Frame: f("That didn’t work"), Reason: "This link doesn't work any more. Ask the person who sent it for a new one."})

	// Somebody new, without a one-time password.
	make := f("Make your account")
	value := func(v string) console.JoinField { return console.JoinField{Value: v} }
	add("join-go-on", &console.Join{Frame: invites, App: app, From: "alex", New: to + "/new", GoOn: "/join/on", Name: "robin"})
	add("join-person", &console.JoinPerson{Frame: make, App: app, To: to + "/new", Form: "ABC"})
	add("join-person-name", &console.JoinPerson{Frame: make, App: app, To: to + "/new", Form: "ABC", First: value("Jüho"), Last: value("Aalto"), Email: value("juho@example.com"),
		Username: console.JoinField{Value: "juho-aalto", Wrong: "A username has only a-z, 0-9, - and _, and starts with a letter. This one would do."}})
	add("join-person-begun", &console.JoinPerson{Frame: make, App: app, To: to + "/new", Form: "ABC", First: value("Robin"), Last: value("Example"), Email: value("robin@example.org"), GoOn: "/join/on",
		Username: console.JoinField{Value: "robin", Wrong: "You have begun with this username. Go on with it, or choose another."}})
	add("join-on", &console.JoinOn{Frame: f("Choose a password"), To: "https://login.example.com/"})
	other := f("You are signed in as ben")
	other.User = "ben"
	add("join-other", &console.JoinOther{Frame: other, App: app, For: app, From: "alex", Name: "robin"})
	add("first-passkey", &console.FirstPasskey{Frame: f("You can open plant-diary"), App: app, Open: open})
	add("first-passkey-creator", &console.FirstPasskey{Frame: f("You can publish apps"), Open: "https://apps.example.com/"})

	makes := f("olga invites you to make apps here")
	add("join-creator", &console.Join{Frame: makes, From: "olga", New: "/join/-/1.abc/new"})
	makes.User = "robin"
	add("joining-creator", &console.Joining{Frame: makes, From: "olga", For: "-"})
	add("joined-creator", &console.Joined{Frame: f("You can publish apps"), Open: "https://apps.example.com/"})
	add("joined-new-creator", &console.JoinedNew{Frame: f("Your account"), Open: "https://apps.example.com/", Name: "robin", Password: "not-a-real-password-1234", Soon: true})

	awful := f(Awful)
	awful.User = Awful
	add("awful-join", &console.Join{Frame: awful, App: Awful, From: Awful, New: to + "/new"})
	add("awful-joining", &console.Joining{Frame: awful, App: Awful, From: Awful})
	add("awful-join-new", &console.JoinNew{Frame: awful, App: Awful, To: to, Form: Awful, Name: Awful[:30], // as much as the publisher lets through
		Wrong: Awful})
	add("awful-joined-new", &console.JoinedNew{Frame: awful, App: Awful, Open: open, Name: Awful, Password: Awful})

	bad := console.JoinField{Value: Awful[:30], Wrong: Awful}
	add("awful-join-go-on", &console.Join{Frame: awful, App: Awful, From: Awful, New: to + "/new", GoOn: "/join/on", Name: Awful})
	add("awful-join-person", &console.JoinPerson{Frame: awful, App: Awful, To: to, Form: Awful, First: bad, Last: bad, Email: bad, Username: bad, GoOn: "/join/on"})
	add("awful-join-other", &console.JoinOther{Frame: awful, App: Awful, From: Awful, For: Awful, Name: Awful})
	add("awful-first-passkey", &console.FirstPasskey{Frame: awful, App: Awful, Open: open})

	link := &console.SharingLink{App: app, URL: "https://apps.example.com/join/plant-diary/c2FtcGxlLW5vdC1hLXJlYWwtbGluaw", Room: 37}
	guests := []console.Guest{{ID: "id-ben", Name: "ben"}, {ID: "id-robin", Name: "robin", Notes: []string{console.JoinedAt(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC))}}}
	forms := console.SharingForms{App: app, To: "/apps/plant-diary/sharing", Guests: guests}
	add("sharing-link", shared(&console.SharePanel{SharingForms: forms, Link: link}))
	add("sharing-no-link", shared(&console.SharePanel{SharingForms: forms, Link: &console.SharingLink{App: app, Room: 38}}))
	add("sharing-link-ended", shared(&console.SharePanel{SharingForms: forms, Link: &console.SharingLink{App: app, Room: 39, Why: "because a guest was removed, who could have come back through it"}}))
}
