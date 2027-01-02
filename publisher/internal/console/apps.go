package console

// Apps is the list of someone's apps.
type Apps struct {
	Frame
	Say      Say
	Also     []Also
	Tiles    []Tile
	More     bool        // one may create another
	Shared   *Shared     // or nothing
	Invites  *InvitesRow // or nothing
	Passkey  bool        // ask whether they want one
	Facts    []string    // at the end
	Together []SharedBar // or
	Unknown  Words       // why there is none, and
	Old      []OldUse    // what was measured last
}

// Shared is the apps of others that one can open (docs/05-shared-with-you.md).
type Shared struct {
	Tiles []Tile
	Note  string // in our words
	Alone bool   // is all that the page has, and the sentence says so
}

// SharedBar is a limit that one's apps share, and each one's part of it.
type SharedBar struct {
	Meter
	Shares []Share
}

// Share is one app's part. The places are percentages.
type Share struct {
	Name     string // empty for what is left of deleted apps
	Text     string
	Color    int // 1 to 5, or 0 for deleted apps
	X, Width string
}

// OldUse is the newest that is known of an app.
type OldUse struct {
	Name string
	Text string
	Age  string
}

func (*Apps) template() string { return "apps" }

// Connect is about one's agent. It is also what someone without an app gets to
// see instead of a list.
type Connect struct {
	Frame
	Shared    *Shared       // or nothing
	Invites   *InvitesRow   // or nothing
	Computers *ComputersRow // or nothing
}

func (*Connect) template() string { return "connect" }
