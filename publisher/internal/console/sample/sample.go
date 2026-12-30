// Package sample has every page of the console in every state, with invented
// data. The gallery shows them, and the tests check each.
package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

// Sample is one page. The name is its address in the gallery.
type Sample struct {
	Name string
	Page console.Page
}

var all []Sample

func add(name string, p console.Page) { all = append(all, Sample{name, p}) }

// All has the samples of each file in this package, which add them in init.
func All() []Sample { return all }

// frame is that of a creator called alex.
func frame(title, current string) console.Frame {
	return console.Frame{Brand: "ioio-vibe", Title: title, User: "alex", Current: current}
}

// Awful is what someone may put wherever they can write.
const Awful = `<script>alert(1)</script>"' onload=alert(1) ` + "\u202eabc\u2066" + `javascript:alert(1) </title></style>{{.}}WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW`
