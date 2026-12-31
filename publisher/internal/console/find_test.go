package console

import (
	"strings"
	"testing"
)

func TestFindingAPerson(t *testing.T) {
	for _, c := range []struct {
		find, full, name string
		want             string // with what is found in brackets, or "" for nobody
	}{
		{"", "Anna Virtanen", "avirta", "Anna Virtanen avirta"},
		{"ann", "Anna Virtanen", "avirta", "[Ann]a Virtanen avirta"},
		{"VIR", "Anna Virtanen", "avirta", "Anna [Vir]tanen a[vir]ta"},
		{"vir ann", "Anna Virtanen", "avirta", "[Ann]a [Vir]tanen a[vir]ta"},
		{"Anna Virtanen (avirta)", "Anna Virtanen", "avirta", "[Anna] [Virtanen] [avirta]"},
		{"anna x", "Anna Virtanen", "avirta", ""},
		{"makinen", "Päivi Mäkinen", "pm", "Päivi [Mäkinen] pm"},
		{"mäk", "Pa Makinen", "pm", "Pa [Mak]inen pm"},
		{"mak", "Ma\u0308kinen", "pm", "[Ma\u0308k]inen pm"}, // the accent apart
		{"a", "Aa", "ba", "[Aa] b[a]"},
		{"b", "", "bob", " [b]o[b]"},
		{"<b>", "", "bob", ""},
		{"()", "", "bob", " bob"},
		{"\u0308", "", "bob", " bob"},
	} {
		text := func(name string) string {
			var b strings.Builder
			for _, p := range marked(c.find, name) {
				if p.Hit {
					b.WriteString("[" + p.Text + "]")
				} else {
					b.WriteString(p.Text)
				}
			}
			return b.String()
		}
		if got := (Guest{Full: c.full, Name: c.name}).Found(c.find); got != (c.want != "") {
			t.Errorf("%q in %q, %q: %t", c.find, c.full, c.name, got)
		} else if got := text(c.full) + " " + text(c.name); c.want != "" && c.want != got {
			t.Errorf("%q: %q, not %q", c.find, got, c.want)
		}
	}
}

func TestInitials(t *testing.T) {
	for want, g := range map[string]Guest{"PM": {Full: "päivi Anna Mäkinen", Name: "x"}, "C": {Full: "Carl"}, "B": {Name: "bob"}, "S": {Full: "<script> (("}, "·": {Full: "!!", Name: "x"}} {
		if got := g.Initial(); got != want {
			t.Errorf("%v: %q, not %q", g, got, want)
		}
	}
}
