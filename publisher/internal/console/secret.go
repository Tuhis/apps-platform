package console

// The pages about one secret. None gets its value, and none loads a script (D9).

// Secret is where one enters a value. It is the link that agents give, but
// anyone can make one, so it doesn't say who asked.
type Secret struct {
	Frame
	App, Name string
	Set       bool // there is a value already
}

func (*Secret) template() string { return "secret" }
func (*Secret) Scripts() bool    { return false }

// SecretRemove asks once more.
type SecretRemove struct {
	Frame
	App, Name string
}

func (*SecretRemove) template() string { return "secret-remove" }
func (*SecretRemove) Scripts() bool    { return false }

// SecretNow says how things are after a change. Its address can be opened
// without one, so it gets nothing but what the app server says now.
type SecretNow struct {
	Frame
	App, Name string
	Removed   bool   // one comes from removing it, not from saving it
	Known     bool   // the app server has answered
	Set       bool   // if Known
	Waiting   bool   // it is set, but the app that runs doesn't have it yet (R12)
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
	Reason    string // our words, with names in them
	Output    Words
}

func (*SecretFailed) template() string { return "secret-failed" }
func (*SecretFailed) Scripts() bool    { return false }
