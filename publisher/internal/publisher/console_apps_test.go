package publisher

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

func said(say console.Say) string {
	var parts []string
	for _, p := range say.Text {
		if p.Name != "" && p.Link != "/apps/"+p.Name {
			return "no link for " + p.Name
		}
		parts = append(parts, p.Name+p.Text)
	}
	return strings.Join(parts, " ")
}

func lines(also []console.Also) (all []string) {
	for _, a := range also {
		all = append(all, a.App+a.Text)
	}
	return all
}

// an app in one state, by the row of the table that it makes.
func inRow(name string, row int) (Status, []Event) {
	s := Status{App: App{Name: name, Live: 2}, State: "running", Latest: &Version{Version: 2, State: "live"}}
	switch row {
	case troubleAway:
		s.State = workerAway
	case troubleStopped:
		s.Stopped, s.State = true, stoppedByOperator
	case troubleCrashed:
		s.State = crashed
	case troubleNeverWorked:
		s.Live, s.State, s.Latest = 0, neverWorked, &Version{Version: 1, State: "failed"}
	case troubleHit:
		return s, []Event{{Kind: "memory", Value: 512}}
	case troubleNewest:
		s.Latest = &Version{Version: 3, State: "failed"}
	}
	return s, nil
}

var nearLimit = &Together{Memory: 1700 << 20, Disk: 1, Limits: OwnerLimits{MemoryMB: 2048, DiskMB: 30720}}

func TestTheWorstIsTheSentence(t *testing.T) {
	rows := []struct {
		level, text, line string
	}{
		troubleAway:        {"warn", "The app server doesn’t answer right now.", ""},
		troubleStopped:     {"bad", "NAME was stopped by the operator.", ""},
		troubleCrashed:     {"bad", "NAME crashed too often, so it was stopped.", ""},
		troubleNeverWorked: {"bad", "NAME has no version that works yet, so there is nothing to open.", ""},
		troubleHit:         {"warn", "NAME ran out of memory in the last day, and started again by itself.", ""},
		troubleNewest:      {"warn", "NAME still runs version 2, because version 3 didn’t work.", ""},
		troubleShare:       {"warn", "Your apps are close to their shared limit for memory.", ""},
	}
	// Each alone, and with each that is worse, whichever name comes first.
	for row := troubleAway; row <= troubleShare; row++ {
		for worse := troubleAway; worse <= row; worse++ {
			for _, names := range [][2]string{{"a-app", "b-app"}, {"b-app", "a-app"}} {
				var apps []Status
				hits := map[string][]Event{}
				var use *Together
				add := func(name string, row int) {
					if row == troubleShare {
						use = nearLimit
					}
					s, h := inRow(name, row)
					apps, hits[name] = append(apps, s), h
				}
				add(names[0], row)
				if worse != row {
					add(names[1], worse)
				}
				say, also := sentence(apps, hits, use, false)
				want := strings.Replace(rows[worse].text, "NAME", names[1], 1)
				if worse == row {
					want = strings.Replace(rows[row].text, "NAME", names[0], 1)
				}
				if worse != row && rows[worse].level == "bad" && row >= troubleHit {
					want += " The other one is running."
				}
				if got := said(say); got != want || say.Level != rows[worse].level || len(say.Help) != 1 {
					t.Errorf("%d with %d: %q %+v, not %q", row, worse, got, say, want)
				}
				var below []string
				if worse != row {
					below = []string{strings.Replace(rows[row].text, "NAME", names[0], 1)}
				}
				if got := lines(also); !slices.Equal(got, below) {
					t.Errorf("%d with %d: below: %q, not %q", row, worse, got, below)
				}
			}
		}
	}
}

func TestSentenceAboutSeveral(t *testing.T) {
	const run, building, first, empty, odd = 0, -1, -2, -3, -4
	for _, c := range []struct {
		rows []int // of a, b, c ...
		want string
		also string
	}{
		{[]int{run}, "a is running.", ""},
		{[]int{run, run}, "Both apps are running.", ""},
		{[]int{run, building, run, run}, "All four apps are running.", ""},
		{[]int{run, first}, "a is running. b is on its way.", ""},
		{[]int{first}, "a is on its way.", ""},
		{[]int{run, run, empty}, "Two apps are running. c has nothing published yet.", ""},
		{[]int{run, odd}, "a is running. b can’t be checked right now.", ""},
		{[]int{3, run}, "a crashed too often, so it was stopped. The other one is running.", ""},
		{[]int{run, 3, run, run}, "b crashed too often, so it was stopped. The other three are running.", ""},
		{[]int{run, 3, first}, "b crashed too often, so it was stopped.", ""}, // not all others run
		{[]int{run, 3, empty}, "b crashed too often, so it was stopped.", ""},
		{[]int{3, run, 3, building}, "a and c aren’t running, and they should be. The other two are running.", ""},
		{[]int{3, 3, 3, run}, "Three apps aren’t running, and they should be. The other one is running.", ""},
		{[]int{2, 2, 2}, "All three apps were stopped by the operator.", ""},
		{[]int{4, 2, 4}, "b was stopped by the operator.", "a has no version that works yet, so there is nothing to open.|c has no version that works yet, so there is nothing to open."},
		{[]int{4, 4}, "a and b have no version that works yet, so there is nothing to open.", ""},
		{[]int{5, 5}, "a ran out of memory in the last day, and started again by itself.", "b ran out of memory in the last day, and started again by itself."},
		{[]int{6, 5, 3, 5, 6}, "c crashed too often, so it was stopped. The other four are running.", "b ran out of memory in the last day, and started again by itself.|d ran out of memory in the last day, and started again by itself."},
		{[]int{1, 2, 1}, "The app server doesn’t answer right now.", "b was stopped by the operator."},
	} {
		var apps []Status
		hits := map[string][]Event{}
		for i, row := range c.rows {
			s, h := inRow(string(rune('a'+i)), row)
			switch row {
			case building:
				s.Latest = &Version{Version: 3, State: "building"}
			case first:
				s.Live, s.State, s.Latest = 0, neverWorked, &Version{Version: 1, State: "building"}
			case empty:
				s.Live, s.State, s.Latest = 0, neverDeployed, nil
			case odd:
				s.State = "<b>all is well</b>"
			}
			apps, hits[s.Name] = append(apps, s), h
		}
		say, also := sentence(apps, hits, nil, false)
		if got, below := said(say), strings.Join(lines(also), "|"); got != c.want || below != c.also {
			t.Errorf("%v: %q, below %q", c.rows, got, below)
		}
	}
}

func TestSharedLimitsAreCloseAt80Percent(t *testing.T) {
	s, _ := inRow("a", 0)
	for _, c := range []struct {
		memory, disk, memoryLimit, diskLimit int64
		want                                 string
	}{
		{79, 79, 100, 100, "a is running."},
		{80, 0, 100, 100, "Your apps are close to their shared limit for memory."},
		{0, 80, 100, 100, "Your apps are close to their shared limit for disk space."},
		{120, 80, 100, 100, "Your apps are close to their shared limit for memory and disk space."},
		{5000, 5000, 0, 0, "a is running."}, // no limits
	} {
		say, _ := sentence([]Status{s}, nil, &Together{Memory: c.memory << 20, Disk: c.disk << 20, Limits: OwnerLimits{c.memoryLimit, c.diskLimit}}, false)
		if got := said(say); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	if say, _ := sentence([]Status{s}, nil, &Together{Memory: 1 << 40, Limits: OwnerLimits{MemoryMB: 1}, Why: "<b>"}, false); said(say) != "a is running." {
		t.Error(said(say))
	}
}

func TestNumbersInWords(t *testing.T) {
	for n, want := range map[int]string{1: "one", 5: "five", 10: "ten", 11: "eleven", 13: "13"} {
		if got := inWords(n); got != want {
			t.Error(n, got)
		}
	}
}

// has checks a page. What begins with "-" must not be there.
func has(t *testing.T, text string, all ...string) {
	t.Helper()
	for _, s := range all {
		if s, not := strings.CutPrefix(s, "-"); strings.Contains(text, s) == not {
			t.Errorf("%q: there: %v\n%s", s, not, text)
		}
	}
}

const theSteps = "claude plugin marketplace add Tuhis/apps-platform\nclaude plugin install ioio-vibe@ioio-vibe</pre>"

func opens(app string) string { return `class="open" href="https://` + app + `.apps.example.com"` }

func TestNewListOfApps(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	_, text := e.browse(anna, "GET", "/", nil, nil)
	has(t, text, theSteps, "Connect your agent,", `<a href="/" aria-current="page"`, `-class="tile`)

	e.worker.enforced = append(slices.Clone(today), "owner_memory", "disk")
	for i := range maxApps - 1 {
		e.publish(anna, fmt.Sprintf("annas%d", i))
	}
	e.publish(bob, "bobs")
	e.measured()
	_, text = e.browse(anna, "GET", "/", nil, nil)
	has(t, text, "All four apps are running.", opens("annas0"), `href="/apps/annas0"`, "One more", "All your apps together", "124 of 2048 MB", `class="c4"`, "-Deleted apps", "-bobs", "-"+theSteps)
	_, text = e.browse(bob, "GET", "/", nil, nil)
	has(t, text, "bobs", " is running.", "Deleted apps", "400 MB", "-annas")

	// The last one that one may have. A stopped one has nothing to open.
	e.publish(anna, "last")
	e.admin("POST", "/stop/annas1")
	e.app("annas2", func(a *fakeApp) { a.use = args{"events": []Event{{time.Now().Unix() + 1, "memory", 512}}} })
	e.measured()
	_, text = e.browse(anna, "GET", "/", nil, nil)
	has(t, text, " was stopped by the operator.", "The other four are running.", "Stopped by the operator", "-"+opens("annas1"), opens("annas0"), `href="/apps/annas1"`, "-One more",
		`<a class="also" href="/apps/annas2">`, " ran out of memory in the last day")

	// Someone else sees none of it, and gets no more by asking.
	_, text = e.browse(bob, "GET", "/", nil, nil)
	has(t, text, "-annas", "-stopped")
}

// The worker first hears of an app when it gets its first version.
func TestNewListBeforeTheAppServerKnowsAnApp(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole, e.p.wait, e.worker.byTurns = "everyone", 0, true
	for _, app := range []string{"first", "second"} {
		e.must(anna, "create_app", args{"name": app})
		e.ask(anna, app)
		e.waitForLine("first 1")
	}
	_, text := e.browse(anna, "GET", "/", nil, nil)
	has(t, text, "Both apps are on their way.", "Version 1 waits for its turn", "-and it should be", "-Not on the app server")

	e.p.db.Exec(`UPDATE versions SET state = 'failed' WHERE app = 'second'`)
	_, text = e.browse(anna, "GET", "/", nil, nil)
	has(t, text, "has no version that works yet", "No version has worked yet", "-and it should be")
}

func TestNewListWithoutTheAppServer(t *testing.T) {
	e := setup(t)
	e.p.cfg.NewConsole = "everyone"
	e.worker.enforced = today
	e.publish(anna, "todo")
	e.publish(anna, "poll")
	e.measured()
	e.worker.Lock()
	e.worker.blind = true
	e.worker.Unlock()
	_, text := e.browse(anna, "GET", "/", nil, nil)
	has(t, text, "Both apps are running.", "The app server says", "the worker hasn&#39;t looked yet", "Measured last", "Memory 31 of 512 MB", opens("todo"))
	e.worker.Lock()
	e.worker.down = true
	e.worker.Unlock()
	status, text := e.browse(anna, "GET", "/", nil, nil)
	if status != 200 {
		t.Fatal(status)
	}
	has(t, text, "The app server doesn’t answer right now.", `class="tile gray"`, "Not known", "Measured last", "Memory 31 of 512 MB", " ago", `href="/apps/todo"`, `-class="open"`, "-are running", "-All your apps together")
}

func TestNewListByRole(t *testing.T) {
	e, _ := enforced(t)
	e.p.cfg.NewConsole = "everyone"
	e.publish(anna, "todo")
	const isViewer, may, seen = "You can open the apps that people here share with you", "ask the operator to make you a creator", "Whoever publishes here can see your username"
	for _, path := range []string{"/", "/connect"} {
		status, text := e.browse(bob, "GET", path, nil, nil)
		if status != 200 {
			t.Fatal(path, status)
		}
		has(t, text, isViewer, may, seen, "Ask them for the address", `-href="/connect"`, "-claude plugin", "-todo", `-class="tile`, "-change these")
		if status, text := e.browse(dave, "GET", path, nil, nil); status != 403 || strings.Contains(text, "claude plugin") {
			t.Error(path, status)
		}
	}
	_, text := e.browse(anna, "GET", "/connect", nil, nil)
	has(t, text, theSteps, "<pre data-copy>", "Claude Desktop or claude.ai", "Add marketplace", `<a href="/connect" aria-current="page"`,
		"Only you can open a new app.", "There are no backups.", "link to download its data", "The operator can read what your apps print", "a short note about it")

	e.app("todo", func(a *fakeApp) { a.use = args{"crashed": true} })
	e.worker.enforced = today
	_, text = e.browse(anna, "GET", "/", nil, nil)
	has(t, text, "crashed too often", "Ask your agent", "Stopped after crashes", "-"+opens("todo"))
	// What was hers she still finds, and gets at. What to change she isn't told.
	e.role(anna, access.Viewer)
	_, text = e.browse(anna, "GET", "/", nil, nil)
	has(t, text, "crashed too often", `href="/apps/todo"`, "You can’t change these any more, but you can download their data and source.", isViewer, may, seen, "-Ask your agent", "-One more", `-href="/connect"`)
	if status, _ := e.browse(anna, "GET", "/apps/todo", nil, nil); status != 200 {
		t.Error(status)
	}
	_, text = e.browse(anna, "GET", "/connect", nil, nil)
	has(t, text, isViewer, may, seen, "-todo", "-claude plugin")
}
