package console

// Account is where one starts to add a passkey or to change one's password. The
// login does both.
type Account struct {
	Frame
	Keys string // the login's page that lists one's passkeys
}

func (*Account) template() string { return "account" }

// AccountDone is what one comes back to from the login.
type AccountDone struct {
	Frame
	What            string // "passkey" or "password"
	Done, Cancelled bool   // or it failed
}

func (*AccountDone) template() string { return "account-done" }
