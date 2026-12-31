package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

func init() {
	page := func() console.Frame { return frame("Your invites", "apps") }
	links := []console.InviteLink{{ID: 5, URL: "https://apps.example.com/join/-/5.c2FtcGxlLW5vdC1hLXJlYWwtbGluaw", Until: morning, Joining: true}, {ID: 4, URL: "https://apps.example.com/join/-/4.YW5vdGhlci1zYW1wbGUtbm90LXJlYWw", Until: morning}}
	came := []console.Invited{{ID: "5e0c", Name: "toni", At: morning}, {ID: "77aa", Name: "mika", At: morning}}
	add("invites", &console.Invites{Frame: page(), Free: 2, Links: links[1:], Joined: came[1:]})
	add("invites-first", &console.Invites{Frame: page(), Free: 1})
	add("invites-waiting", &console.Invites{Frame: page(), Links: links})
	add("invites-used", &console.Invites{Frame: page(), Joined: came})
	add("invites-none", &console.Invites{Frame: page()})
	add("invites-off", &console.Invites{Frame: page(), Off: true, Free: 2, Joined: came})
	add("invite-end", &console.InviteEnd{Frame: page(), ID: 4})
	add("awful-invites", &console.Invites{Frame: page(), Free: 9, Links: []console.InviteLink{{ID: 1 << 60, URL: Awful, Until: morning}}, Joined: []console.Invited{{ID: Awful, Name: Awful, At: morning}}})
}
