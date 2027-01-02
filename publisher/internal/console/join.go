package console

import (
	"bytes"
	"net/http"
	"time"
)

// The pages for people who open an invite link (docs/03-invite-links.md). Most of
// them have no account yet, so these have no menu and say no name but the app's
// and its author's. Their Frame needs only a Title.
//
// Without a login the proxy lets nothing through for them but JoinStyles, so they
// load nothing else. Only Joining, which needs the login and has nothing secret,
// loads the script: joining can take a few seconds.

// JoinStyles is the address of what ServeJoinStyles answers.
const JoinStyles = "/console.css"

// joinStyles are the console's, without the fonts.
var joinStyles = func() (all []byte) {
	for line := range bytes.Lines(assets["console.css"]) {
		if !bytes.HasPrefix(line, []byte("@font-face")) {
			all = append(all, line...)
		}
	}
	return all
}()

func ServeJoinStyles(rw http.ResponseWriter, _ *http.Request) {
	h := rw.Header()
	h.Set("Content-Type", types[".css"])
	h.Set("Cache-Control", "public, max-age=300") // no hash in the address
	rw.Write(joinStyles)
}

// Where App is empty, the link is one that makes creators
// (docs/16-creator-links.md), and Open leads to how one connects an agent.

// Join is the page of the link itself.
type Join struct {
	Frame
	App, From string // the author's name
	New       string // where one makes an account, or empty if none can be made
	GoOn      string // where one goes on who began to make one called Name, or empty
	Name      string
}

func (*Join) template() string { return "join" }
func (*Join) Scripts() bool    { return false }

// Joining is for someone with an account, whose name is the Frame's User.
type Joining struct {
	Frame
	App, From string
	For       string // sent back, to tell whether another link was opened since
}

func (*Joining) template() string { return "joining" }

// Joined leads to the app.
type Joined struct {
	Frame
	App, Open string
}

func (*Joined) template() string { return "joined" }
func (*Joined) Scripts() bool    { return false }

// JoinNew is where one chooses a username.
type JoinNew struct {
	Frame
	App, To string
	Form    string // sent back, so that sending it twice makes one account
	Name    string // what they chose before, if that can't be
	Wrong   string // why
}

func (*JoinNew) template() string { return "join-new" }
func (*JoinNew) Scripts() bool    { return false }

// JoinedNew shows the one-time password.
type JoinedNew struct {
	Frame
	App, Open, Name, Password string
	Soon                      bool // the app may not open at once
}

func (*JoinedNew) template() string { return "joined-new" }
func (*JoinedNew) Scripts() bool    { return false }

// JoinPerson is where someone new says who they are
// (docs/24-joining-without-a-one-time-password.md).
type JoinPerson struct {
	Frame
	App, To                      string
	Form                         string // as in JoinNew
	First, Last, Email, Username JoinField
	GoOn                         string // where one goes on with this username, if one began with it
}

func (*JoinPerson) template() string { return "join-person" }
func (*JoinPerson) Scripts() bool    { return false }

// JoinField is what someone typed, and why it can't be that.
type JoinField struct {
	Value, Wrong string

	// What is the same each time.
	Name, Label, Help, Type, Complete string
	Longest                           int
	Plain                             bool // no capitals and no corrections
	Focus                             bool
}

// Fields are in the order of the page. The first one that is wrong has the focus.
func (p *JoinPerson) Fields() []JoinField {
	fix := func(f JoinField, name, label, help, kind, complete string, longest int, plain bool) JoinField {
		return JoinField{f.Value, f.Wrong, name, label, help, kind, complete, longest, plain, false}
	}
	all := []JoinField{
		fix(p.First, "first", "First name", "", "text", "given-name", 100, false),
		fix(p.Last, "last", "Last name", "", "text", "family-name", 100, false),
		fix(p.Email, "email", "Email address", "", "email", "email", 254, true),
		fix(p.Username, "username", "Username", "You sign in with it, and it can’t be changed later.", "text", "username", 100, true),
	}
	at := 0
	for i, f := range all {
		if f.Wrong != "" {
			at = i
			break
		}
	}
	all[at].Focus = true
	return all
}

// JoinOn leads to the login, where they choose a password.
type JoinOn struct {
	Frame
	To string
}

func (*JoinOn) template() string { return "join-on" }
func (*JoinOn) Scripts() bool    { return false }

// JoinOther is for a browser in which the login knew somebody else than who began
// to make the account Name. That is the Frame's User.
type JoinOther struct {
	Frame
	App, From string
	For       string // as in Joining
	Name      string
}

func (*JoinOther) template() string { return "join-other" }

// FirstPasskey asks for one after joining. The script shows the question only if
// the browser can have one, and otherwise leads on.
type FirstPasskey struct {
	Frame
	App, Open string
}

func (*FirstPasskey) template() string { return "first-passkey" }

// JoinFailed says why someone can't join. Its Title is the heading.
type JoinFailed struct {
	Frame
	Reason string
}

func (*JoinFailed) template() string { return "join-failed" }
func (*JoinFailed) Scripts() bool    { return false }

// SharingLink is an app's invite link, for its author.
type SharingLink struct {
	App    string
	OnList bool   // as in SharingForms
	URL    string // empty if there is none
	Room   int    // for so many more people, also if there is none
	Why    string // the last one ended, if its author didn't do it
}

// JoinedAt is the note about a guest who came through the link.
func JoinedAt(t time.Time) string {
	return "Joined through the link, " + t.UTC().Format("2 Jan 2006")
}
