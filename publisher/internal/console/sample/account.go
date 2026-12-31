package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

func init() {
	const keys = "https://login.example.com/account"
	f := frame("Your account", "")
	f.Account = true
	viewer, awful := f, f
	viewer.Viewer = true
	awful.User = Awful
	add("account", &console.Account{Frame: f, Keys: keys})
	add("account-viewer", &console.Account{Frame: viewer, Keys: keys})
	add("awful-account", &console.Account{Frame: awful, Keys: keys})
	add("account-passkey-done", &console.AccountDone{Frame: f, What: "passkey", Done: true})
	add("account-password-done", &console.AccountDone{Frame: f, What: "password", Done: true})
	add("account-cancelled", &console.AccountDone{Frame: f, What: "passkey", Cancelled: true})
	add("account-failed", &console.AccountDone{Frame: f, What: "password"})
}
