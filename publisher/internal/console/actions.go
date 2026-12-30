package console

import "time"

// The pages that ask once more before something changes (D15).

// GoBack is about running an older version again.
type GoBack struct {
	Frame
	App      string
	Version  int
	Deployed time.Time
	Kept     int // the version that one can return to, or 0
}

func (*GoBack) template() string { return "go-back" }

// Delete is about deleting an app.
type Delete struct {
	Frame
	App   string
	Data  bool   // there may be some to download
	Keeps string // how much that is, or nothing if nobody knows
	Age   string // of that number, if it is old
	Wrong bool   // another name was typed
}

func (*Delete) template() string { return "delete" }
