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
	many := []console.Guest{{ID: "id-ben", Full: "Ben Ahlgren", Name: "ben"}, {ID: "id-kaarina", Full: "Kaarina Mäkinen", Name: "kaarina-from-next-door"}, {ID: "id-kim", Full: "Kim Korhonen", Name: "kimk"}, {ID: "id-noor", Full: "Noor Lindqvist", Name: "noor"},
		{ID: "id-robin", Name: "robin"}, {ID: "id-sam", Full: "Sam Mäkelä", Name: "smakela"}, {ID: "id-toni", Full: "Toni Berg", Name: "toni"}, {ID: "id-ville", Full: "Ville Makkonen", Name: "ville"}}
	page("sharing-many", console.SharingForms{Guests: many[:1], CanAdd: many[1:]}, "")
	page("sharing-found", console.SharingForms{Guests: many[:1], CanAdd: many[1:], Find: "mak"}, "")
	page("sharing-not-found", console.SharingForms{Guests: many[:1], CanAdd: many[1:], Find: "zz"}, "")
	page("sharing-guests", console.SharingForms{Guests: people("ben", "kaarina-from-next-door"), CanAdd: people("robin")}, changed)
	page("sharing-everyone", console.SharingForms{Everyone: true, Guests: people("ben"), CanAdd: people("robin")}, changed)
	page("sharing-not-in-force", console.SharingForms{Guests: people("ben"), NotYet: "The last change is saved, but not in force yet. Someone you removed may still get in, and someone you added may not. This is tried again every few seconds."}, "")
	page("sharing-full", console.SharingForms{Guests: people("ben", "robin", "sam"), Most: true}, "")
	add("sharing-ask-everyone", &console.SharingEveryone{Frame: frame("Open plant-diary to everyone here?", "apps"), App: "plant-diary"})
	awful := frame(Awful, "apps")
	bad := []console.Guest{{ID: Awful, Full: Awful, Name: Awful, Shown: Awful, Notes: []string{Awful}}}
	add("awful-sharing", &console.Sharing{Frame: awful, Notice: Awful, SharingForms: console.SharingForms{App: Awful, To: "/apps/x/sharing", Author: Awful, Guests: bad, CanAdd: bad, NotYet: Awful}})
	add("awful-sharing-everyone", &console.SharingEveryone{Frame: awful, App: Awful})
}
