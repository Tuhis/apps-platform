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
		add(name, shared(&console.SharePanel{Notice: notice, SharingForms: f}))
	}
	const changed = "Who can open it is changed."
	page("sharing-only-you", console.SharingForms{CanAdd: people("ben", "kaarina-from-next-door", "robin")}, "")
	many := []console.Guest{{ID: "id-ben", Full: "Ben Ahlgren", Name: "ben"}, {ID: "id-kaarina", Full: "Kaarina Mäkinen", Name: "kaarina-from-next-door"}, {ID: "id-kim", Full: "Kim Korhonen", Name: "kimk"}, {ID: "id-noor", Full: "Noor Lindqvist", Name: "noor"},
		{ID: "id-robin", Name: "robin"}, {ID: "id-sam", Full: "Sam Mäkelä", Name: "smakela"}, {ID: "id-toni", Full: "Toni Berg", Name: "toni"}, {ID: "id-ville", Full: "Ville Makkonen", Name: "ville"}}
	link := &console.SharingLink{App: "plant-diary", URL: "https://apps.example.com/join/plant-diary/c2FtcGxlLW5vdC1hLXJlYWwtbGluaw", Room: 38}
	chosen := console.SharingForms{App: "plant-diary", To: "/apps/plant-diary/sharing", Guests: many[:2], CanAdd: many[2:]}
	add("sharing-suggested", shared(&console.SharePanel{SharingForms: chosen, Suggested: []console.Guest{many[3], many[5], many[4]}, Link: link}))
	chosen.OnList = true
	onList := *link
	onList.OnList = true
	for i, name := range []string{"apps-sharing", "apps-sharing-at-the-edge"} {
		list := &console.Apps{Frame: frame("Who can open plant-diary", "apps"), Say: console.Say{Text: []console.Phrase{{Text: "All four apps are running."}}}, More: true, Together: together("", "")}
		for _, n := range []string{"chore-wheel", "plant-diary", "quiz-night", "trip-split"} {
			t := tile(n, "live", "Running")
			t.Sharers = &console.Sharers{}
			list.Tiles = append(list.Tiles, t)
		}
		list.Tiles[0].Sharers.Everyone = true
		list.Tiles[2].Sharers.Link, list.Tiles[1+2*i].Sharers.Link = true, true
		list.Tiles[3].Sharers.Guests = many[3:4]
		list.Tiles[1+2*i].Sharers.Guests = many[:2+4*i]
		list.Tiles[1+2*i].Share = &console.SharePanel{SharingForms: chosen, Suggested: many[3:6], Link: &onList}
		add(name, list)
	}
	full := *link
	full.Room = 0
	add("sharing-link-full", shared(&console.SharePanel{SharingForms: console.SharingForms{App: "plant-diary", To: "/apps/plant-diary/sharing", Guests: many[:2], Most: true}, Link: &full}))
	none := &console.Apps{Frame: frame("Who can open plant-diary", "apps"), Say: console.Say{Text: []console.Phrase{{Text: "Your app is running."}}}, Tiles: []console.Tile{tile("plant-diary", "live", "Running")}}
	none.Tiles[0].Share = &console.SharePanel{SharingForms: chosen, Link: &console.SharingLink{App: "plant-diary", OnList: true, Room: 38}}
	add("apps-sharing-no-link", none)
	page("sharing-many", console.SharingForms{Guests: many[:1], CanAdd: many[1:]}, "")
	page("sharing-found", console.SharingForms{Guests: many[:1], CanAdd: many[1:], Find: "mak"}, "")
	page("sharing-not-found", console.SharingForms{Guests: many[:1], CanAdd: many[1:], Find: "zz"}, "")
	page("sharing-guests", console.SharingForms{Guests: people("ben", "kaarina-from-next-door"), CanAdd: people("robin")}, changed)
	page("sharing-everyone", console.SharingForms{Everyone: true, Guests: people("ben"), CanAdd: people("robin")}, changed)
	page("sharing-not-in-force", console.SharingForms{Guests: people("ben"), NotYet: "The last change is saved, but not in force yet. Someone you removed may still get in, and someone you added may not. This is tried again every few seconds."}, "")
	page("sharing-full", console.SharingForms{Guests: people("ben", "robin", "sam"), Most: true}, "")
	add("sharing-ask-everyone-from-apps", &console.SharingEveryone{Frame: frame("Open plant-diary to everyone here?", "apps"), App: "plant-diary", OnList: true})
	add("sharing-ask-everyone", &console.SharingEveryone{Frame: frame("Open plant-diary to everyone here?", "apps"), App: "plant-diary"})
	awful := frame(Awful, "apps")
	bad := []console.Guest{{ID: Awful, Full: Awful, Name: Awful, Shown: Awful, Notes: []string{Awful}}}
	add("awful-sharing", awfully(&console.SharePanel{Notice: Awful, Suggested: bad, Link: &console.SharingLink{App: Awful, URL: Awful, Room: 1}, SharingForms: console.SharingForms{App: Awful, To: "/apps/x/sharing", Author: Awful, Guests: bad, CanAdd: bad, NotYet: Awful}}))
	add("awful-sharing-everyone", &console.SharingEveryone{Frame: awful, App: Awful})
}

// shared is an app's page with the panel over it.
func shared(s *console.SharePanel) *console.App {
	a := app("plant-diary", "live", "Running, version 12")
	a.Title, a.Share, a.Sharers = "Who can open plant-diary", s, &console.Sharers{Everyone: s.Everyone, Guests: s.Guests}
	a.Guests, a.Everyone = nil, s.Everyone
	for _, g := range s.Guests {
		a.Guests = append(a.Guests, g.Name)
	}
	return a
}

func awfully(s *console.SharePanel) *console.App {
	a := shared(s)
	a.User, a.Name, a.Title = Awful, Awful, Awful
	return a
}
