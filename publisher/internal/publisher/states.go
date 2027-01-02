package publisher

import (
	"fmt"
	"strings"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// What the console says about an app. The words are all from here: a state
// that this doesn't know is "Not known", whatever the worker calls it (D3).

const notKnown = "Not known"

// shown is an app's state, for its tile and its page.
// runsOn is where, for after "runs".
func (s *Status) runsOn() string {
	switch {
	case s.home == nil:
		return "in the cloud"
	case s.home.cutOff:
		return "on the person's computer " + s.home.name + ", which was cut off: nobody can open the app, and it can only be deleted"
	}
	return "on the person's computer " + s.home.name
}

// where puts the computer's name into a sentence of ours about the app server, if
// the app is on one.
func (s *Status) where(text string) string {
	if s.home == nil {
		return text
	}
	return strings.NewReplacer("The app server", "The computer "+s.home.name, "the app server", "the computer "+s.home.name).Replace(text)
}

func (s *Status) shown() console.State {
	if v := s.Latest; v != nil && !v.done() && !s.Stopped && !s.paused && s.State != workerAway {
		switch v.State {
		case "queued":
			return console.State{Kind: "building", Text: fmt.Sprintf("Version %d waits for its turn", v.Version)}
		case "building":
			return console.State{Kind: "building", Text: fmt.Sprintf("Building version %d", v.Version)}
		case "starting":
			return console.State{Kind: "building", Text: fmt.Sprintf("Starting version %d", v.Version)}
		}
	}
	switch s.State {
	case "running":
		return console.State{Kind: "live", Text: "Running"}
	case stoppedByOperator:
		return console.State{Kind: "stopped", Text: "Stopped by the operator"}
	case authorPaused:
		return console.State{Kind: "stopped", Text: "Stopped while its author is paused"}
	case crashed:
		return console.State{Kind: "stopped", Text: "Stopped after crashes"}
	case "stopped":
		return console.State{Kind: "stopped", Text: "Stopped"}
	case notOnWorker:
		return console.State{Kind: "stopped", Text: s.where("Not on the app server")}
	case neverWorked:
		return console.State{Kind: "stopped", Text: "No version has worked yet"}
	case neverDeployed:
		return console.State{Kind: "unknown", Text: "Nothing published yet"}
	}
	return console.State{Kind: "unknown", Text: notKnown}
}

// runs says whether there is something to open.
func (s *Status) runs() bool { return s.State == "running" }

// trouble is something wrong with one app. The lower the rank, the worse, as in
// the table "The sentence". That the app server is away, and that all apps
// together are close to a limit, isn't about one app.
type trouble struct {
	Rank  int
	Level string // of console.Say
	Text  string // follows the app's name, or "It"
	Help  string
}

const (
	troubleStopped     = 2
	troubleCrashed     = 3
	troubleNeverWorked = 4
	troubleHit         = 5
	troubleNewest      = 6
)

// hitTexts is what to say about an app that ran into a limit in the last day.
var hitTexts = map[string]string{
	"memory":        " ran out of memory in the last day, and started again by itself.",
	"owner_memory":  " was ended in the last day, because all your apps together ran out of memory. It started again by itself.",
	"server_memory": " was ended in the last day, because the server ran out of memory. It started again by itself.",
	"pids":          " ran into its limit of processes in the last day.",
	"data":          " ran out of room for its data in the last day.",
	"connections":   " ran into its limit of open connections in the last day.",
	"requests":      " turned visitors away in the last day, because it had too many requests at a time.",
	"output":        " printed so much in the last day that its log has gaps.",
	"crashes":       " was stopped in the last day after crashing too often, and runs again.",
}

// trouble finds the worst thing, or returns nil. hits are the app's events of
// the last day, the newest first.
func (s *Status) trouble(hits []Event) *trouble {
	switch {
	case s.Stopped:
		return &trouble{troubleStopped, "bad", " was stopped by the operator.", "Nobody can open it, and it can't be changed until the operator releases it. Ask them why."}
	case s.State == workerAway || s.State == neverDeployed || s.paused:
		return nil
	case s.State == crashed:
		return &trouble{troubleCrashed, "bad", " crashed too often, so it was stopped.", "Ask your agent to read its log and fix the cause. If the cause was elsewhere, such as a service that was down, it only has to be started again."}
	case s.State == neverWorked && s.Latest != nil && !s.Latest.done():
		return nil // the first one is on its way
	case s.State == neverWorked:
		return &trouble{troubleNeverWorked, "bad", " has no version that works yet, so there is nothing to open.", "Ask your agent to look at why the last one failed, and to fix it."}
	case s.State == "stopped" || s.State == notOnWorker:
		return &trouble{troubleCrashed, "bad", " isn't running, and it should be.", "Ask your agent to deploy it again. If that doesn't help, tell the operator."}
	}
	for _, e := range hits {
		if text := hitTexts[e.Kind]; text != "" && eventKinds[e.Kind].limit != "" {
			return &trouble{troubleHit, "warn", text, eventKinds[e.Kind].help}
		}
	}
	if v := s.Latest; v != nil && v.State == "failed" && s.Live != 0 && v.Version > s.Live {
		return &trouble{troubleNewest, "warn", fmt.Sprintf(" still runs version %d, because version %d didn't work.", s.Live, v.Version), "Nothing is lost. Ask your agent to look at why it failed."}
	}
	return nil
}
