package console

// Refused is every answer that isn't what was asked for.
type Refused struct {
	Frame
	Heading string
	Reason  string // our words, with names in them
	Output  Words  // what the app server said, or nothing
	Back    string // another way back than to one's apps
}

func (*Refused) template() string { return "refused" }
func (*Refused) Scripts() bool    { return false }
