package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

func init() {
	people := func(names ...string) (all []console.Guest) {
		for _, n := range names {
			all = append(all, console.Guest{ID: "id-" + n, Name: n})
		}
		return all
	}
	page := func(name string, f console.SharingForms, notice string) {
		f.App, f.To = "plant-diary", "/apps/plant-diary/sharing"
		add(name, &console.Sharing{Frame: frame("Who can open plant-diary", "apps"), Notice: notice, SharingForms: f})
	}
	const changed = "Who can open it is changed."
	page("sharing-only-you", console.SharingForms{CanAdd: people("ben", "kaarina-from-next-door", "robin")}, "")
	page("sharing-guests", console.SharingForms{Guests: people("ben", "kaarina-from-next-door"), CanAdd: people("robin")}, changed)
	page("sharing-everyone", console.SharingForms{Everyone: true, Guests: people("ben"), CanAdd: people("robin")}, changed)
	page("sharing-not-in-force", console.SharingForms{Guests: people("ben"), NotYet: "The last change is saved, but not in force yet. Someone you removed may still get in, and someone you added may not. This is tried again every few seconds: load the page again to see."}, "")
	page("sharing-full", console.SharingForms{Guests: people("ben", "robin", "sam"), Most: true}, "")
	add("sharing-ask-everyone", &console.SharingEveryone{Frame: frame("Open plant-diary to everyone here?", "apps"), App: "plant-diary"})
	awful := frame(Awful, "apps")
	bad := []console.Guest{{ID: Awful, Name: Awful, Shown: Awful, Notes: []string{Awful}}}
	add("awful-sharing", &console.Sharing{Frame: awful, Notice: Awful, SharingForms: console.SharingForms{App: Awful, To: "/apps/x/sharing", Author: Awful, Guests: bad, CanAdd: bad, NotYet: Awful}})
	add("awful-sharing-everyone", &console.SharingEveryone{Frame: awful, App: Awful})
}
