package publisher

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// How an agent's words for a person become one person (docs/02, D14).

// maxNamed is how many people an agent is told of that one name fits.
const maxNamed = 10

// named is whom a username, an email address or a name fits. A username has to
// be exact, and goes before names. Of a name, each word has to be a whole word of
// theirs: one match is enough to let someone in.
func named(text string, among []person) (all []person) {
	if text == "" || text == noName {
		return nil
	}
	if strings.Contains(text, "@") {
		// Never one that somebody wrote into their name. If it is one's username
		// and another's address, it fits both.
		for _, c := range among {
			if c.name == text || c.email != "" && c.email == address(text) {
				all = append(all, c)
			}
		}
		return all
	}
	for _, c := range among {
		if c.name == text {
			all = append(all, c)
		}
	}
	if all != nil {
		return all
	}
	words := console.NameWords(text)
	if len(words) == 0 {
		return nil
	}
	for _, c := range among {
		theirs := console.NameWords(c.full)
		if c.name != noName {
			theirs = append(theirs, console.NameWords(c.name)...)
		}
		if !slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(theirs, w) }) {
			all = append(all, c)
		}
	}
	return all
}

// toAdd finds the one person whom an agent means. The refusal is the same for a
// name that nobody has, for someone without a role and for a username that two
// people have, also if one of them has no role.
func (p *Publisher) toAdd(ctx context.Context, u User, app, text string) (person, error) {
	who, found, err := p.toAddNow(ctx, u, app, text)
	if !found && p.lookAgain(ctx) {
		who, _, err = p.toAddNow(ctx, u, app, text)
	}
	return who, err
}

// toAddNow goes by what is known. found is false if nobody fits.
func (p *Publisher) toAddNow(ctx context.Context, u User, app, text string) (who person, found bool, err error) {
	can, err := p.canBeAdded(ctx)
	if err != nil {
		return person{}, true, err
	}
	all, err := p.known(ctx)
	if err != nil {
		return person{}, true, err
	}
	nobody := refuse("nobody with this name can be added. Your person can choose from a list in the console: %s", p.sharePage(app))
	holders := func(name string) (n int) {
		for _, c := range all {
			if c.name == name {
				n++
			}
		}
		return n
	}
	// Someone's username isn't taken for another's first name.
	if holders(text) > 0 && !slices.ContainsFunc(can, func(c person) bool { return c.name == text }) {
		return person{}, true, nobody
	}
	fits := named(text, can)
	if len(fits) > 1 && !strings.Contains(text, "@") { // the author's namesake is meant, not the author
		fits = slices.DeleteFunc(fits, func(c person) bool { return c.id == u.ID })
	}
	switch {
	case len(fits) == 0:
		return person{}, false, nobody
	case !slices.ContainsFunc(fits, func(c person) bool { return c.name != text }) && holders(text) > 1:
		return person{}, true, nobody
	case len(fits) > 1:
		return person{}, true, p.several(app, "added", fits)
	case holders(fits[0].name) > 1:
		return person{}, true, nobody
	}
	return fits[0], true, nil
}

// several asks back. Nobody is let in or removed on a guess.
func (p *Publisher) several(app, done string, found []person) error {
	e := &userError{text: fmt.Sprintf("this fits %d people, so nobody was %s. Ask your person which one they mean, and give the username. They can also choose in the console: %s", len(found), done, p.sharePage(app))}
	if len(found) > maxNamed {
		return e
	}
	var b strings.Builder
	for _, c := range found {
		fmt.Fprintln(&b, c.shown())
	}
	e.marked = untrusted("Whom it fits, as \"First Last (username)\"", b.String())
	return e
}

// shown never has the full name alone, as people choose it themselves.
func (c person) shown() string {
	if c.full == "" {
		return c.name
	}
	return c.full + " (" + c.name + ")"
}

// foundAs tells the person whom their words were taken for, or is empty if they
// gave the username.
func foundAs(text, done string, c person) string {
	if c.name == text {
		return ""
	}
	return fmt.Sprintf("\nThe one %s has the username %s. Tell your person that and the full name, so that they notice if it is someone else.", done, c.name) +
		untrusted("Full name and username. People choose their full name themselves", c.shown())
}
