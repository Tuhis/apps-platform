package console

// Refused is every answer that isn't what was asked for.
type Refused struct {
	Frame
	Heading string
	Reason  string // our words, with names in them
	Output  Words  // what the app server said, or nothing
}

func (*Refused) template() string { return "refused" }
func (*Refused) Scripts() bool    { return false }
