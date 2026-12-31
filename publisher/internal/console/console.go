// Package console draws the pages of the console (../../../docs/04-new-console.md).
// It gets plain structs and gives back HTML, and knows neither the database nor
// the worker. Routes, access and actions are the publisher's.
//
// Each page is a struct that embeds Frame, with a template of its own in
// templates/ and samples in sample/, which the gallery and the tests show.
package console

import (
	"bytes"
	"embed"
	"html/template"
	"strings"
	"time"
	"unicode"
)

//go:embed templates/*.html
var templates embed.FS

// No function here may return template.HTML or one of its kin: text from
// elsewhere is on every page.
var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"asset":  Asset,
	"icon":   newIcon,
	"utc":    func(t time.Time) string { return t.UTC().Format("2 Jan 2006, 15:04") + " UTC" },
	"marked": marked,
	"iso":    func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
}).ParseFS(templates, "templates/*.html"))

// Frame is what every page has around it.
type Frame struct {
	Brand    string // the platform's name
	Title    string // of the window
	User     string // the name one is signed in with
	Current  string // the menu's entry for this page: "apps", "agent", "operator" or none
	Viewer   bool   // has nothing to connect
	Operator bool   // gets the third entry
	Account  bool   // has a page for how one signs in
	Bare     bool   // no menu
	Follow   Follow // or nothing
}

// Follow is for a page that loads again when something on it has changed. The
// script asks the address, and State is what that answers as long as the page
// is true.
type Follow struct {
	Address string
	State   string
	Busy    bool // something is under way, so ask often
}

func (f *Frame) frame() *Frame { return f }

// Initial is for the round button.
func (f *Frame) Initial() string {
	for _, r := range f.User {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return strings.ToUpper(string(r))
		}
	}
	return "·"
}

// Scripts says whether the page may load our script. Pages where one types a
// secret and refusals say no (D9).
func (*Frame) Scripts() bool { return true }

// Page is one of the structs here.
type Page interface {
	frame() *Frame
	Scripts() bool
	template() string
}

const policy = "default-src 'none'; style-src 'self'; font-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'; require-trusted-types-for 'script'; trusted-types 'none'"

// Policy is the content policy that the page has to be sent with.
func Policy(p Page) string {
	if p.Scripts() {
		return policy + "; script-src 'self'; connect-src 'self'"
	}
	return policy
}

// Render draws a page.
func Render(p Page) ([]byte, error) {
	var b bytes.Buffer
	if err := pages.ExecuteTemplate(&b, p.template(), p); err != nil {
		return nil, err
	}
	return bytes.Map(noTurning, b.Bytes()), nil
}

// noTurning leaves out the characters that set the direction of what follows.
// <bdi> holds names and others' words apart from ours, but one of these that is
// never closed gets out of it. Scripts that run from right to left don't need
// them.
func noTurning(r rune) rune {
	if r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
		return -1
	}
	return r
}
