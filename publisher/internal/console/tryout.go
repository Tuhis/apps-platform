package console

// Tryout has everything that the script works on, for the gallery and the
// browser tests. The console itself never shows it.
type Tryout struct {
	Frame
	Times   []Time
	Command string
	Points  []TryoutPoint
}

// TryoutPoint is a column of a chart: where it is, of 100, and what it says.
type TryoutPoint struct {
	At   int
	Text string
}

func (*Tryout) template() string { return "tryout" }
