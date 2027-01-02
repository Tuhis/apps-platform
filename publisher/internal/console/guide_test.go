package console_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// Many paste into a terminal, and the first command of two lines may take the
// second one for its own input: "claude plugin install" does.
func TestWhatOnePastesIntoATerminalIsOneLine(t *testing.T) {
	copied := regexp.MustCompile(`(?s)<pre data-copy>(.*?)</pre>`)
	pages := []console.Page{&console.Connect{}}
	for _, a := range console.Agents {
		for step := console.StepConnect; step <= console.StepAsk; step++ {
			pages = append(pages, &console.Guide{Step: step, Agent: console.AgentOf(a.Key), Idea: console.IdeaOf("")})
		}
	}
	n := 0
	for _, p := range pages {
		for _, m := range copied.FindAllStringSubmatch(render(t, p), -1) {
			if n++; strings.Contains(m[1], "\n") {
				t.Errorf("%T: %q", p, m[1])
			}
		}
	}
	if n < 10 {
		t.Error("only", n)
	}
}

func TestEachStepIsThereOnce(t *testing.T) {
	for step := console.StepChoose; step <= console.StepOpen; step++ {
		text := render(t, &console.Guide{Step: step, Agent: console.AgentOf("claude"), App: &console.Tile{Name: "x"}})
		if open, done, later := strings.Count(text, `aria-current="step"`), strings.Count(text, `<li class="done">`), strings.Count(text, `<li class="later">`); open != 1 || done != step-1 || later != 4-step {
			t.Errorf("step %d: %d open, %d done, %d later", step, open, done, later)
		}
	}
}
