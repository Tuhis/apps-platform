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
