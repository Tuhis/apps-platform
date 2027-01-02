package console

import "time"

// App is one app's page.
type App struct {
	Frame
	Name     string
	Open     string // the app's address, or none if there is nothing to open
	State    State
	Notice   string // what was just done
	Server   string // who tells about it: "app server", or a computer
	Computer string // of its author's where it runs, or empty
	Opens    string // what of a home network it can reach
	Former   bool   // may look and download, and change nothing
	Panel    *Say   // what is wrong, about "It"

	Meters  []Meter
	IOWait  int64 // percent of the last hour
	Age     string
	Old     bool
	Why     Words // why there is nothing newer
	Charts  []Chart
	Month   bool   // the charts show 30 days, and else one
	Hit     bool   // a chart has a mark
	Missing string // for how long nothing was measured
	Table   []UseRow

	Events []Event
	Help   []string // what to do about them
	MayAsk bool     // for a higher limit

	Everyone bool        // can open it, and else its author and the guests
	Guests   []string    // names
	NotYet   string      // whether that isn't in force
	Sharers  *Sharers    // on the Share button, or no button
	Share    *SharePanel // while it is open

	NoSecrets string // why there are none to show, in our words
	Secrets   []string
	NotThere  string // why the app may not have them as they are listed, in our words
	NotOpened Words  // why the app server can't open them
	Fixed     bool   // nothing can be changed now, so no links offer it

	Versions []Version
	Data     bool // there is some to download
}

func (*App) template() string { return "app" }

// Chart is how the use of one thing changed. Its positions are numbers that the
// publisher computed: the paths are in thousandths of the plot, and the rest in
// percent.
type Chart struct {
	ID, Title     string
	Summary       string // the same in words
	Large         bool
	Highest, Mean string
	Area          string // below Highest
	Limit         string
	Levels, Times []Place
	Points, Marks []Place
	Label         *Place // words beside the only mark
}

// Place is a level, a time, a mark or a point of a chart.
type Place struct {
	X, Y, Width string
	Text        string
	Left        bool // of the place, not right
}

// UseRow is a line of the table that has the charts' numbers.
type UseRow struct{ Time, Memory, CPU, Data string }

// Event is something that happened to an app.
type Event struct {
	Time time.Time
	Text string
}

// Version is one of an app's.
type Version struct {
	Number int
	State  string // in our words, or nothing to say
	Time   time.Time
	Source bool  // still kept
	Back   bool  // the app server can run it again
	Failed Words // why it didn't work
}
