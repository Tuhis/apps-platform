package console

import (
	"strings"
	"unicode"
)

// The operator's pages (docs/04-new-console.md, "The operator's pages"). They
// show the most text from others and can do the most, so they load no script
// (D18). They have no field for a secret's name, a log or a link to data (D20).

// OperatorFrame is around each of them.
type OperatorFrame struct {
	Frame
	Tab string // "apps", "people", "repairs", "alarms" or "notes"
}

func (*OperatorFrame) Scripts() bool { return false }

// OperatorApp is a row about an app.
type OperatorApp struct {
	Name  string
	State State
	By    string // the owner's name
	Use   string // "Memory 61 of 512 MB"
}

// OperatorApps is the first page.
type OperatorApps struct {
	OperatorFrame
	Say       Say
	Apps      []OperatorApp
	Strangers []OperatorStranger
	More      int // strangers that aren't shown
}

func (*OperatorApps) template() string { return "operator-apps" }

// OperatorStranger is what only the app server knows. The name is its claim.
type OperatorStranger struct {
	Name  string
	Valid bool // can be an app's name, and so be deleted here
}

// OperatorLimit is a limit and what is used of it.
type OperatorLimit struct {
	Name  string
	Value string
	Own   bool // not everyone's default
	Since Time // may be zero
	Notes []string
}

// OperatorOne is one app.
type OperatorOne struct {
	OperatorFrame
	App      string
	State    State
	Version  int // that runs, or 0
	Owner    OperatorWho
	Stopped  bool // by an operator
	Stranger bool // only the app server knows it
	Limits   []OperatorLimit
	Why      Words  // there are no numbers
	OpenTo   string // who can open it, in our words
	NotYet   string // whether that isn't in force
}

func (*OperatorOne) template() string { return "operator-app" }

// OperatorWho is a person. The ID tells people with the same name apart.
type OperatorWho struct {
	Name     string // empty for someone who never visited
	ID       string
	Role     string // "Creator", "Viewer" or "No role"
	Operator bool
	First    Time // zero for never
	Apps     string
}

// Initial is for the round picture.
func (w OperatorWho) Initial() string {
	for _, r := range w.Name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return strings.ToUpper(string(r))
		}
	}
	return "·"
}

// Tint is one of five colours.
func (w OperatorWho) Tint() uint32 { return iconHash(w.ID) % 5 }

// Shown is the name, or the ID if there is none.
func (w OperatorWho) Shown() string {
	if w.Name == "" {
		return w.ID
	}
	return w.Name
}

// OperatorPeople is everyone who was here or has a role.
type OperatorPeople struct {
	OperatorFrame
	Say    Say
	People []OperatorWho
}

func (*OperatorPeople) template() string { return "operator-people" }

// OperatorPerson is one person.
type OperatorPerson struct {
	OperatorFrame
	Who    OperatorWho
	Limits []OperatorLimit // nil for someone who never visited
	Why    Words
	Apps   []OperatorApp
}

func (*OperatorPerson) template() string { return "operator-person" }

// OperatorRepairs is where the record and the app server disagree, and the last
// rebuild.
type OperatorRepairs struct {
	OperatorFrame
	Say         Say
	Differences []Also
	Access      []OperatorAccess
	People      []OperatorPersonDiffers
	Run         *OperatorRebuild // nil if there never was one
}

func (*OperatorRepairs) template() string { return "operator-repairs" }

// OperatorAccess is someone whom the record lets into an app, but who doesn't
// get in until an operator has decided which side is right.
type OperatorAccess struct {
	App        string
	Whom       string // in our words, before
	Who        *OperatorWho
	Give, Drop string // the pages that ask. Drop may be empty
}

// OperatorPersonDiffers is someone whose role, or being an operator, isn't what
// was set last.
type OperatorPersonDiffers struct {
	Who  OperatorWho
	Text string
}

// OperatorSharing is who can open an app.
type OperatorSharing struct {
	OperatorFrame
	SharingForms
	Link bool // it has an open invite link
}

func (*OperatorSharing) template() string { return "operator-sharing" }

// OperatorAsk is what the access check would answer about everyone and every app.
type OperatorAsk struct {
	OperatorFrame
	Say  Say
	Apps []OperatorAsked
}

func (*OperatorAsk) template() string { return "operator-ask" }

// OperatorAsked is one app there.
type OperatorAsked struct {
	App     string
	Refused []OperatorWho
}

// OperatorClose makes the apps invite-only that nobody has set.
type OperatorClose struct {
	OperatorFrame
	Say    Say
	Open   []OperatorUnset
	Closed []OperatorUnset // earlier
	Any    bool            // one of them can be closed
}

func (*OperatorClose) template() string { return "operator-close" }

// OperatorUnset is an app there.
type OperatorUnset struct{ App, By, Text string }

// OperatorLinks is about invite links. It has no field for a link: whoever has
// one can join.
type OperatorLinks struct {
	OperatorFrame
	Say   Say
	Links []OperatorLink
	Joins []OperatorJoin // that aren't finished
}

func (*OperatorLinks) template() string { return "operator-links" }

type OperatorLink struct {
	App    string
	By     OperatorWho
	Made   Time
	Joined string // how many, in our words
}

// OperatorJoin is someone who is joining. The ID is empty until it is known.
type OperatorJoin struct {
	App, Name, ID string
	Since         Time
	Text          string
}

// OperatorAlarms is what looked like a breakout from the VM.
type OperatorAlarms struct {
	OperatorFrame
	Say    Say
	Open   []OperatorAlarm
	More   int // open ones that aren't shown
	Closed []OperatorAlarm
	Drill  Time // when the last one raised its alarm, or zero
}

func (*OperatorAlarms) template() string { return "operator-alarms" }

// OperatorAlarm is one of them.
type OperatorAlarm struct {
	ID           int64
	Title        string
	Time         Time
	More         int64 // of the same kind, that were only counted
	Acknowledged Time  // zero while it is open
	Words        Words
}

// OperatorRebuild is one run of rebuild-all.
type OperatorRebuild struct {
	Heading        string
	By             string // empty for the command
	Started, Ended Time   // Ended may be zero
	UnderWay       bool
	Apps           []OperatorRebuilt
}

// OperatorRebuilt is what became of an app in it.
type OperatorRebuilt struct {
	Name  string
	State State
	Why   string // our words, about a failure
	Lost  int    // how many secrets, and never which
}

// OperatorNotes is what agents have written.
type OperatorNotes struct {
	OperatorFrame
	Say   Say
	Notes []OperatorNote
	More  int // that aren't shown
}

func (*OperatorNotes) template() string { return "operator-notes" }

// OperatorNote is one of them.
type OperatorNote struct {
	ID    int64
	Title string
	By    string // the person whose agent it is
	ByID  string
	App   string // or none
	Was   string // how the app was then
	Time  Time
	Words Words
}

// OperatorChange is the page below another one that asks before it changes
// something (D15). Its form is sent to its own address.
type OperatorChange struct {
	OperatorFrame
	App     string       // what it is about,
	Who     *OperatorWho // one of
	Note    *OperatorNote
	Alarm   *OperatorAlarm
	Heading []Phrase
	Lines   [][]Phrase
	Error   string // what was wrong with the last try
	Choices []OperatorChoice
	Fields  []OperatorField
	Type    string // the label of a field for a name that has to be typed, or none
	On      string // "on" or "off" for being an operator, sent along with the form
	Button  []Phrase
	Other   string // a second button, for the defaults
	Danger  bool
	Facts   []OperatorFact
	Back    string // where Cancel leads
}

func (*OperatorChange) template() string { return "operator-change" }

// OperatorChoice is one of the roles.
type OperatorChoice struct {
	Value, Name, Text string
	Chosen            bool
}

// OperatorField is for a number.
type OperatorField struct{ Name, Label, Now, Value string }

// OperatorFact is a line below the form.
type OperatorFact struct {
	Text []Phrase
	Mind bool // something to think of first
}
