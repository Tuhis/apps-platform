package console

import "time"

// The components: each has a template of the same name in templates/parts.html.

// Say is the sentence that a page opens with (D1). It is made of our own words
// and of names, never of what an app or the worker says (D3).
type Say struct {
	Level string // "" is no panel, "warn" is a yellow one and "bad" a red one
	Text  []Phrase
	Help  []string // what to do, each a paragraph
	Send  string   // where the button below sends its form, or no button
	Do    string   // what is on it
}

// Phrase is a part of a sentence that stays together if it can. The name comes
// first.
type Phrase struct {
	Name string // of an app, a person or a secret
	Link string // for the name
	Text string
}

// Also is a single line below the sentence, about an app, or without one about
// what the apps use together.
type Also struct {
	App  string
	Text string // follows the name
}

// State is how an app is, in our own words.
type State struct {
	Kind string // "live", "building", "stopped" or "unknown"
	Text string
}

// Tile is an app on a list.
type Tile struct {
	Name  string
	Link  string // to the app's page here, or to the app if it is someone else's, or none
	Open  string // the address for the round arrow, or none
	By    string // the author, if it is someone else
	State State  // or none
	Gray  bool   // nothing is known about it

	Sharers *Sharers    // on the Share button, or no button
	Share   *SharePanel // while it is open
}

// Meter is how much of something is used.
type Meter struct {
	Name    string
	Value   string // "438"
	Of      string // "of 512 MB"
	Limited bool   // has a bar
	Percent int64  // 0 to 100
	Level   string // "", "high" or "full"
	Warning string // the level in words
}

// Words are someone else's: an app's, the app server's, an agent's.
type Words struct {
	From string // whose, in our words: "The app server says"
	Text string
}

// Time is shown in UTC, and in the person's own zone if the script runs (D12).
type Time = time.Time
