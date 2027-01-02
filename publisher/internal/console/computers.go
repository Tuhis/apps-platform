package console

import "time"

// ComputersRow is the way to one's computers (docs/20-home-apps.md).
type ComputersRow struct{ Text string }

// Computers are a creator's own, on which their apps can run.
type Computers struct {
	Frame
	Room      int // how many more one can connect
	New       []NewComputer
	Computers []Computer
}

func (*Computers) template() string { return "computers" }

type Computer struct {
	ID, Name string
	Apps     int
	Here     bool      // it answered a moment ago
	Seen     time.Time // when it last did, or zero
}

// NewComputer has used a code and isn't confirmed yet.
type NewComputer struct {
	ID, Name string
	Number   string // the computer shows it too
	System   string // what it says that it is, or empty
}

// ComputerCode has the command for a computer, once.
type ComputerCode struct {
	Frame
	Command string
}

func (*ComputerCode) template() string { return "computer-code" }

// ComputerConfirm asks before a computer may run apps.
type ComputerConfirm struct {
	Frame
	Computer NewComputer
}

func (*ComputerConfirm) template() string { return "computer-confirm" }

func (c *ComputerConfirm) Says() Words {
	return Words{From: "The computer says that it is", Text: c.Computer.System}
}

// ComputerCutOff asks before one is cut off.
type ComputerCutOff struct {
	Frame
	ID, Name string
	Apps     int
}

func (*ComputerCutOff) template() string { return "computer-cut-off" }
