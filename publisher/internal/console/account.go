package console

import "time"

// Account is where one starts to add a passkey or to change one's password. The
// login does both.
type Account struct {
	Frame
	Keys string // the page that lists one's passkeys
}

func (*Account) template() string { return "account" }

// AccountDone is what one comes back to from the login.
type AccountDone struct {
	Frame
	What            string // "passkey", "password" or "removal"
	Done, Cancelled bool   // or it failed
	Lists           bool   // there is a page with one's passkeys

	// After joining, where one was going, as in Joined, and how to try again.
	// Otherwise empty.
	App, Next, Again string
}

func (*AccountDone) template() string { return "account-done" }

// Passkeys are one's own, and the way to remove each.
type Passkeys struct {
	Frame
	Keys     []Passkey
	Password bool   // one has a password too
	Failed   bool   // there is no list
	Other    bool   // the login is signed in to somebody else's account
	Login    string // the login's own list
}

type Passkey struct {
	ID   string
	Name string // which they chose, or empty
	Made time.Time
}

func (*Passkeys) template() string { return "passkeys" }

// Last says that without this one passkey, one couldn't sign in any more.
func (p *Passkeys) Last() bool { return !p.Password && len(p.Keys) == 1 }
