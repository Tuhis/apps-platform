package console

import "time"

// ComputersRow is the way to one's computers (docs/20-home-apps.md).
type ComputersRow struct{ Text string }

// Computers are a creator's own, on which their apps can run.
type Computers struct {
	Frame
	Room      int // how many more one can connect
	New       []NewComputer
	Places    []ComputerPlace // where new apps can run
	Lost      string          // the computer that was the default until it was cut off
	Computers []Computer
}

func (*Computers) template() string { return "computers" }

// ComputerPlace is one that new apps can run on by default.
type ComputerPlace struct {
	Value, Name string
	Chosen      bool
}

// Computer is one as it is now or, while it is away, as it was last.
type Computer struct {
	ID, Name string
	Here     bool      // it answers
	Seen     time.Time // when it last did, or zero
	Heard    bool      // the rest is known
	Version  string    // of the platform's program there
	Limits   string
	Open     bool   // its firewall rule is off for apps
	Problem  Words  // why it runs none
	Waiting  string // a newer version of the program, as its owner turned updates off
	Failed   Words  // why the last update wasn't taken
	Apps     []ComputerApp
}

type ComputerApp struct {
	Name   string
	Opened int // addresses at home that it can reach
}

// NewComputer has used a code and isn't confirmed yet.
type NewComputer struct {
	ID, Name string
	Number   string // the computer shows it too
	System   string // what it says that it is, or empty
}

// ComputerCode has the commands for a computer. That with the code is shown once.
type ComputerCode struct {
	Frame
	Install string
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
	Default  bool // new apps run on it
}

func (*ComputerCutOff) template() string { return "computer-cut-off" }
