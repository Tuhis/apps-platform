package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

func init() {
	const app, name, address = "plant-diary", "WEATHER_API_KEY", "https://plant-diary.apps.example.com"
	f := frame(name+" for "+app, "")
	add("secret", &console.Secret{Frame: f, App: app, Name: name})
	add("secret-new", &console.Secret{Frame: f, App: app, Name: name, New: true})
	add("secret-replace", &console.Secret{Frame: f, App: app, Name: name, Set: true})
	add("secret-remove", &console.SecretRemove{Frame: f, App: app, Name: name})
	add("secret-remove-new", &console.SecretRemove{Frame: f, App: app, Name: name, New: true})

	add("secret-saved", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Set: true, Open: address})
	add("secret-saved-waiting", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Set: true, Waiting: true, Open: address})
	add("secret-saved-away", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Set: true, Away: true, State: console.State{Kind: "unknown", Text: "Not known right now"}})
	add("secret-saved-operator", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Set: true, Open: address,
		Note: "The app server has newer or other secrets than are saved here. Only the operator can settle that."})
	add("secret-saved-stopped", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Set: true, State: console.State{Kind: "stopped", Text: "No version has worked yet"}})
	add("secret-not-saved", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Open: address})
	add("secret-not-known", &console.SecretNow{Frame: f, App: app, Name: name})
	add("secret-removed", &console.SecretNow{Frame: f, App: app, Name: name, Removed: true, Known: true, Open: address})
	add("secret-not-saved-waiting", &console.SecretNow{Frame: f, App: app, Name: name, Known: true, Waiting: true, Open: address})
	add("secret-removed-waiting", &console.SecretNow{Frame: f, App: app, Name: name, Removed: true, Known: true, Waiting: true, Open: address})
	add("secret-not-removed", &console.SecretNow{Frame: f, App: app, Name: name, Removed: true, Known: true, Set: true, Open: address})
	add("secret-failed", &console.SecretFailed{Frame: f, App: app, Name: name,
		Reason: name + " may not have been saved, or " + app + " didn't start with it. Look at the reason below, and try again if in doubt.",
		Output: console.Words{From: "The app server says", Text: "the app exited while starting, with code 1"}})
	add("secret-saved-failed", &console.SecretFailed{Frame: f, App: app, Name: name, Saved: true,
		Reason: name + " is saved, but " + app + " didn’t start with it.",
		Output: console.Words{From: "The app server says", Text: "the app exited while starting, with code 1"}})

	// The longest names that there can be.
	const longApp, longName = "a-very-long-name-for-an-app-of-40-letter", "WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW"
	add("awful-secret", &console.Secret{Frame: f, App: longApp, Name: longName, Set: true})
	add("awful-secret-remove", &console.SecretRemove{Frame: f, App: longApp, Name: longName})
	add("awful-secret-saved", &console.SecretNow{Frame: f, App: Awful, Name: longName, Known: true, Set: true, State: console.State{Kind: "stopped", Text: "Stopped by the operator"}})
	add("awful-secret-failed", &console.SecretFailed{Frame: f, App: longApp, Name: longName, Reason: Awful, Output: console.Words{From: "The app server says", Text: Awful}})
}
