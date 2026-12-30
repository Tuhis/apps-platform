package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

func init() {
	add("refused", &console.Refused{Frame: frame("That didn't work", ""), Heading: "That didn’t work", Reason: "No app called plant-dairy, or it isn't yours."})
	add("refused-by-the-app-server", &console.Refused{Frame: frame("That didn't work", ""), Heading: "That didn’t work", Reason: "The app server refused.",
		Output: console.Words{From: "The app server says", Text: "plant-diary didn't start:\n\npanic: open /data/plants.db: permission denied\n\tmain.go:41"}})
	bare := frame("No access", "")
	bare.Bare, bare.User = true, "mika"
	add("no-access", &console.Refused{Frame: bare, Heading: "No access", Reason: "You are signed in as mika, but you haven't been given access yet. Ask the person who invited you."})
	add("awful-refused", &console.Refused{Frame: console.Frame{Brand: "ioio-vibe", Title: Awful, User: Awful}, Heading: "That didn’t work", Reason: Awful, Output: console.Words{From: "The app server says", Text: Awful}})
}
