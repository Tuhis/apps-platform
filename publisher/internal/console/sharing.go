package console

import (
	"cmp"
	"strings"
)

// Sharing is the page where an app's author chooses who can open it
// (docs/02-app-access.md).
type Sharing struct {
	Frame
	Notice string // what was just done
	SharingForms
	Link *SharingLink // nil while links are switched off
}

func (*Sharing) template() string { return "sharing" }

// SharingForms are who can open an app, and what changes that. An operator gets
// them too.
type SharingForms struct {
	App      string
	To       string // where the forms go, and with "/everyone" the page that asks first
	Author   string // the name, or empty for the person who looks
	Everyone bool   // can open it, and else its author and the guests
	Guests   []Guest
	CanAdd   []Guest
	Find     string // what one looks for among them, if the script didn’t do it
	Most     bool   // it has as many guests as it can
	NotYet   string // whether that isn't in force, in our words
	Visited  bool   // only who has been here can be added
}

// Guest is someone whom the author let in, or could.
type Guest struct {
	ID    string
	Full  string // first and last name, which they choose. Empty if we don’t know it
	Name  string // the username. Tells them apart from others here
	Shown string // the ID, for who needs it
	Notes []string
}

// Initial is for the round picture: of the first and the last name, or of the
// username.
func (g Guest) Initial() string {
	words := strings.Fields(g.Full)
	if len(words) == 0 {
		return cmp.Or(initial(g.Name), "·")
	}
	both := initial(words[0])
	if len(words) > 1 {
		both += initial(words[len(words)-1])
	}
	return cmp.Or(both, "·")
}

// Tint is one of five colours, the same as on the operator's pages.
func (g Guest) Tint() uint32 { return iconHash(g.ID) % 5 }

// SharingEveryone asks before an app opens to everyone.
type SharingEveryone struct {
	Frame
	App string
}

func (*SharingEveryone) template() string { return "sharing-everyone" }
