package sample

import (
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func init() {
	page := func(title string) console.Frame { return frame(title, "agent") }
	yours := page("Your computers")
	new := console.NewComputer{ID: "c3", Name: "attic", Number: "482 193", System: "Debian GNU/Linux 13, arm64"}
	two := []console.Computer{{ID: "c1", Name: "cellar", Apps: 3, Here: true, Seen: morning}, {ID: "c2", Name: "old-pi", Apps: 1, Seen: morning}, {ID: "c4", Name: "desk"}}
	awful := console.NewComputer{ID: Awful, Name: Awful, Number: "482 193", System: Awful}
	add("computers-none", &console.Computers{Frame: yours, Room: 1})
	add("computers-not-allowed", &console.Computers{Frame: yours})
	add("computers-new", &console.Computers{Frame: yours, Room: 1, New: []console.NewComputer{new}})
	add("computers", &console.Computers{Frame: yours, Computers: two})
	add("computers-more", &console.Computers{Frame: yours, Room: 2, Computers: two[:1]})
	add("computer-code", &console.ComputerCode{Frame: page("Connect a computer"), Command: "sudo apps-home connect https://apps.example.com SAMPLENOTAREALCODEATALL234"})
	add("computer-confirm", &console.ComputerConfirm{Frame: page("A new computer"), Computer: new})
	add("computer-cut-off", &console.ComputerCutOff{Frame: page("Cut off a computer"), ID: "c1", Name: "cellar", Apps: 3})
	add("computer-cut-off-empty", &console.ComputerCutOff{Frame: page("Cut off a computer"), ID: "c4", Name: "desk"})
	add("connect-computers", &console.Connect{Frame: page("Your agent"), Computers: &console.ComputersRow{Text: "1 computer connected to your account"}})
	add("awful-computers", &console.Computers{Frame: yours, Room: 1, New: []console.NewComputer{awful}, Computers: []console.Computer{{ID: Awful, Name: Awful, Apps: 9, Seen: time.Time{}}}})
	add("awful-computer-confirm", &console.ComputerConfirm{Frame: page("A new computer"), Computer: awful})
	add("awful-computer-cut-off", &console.ComputerCutOff{Frame: page("Cut off a computer"), ID: Awful, Name: Awful, Apps: 1})
}
