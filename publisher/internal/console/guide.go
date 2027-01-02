package console

// Guide leads someone to their first app (docs/23-first-app.md). One step is
// open, those before are done, and the rest are only named.
type Guide struct {
	Frame
	Step    int
	Address string // of the console, to go on at a computer
	Agent   *Agent // the chosen one, or nothing
	Idea    Idea
	App     *Tile // in the last step
	Live    bool
	Failed  bool        // the first version didn't work
	Shared  *Shared     // or nothing
	Invites *InvitesRow // or nothing
}

// The steps.
const (
	StepChoose = iota + 1
	StepConnect
	StepAsk
	StepOpen
)

func (*Guide) template() string { return "guide" }

// Agent is one whose steps we know. Key is in the address.
type Agent struct {
	Key, Name, About string
	Steps            string // whose they are: "claude-code", "claude" or "opencode"
	Command          string // what starts it in a terminal, or nothing
}

// Agents are those to choose from.
var Agents = []Agent{
	{"claude-code", "Claude Code", "In a terminal", "claude-code", "claude"},
	{"claude", "Claude, the app or claude.ai", "In a window or a browser. Also on a phone", "claude", ""},
	{"opencode", "opencode", "In a terminal. Needs version 2", "opencode", "opencode"},
	{"new", "I don’t have one yet", "Start with Claude in your browser. There is nothing to install", "claude", ""},
}

// Agents is for the template.
func (*Guide) Agents() []Agent { return Agents }

// AgentOf finds one, or returns nil.
func AgentOf(key string) *Agent {
	for i := range Agents {
		if Agents[i].Key == key {
			return &Agents[i]
		}
	}
	return nil
}

// Idea is something to ask an agent for. Key is in the address.
type Idea struct{ Key, Name, Text string }

// Ideas are small, better with friends, and work with the plugin's templates.
var Ideas = []Idea{
	{"vote", "A vote", "Make a page where my friends and I can vote on Friday’s film. Everyone can suggest films, and has one vote."},
	{"list", "Who brings what", "Make a shared list for a party: what is needed, and who brings it."},
	{"scores", "Scoreboard", "Make a scoreboard for our game nights: who played, who won, and the standings."},
	{"own", "My own idea", "I have an idea for a small web app. Ask me what it is, then make it."},
}

// Ideas is for the template.
func (*Guide) Ideas() []Idea { return Ideas }

// IdeaOf finds one, or returns the first.
func IdeaOf(key string) Idea {
	for _, i := range Ideas {
		if i.Key == key {
			return i
		}
	}
	return Ideas[0]
}

// Prompt is the text to copy.
func (g *Guide) Prompt() string {
	return g.Idea.Text + " Publish it on " + g.Brand + ". It is my first app there, so guide me."
}

// With is the address that keeps what was chosen, with this idea.
func (g *Guide) With(idea string) string {
	to := "/?"
	if g.Agent != nil {
		to += "agent=" + g.Agent.Key + "&"
	}
	return to + "idea=" + idea + "#now"
}
