package sample

import (
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func init() {
	page := func(title string) console.Frame { return frame(title, "agent") }
	yours := page("Your computers")
	new := console.NewComputer{ID: "c3", Name: "attic", Number: "482 193", System: "Debian GNU/Linux 13, arm64"}
	const limits = "512 MB of memory, 1 core and 1024 MB of data for each app, and 4096 MB of memory for all together"
	cellar := console.Computer{ID: "c1", Name: "cellar", Here: true, Seen: morning, Heard: true, Version: "1.2.0", Limits: limits, Apps: []console.ComputerApp{{Name: "plant-diary"}, {Name: "print-queue", Opened: 2}, {Name: "quiz-night"}}}
	oldPi := console.Computer{ID: "c2", Name: "old-pi", Seen: morning, Heard: true, Version: "1.1.0", Waiting: "1.2.0", Limits: limits, Open: true, Apps: []console.ComputerApp{{Name: "trip-split"}}}
	stuck := cellar
	stuck.Failed = console.Words{From: "The computer says", Text: "1.3.0 was taken back: it doesn't connect to the platform"}
	stuck.Problem = console.Words{From: "The computer says", Text: "the firewall rule can't be loaded: nft: command not found"}
	all := []console.Computer{cellar, oldPi, {ID: "c4", Name: "desk"}}
	places := func(chosen string, all ...console.Computer) []console.ComputerPlace {
		list := []console.ComputerPlace{{Value: "cloud", Name: "The cloud", Chosen: chosen == ""}}
		for _, c := range all {
			list = append(list, console.ComputerPlace{Value: c.ID, Name: c.Name, Chosen: c.ID == chosen})
		}
		return list
	}
	opens := "It can reach 2 addresses in the home network of the computer cellar, as its owner allowed there"
	add("sharing-at-home", shared(&console.SharePanel{Opens: opens, SharingForms: console.SharingForms{App: "plant-diary", To: "/apps/plant-diary/sharing", Guests: []console.Guest{{ID: "id-ben", Name: "ben"}}}}))
	here := app("plant-diary", "live", "Running, version 2")
	here.Server, here.Computer, here.Opens = "computer cellar", "cellar", opens
	add("app-at-home", here)
	awful := console.NewComputer{ID: Awful, Name: Awful, Number: "482 193", System: Awful}
	add("computers-none", &console.Computers{Frame: yours, Room: 1})
	add("computers-not-allowed", &console.Computers{Frame: yours})
	add("computers-new", &console.Computers{Frame: yours, Room: 1, New: []console.NewComputer{new}})
	add("computers", &console.Computers{Frame: yours, Places: places("c1", all...), Computers: all})
	add("computers-more", &console.Computers{Frame: yours, Room: 2, Places: places("", cellar), Computers: all[:1]})
	add("computers-lost", &console.Computers{Frame: yours, Lost: "old-pi", Places: places("", stuck), Computers: []console.Computer{stuck}})
	add("computer-code", &console.ComputerCode{Frame: page("Connect a computer"), Install: "curl -fsSL https://raw.githubusercontent.com/Tuhis/apps-platform/main/cmd/home-worker/install.sh | sudo sh", Command: "sudo apps-home connect https://apps.example.com SAMPLENOTAREALCODEATALL234"})
	add("computer-confirm", &console.ComputerConfirm{Frame: page("A new computer"), Computer: new})
	add("computer-cut-off", &console.ComputerCutOff{Frame: page("Cut off a computer"), ID: "c1", Name: "cellar", Apps: 3, Default: true})
	add("computer-cut-off-empty", &console.ComputerCutOff{Frame: page("Cut off a computer"), ID: "c4", Name: "desk"})
	add("connect-computers", &console.Connect{Frame: page("Your agent"), Computers: &console.ComputersRow{Text: "1 computer connected to your account"}})
	add("awful-computers", &console.Computers{Frame: yours, Room: 1, New: []console.NewComputer{awful}, Lost: Awful, Places: []console.ComputerPlace{{Value: Awful, Name: Awful, Chosen: true}},
		Computers: []console.Computer{{ID: Awful, Name: Awful, Apps: []console.ComputerApp{{Name: Awful, Opened: 1}}, Seen: time.Time{}, Heard: true, Version: Awful, Waiting: Awful, Failed: console.Words{From: "The computer says", Text: Awful}, Limits: Awful, Problem: console.Words{From: "The computer says", Text: Awful}}}})
	add("awful-computer-confirm", &console.ComputerConfirm{Frame: page("A new computer"), Computer: awful})
	add("awful-computer-cut-off", &console.ComputerCutOff{Frame: page("Cut off a computer"), ID: Awful, Name: Awful, Apps: 1})
}
