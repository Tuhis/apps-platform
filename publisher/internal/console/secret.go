package console

// The pages about one secret. None gets its value, and none loads a script (D9).

// Secret is where one enters a value. It is the link that agents give, but
// anyone can make one, so it doesn't say who asked.
type Secret struct {
	Frame
	App, Name string
	Set       bool // there is a value already
	New       bool // the app was never deployed, so nothing restarts
}

func (*Secret) template() string { return "secret" }
func (*Secret) Scripts() bool    { return false }

// SecretRemove asks once more.
type SecretRemove struct {
	Frame
	App, Name string
	New       bool // the app was never deployed
}

func (*SecretRemove) template() string { return "secret-remove" }
func (*SecretRemove) Scripts() bool    { return false }

// SecretNow says how things are after a change. Its address can be opened
// without one, so it gets nothing but how things are now.
type SecretNow struct {
	Frame
	App, Name string
	Removed   bool   // one comes from removing it, not from saving it
	Known     bool   // whether it is set
	Set       bool   // if Known
	Waiting   bool   // the change is saved, and reaches the app by itself (R12)
	Away      bool   // the change is saved, but the app server doesn't say whether the app has it
	Note      string // why the app may not have the change, if that doesn't pass by itself
	Open      string // the app's address, if it runs
	State     State  // of the app, if it doesn't
}

func (*SecretNow) template() string { return "secret-now" }
func (*SecretNow) Scripts() bool    { return false }

// Good says whether what one asked for is so.
func (s *SecretNow) Good() bool { return s.Known && s.Set != s.Removed }

// SecretFailed is the answer to a change that didn't work, or perhaps didn't.
type SecretFailed struct {
	Frame
	App, Name string
	Removing  bool
	Saved     bool   // the change is, and what didn't work came after that
	Reason    string // our words, with names in them
	Output    Words
}

func (*SecretFailed) template() string { return "secret-failed" }
func (*SecretFailed) Scripts() bool    { return false }
