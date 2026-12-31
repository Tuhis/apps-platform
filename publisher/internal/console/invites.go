package console

// InvitesRow is the way from Apps to one's invites (docs/19-creators-invites.md).
type InvitesRow struct{ Title, Text, Do string }

// Invites is where a creator makes links, each with which one friend becomes a
// creator too.
type Invites struct {
	Frame
	Off    bool // links are switched off
	Free   int  // how many more links one can make
	Links  []InviteLink
	Joined []Invited
}

func (*Invites) template() string { return "invites" }

// InviteLink is one that nobody has used yet.
type InviteLink struct {
	ID      int64
	URL     string
	Until   Time
	Joining bool // someone's account is being made
}

// Invited is someone who joined.
type Invited struct {
	ID, Name string
	At       Time
}

func (i Invited) Face() OperatorWho { return OperatorWho{ID: i.ID, Name: i.Name} }

// InviteEnd asks before a link ends.
type InviteEnd struct {
	Frame
	ID int64
}

func (*InviteEnd) template() string { return "invite-end" }
