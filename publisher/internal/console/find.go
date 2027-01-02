package console

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Finding a person by what one types. The script does the same while one types
// (scripts/console.js), so that a change here needs one there.

// Part is a piece of a name, and whether it is what one looks for.
type Part struct {
	Text string
	Hit  bool
}

// folded is s without case and accents, and for each of its letters the place in
// s of the one that it comes from.
func folded(s string) (letters []rune, from []int) {
	at := 0
	for _, r := range s {
		for _, f := range norm.NFD.String(string(unicode.ToLower(r))) {
			if !unicode.Is(unicode.M, f) {
				letters, from = append(letters, f), append(from, at)
			}
		}
		at++
	}
	return letters, from
}

// words are what has to be found. Brackets are ours, around the username.
func words(find string) (all [][]rune) {
	for _, w := range strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(find)) {
		if f, _ := folded(w); len(f) > 0 {
			all = append(all, f)
		}
	}
	return all
}

// NameWords are the words of a name, as they are compared: without case and accents.
func NameWords(name string) (all []string) {
	for _, w := range words(name) {
		all = append(all, string(w))
	}
	return all
}

// places are where word begins in letters.
func places(letters, word []rune) (all []int) {
	for i := 0; i+len(word) <= len(letters); i++ {
		if string(letters[i:i+len(word)]) == string(word) {
			all = append(all, i)
		}
	}
	return all
}

// marked cuts name into what one looks for and the rest.
func marked(find, name string) (parts []Part) {
	letters, from := folded(name)
	hit := map[int]bool{}
	for _, w := range words(find) {
		for _, i := range places(letters, w) {
			for _, at := range from[i : i+len(w)] {
				hit[at] = true
			}
		}
	}
	at := 0
	for _, r := range name {
		// An accent of its own goes with its letter.
		is := hit[at] || at > 0 && unicode.Is(unicode.M, r) && parts[len(parts)-1].Hit
		if len(parts) == 0 || parts[len(parts)-1].Hit != is {
			parts = append(parts, Part{Hit: is})
		}
		parts[len(parts)-1].Text += string(r)
		at++
	}
	return parts
}

// Found says whether each word that one looks for is in one of the person's
// names.
func (g Guest) Found(find string) bool {
	full, _ := folded(g.Full)
	name, _ := folded(g.Name)
	for _, w := range words(find) {
		if len(places(full, w)) == 0 && len(places(name, w)) == 0 {
			return false
		}
	}
	return true
}

// Found is how many of those who can be added are.
func (f SharingForms) Found() (n int) {
	for _, g := range f.CanAdd {
		if g.Found(f.Find) {
			n++
		}
	}
	return n
}
