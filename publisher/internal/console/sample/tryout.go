package sample

import (
	"fmt"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func init() {
	f := frame("What the script does", "")
	f.Follow = console.Follow{Address: "/gallery/state"}
	p := &console.Tryout{Frame: f, Command: "claude plugin marketplace add Tuhis/apps-platform\nclaude plugin install ioio-vibe@ioio-vibe",
		Times: []time.Time{time.Date(2026, 1, 15, 22, 30, 0, 0, time.UTC), time.Date(2026, 7, 15, 21, 30, 0, 0, time.UTC)}}
	for i := range 10 {
		p.Points = append(p.Points, console.TryoutPoint{At: 10 * i, Text: fmt.Sprintf("%02d:00 UTC: highest %d MB, average %d MB", i, 100+i, 50+i)})
	}
	add("script", p)
	add("awful-script", &console.Tryout{Frame: f, Command: Awful, Times: p.Times, Points: []console.TryoutPoint{{At: 40, Text: Awful}}})
}
