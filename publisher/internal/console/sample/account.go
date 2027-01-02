package sample

import (
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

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
	const again = "/joining/passkey/add"
	add("account-first-passkey-done", &console.AccountDone{Frame: f, What: "passkey", Done: true, Lists: true, App: "plant-diary", Next: "https://plant-diary.apps.example.com", Again: again})
	add("account-first-passkey-cancelled", &console.AccountDone{Frame: f, What: "passkey", Cancelled: true, Next: "https://apps.example.com/", Again: again})
	add("awful-account-first-passkey", &console.AccountDone{Frame: awful, What: "passkey", App: Awful, Next: "https://apps.example.com/", Again: again})
	add("account-failed", &console.AccountDone{Frame: f, What: "password"})
	add("account-removal-done", &console.AccountDone{Frame: f, What: "removal", Done: true, Lists: true})
	add("account-removal-failed", &console.AccountDone{Frame: f, What: "removal", Lists: true})

	f.Title = "Your passkeys"
	awful.Title = f.Title
	made := time.Date(2026, 12, 31, 14, 20, 0, 0, time.UTC)
	two := []console.Passkey{{ID: "k1", Name: "My phone", Made: made}, {ID: "k2", Made: made.Add(-40 * 24 * time.Hour)}}
	add("passkeys", &console.Passkeys{Frame: f, Keys: two, Password: true})
	add("passkeys-last", &console.Passkeys{Frame: f, Keys: two[:1]})
	add("passkeys-none", &console.Passkeys{Frame: f, Password: true})
	add("passkeys-failed", &console.Passkeys{Frame: f, Failed: true, Login: keys})
	add("awful-passkeys", &console.Passkeys{Frame: awful, Keys: []console.Passkey{{ID: "k1", Name: Awful, Made: made}, {ID: "k2", Name: Awful, Made: made}}})
	add("awful-passkeys-other", &console.Passkeys{Frame: awful, Other: true})
}
