package publisher

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The list of apps, and Your agent.

func (p *Publisher) appsPage(rw http.ResponseWriter, r *http.Request, u User) error {
	f, err := p.frame(r.Context(), u, "Your apps", "apps")
	if err != nil {
		return err
	}
	apps, together, shared, err := p.appsAndShared(r.Context(), u)
	if err != nil {
		return err
	}
	first, err := p.firstSteps(r.Context(), u, apps)
	if err != nil {
		return err
	}
	var panel *console.SharePanel
	if app := r.URL.Query().Get("share"); app != "" && !f.Viewer {
		if panel, err = p.sharePanel(rw, r, u, app, nil, true); err != nil {
			return err
		}
		f.Title = "Who can open " + app // and it isn't loaded again under one's hands
	} else if f.Follow, err = p.following(r.Context(), "/state", apps, shared, first); err != nil {
		return err
	}
	var invites *console.InvitesRow
	if !f.Viewer {
		if invites, err = p.invitesRow(r.Context(), u); err != nil {
			return err
		}
	}
	if first != nil && panel == nil {
		f.Title = "Your first app"
		pg := p.guide(f, first, r.URL.Query())
		pg.Shared, pg.Invites = p.section(shared, false), invites
		p.awayToo(pg.Shared, shared)
		p.show(rw, http.StatusOK, pg)
		return nil
	}
	if len(apps) == 0 && !f.Viewer {
		pg := &console.Connect{Frame: f, Shared: p.section(shared, false), Invites: invites}
		p.awayToo(pg.Shared, shared)
		p.show(rw, http.StatusOK, pg)
		return nil
	}
	hits := map[string][]Event{}
	for _, a := range apps {
		if hits[a.Name], err = p.hitsSince(r.Context(), a.Name, time.Now().Add(-24*time.Hour).Unix()); err != nil {
			return err
		}
	}
	more := false
	if !f.Viewer {
		if more, err = p.mayCreate(r.Context(), u, apps); err != nil {
			return err
		}
	}
	pg := &console.Apps{Frame: f, More: more, Shared: p.section(shared, len(apps) == 0), Invites: invites}
	if pg.Passkey, err = p.wantsAsking(r.Context(), u); err != nil {
		return err
	}
	if f.Viewer {
		pg.Facts = []string{mayAsk, p.isSeen()}
	}
	if len(apps) == 0 {
		pg.Say = shared.alone()
		p.show(rw, http.StatusOK, pg)
		return nil
	}
	pg.Say, pg.Also = sentence(apps, hits, together, f.Viewer)
	for i := range apps {
		t := p.tile(&apps[i])
		if !f.Viewer {
			records, err := getSharing(r.Context(), p.db, t.Name)
			if err != nil {
				return err
			}
			if s := records[t.Name]; s != nil {
				link, err := p.Invitation(r.Context(), u, t.Name)
				if err != nil {
					return err
				}
				t.Sharers = s.sharers()
				t.Sharers.Link = link.URL != "" && link.Room > 0
			}
		}
		if panel != nil && panel.App == t.Name {
			t.Share = panel
		}
		pg.Tiles = append(pg.Tiles, t)
	}
	if together != nil && together.Why == "" {
		pg.Together = []console.SharedBar{
			shownBar(newSharedBar("Memory", together.Memory, together.Limits.MemoryMB, apps, func(a *AppUse) int64 { return a.Memory })),
			shownBar(newSharedBar("Disk space", together.Disk, together.Limits.DiskMB, apps, func(a *AppUse) int64 { return a.Disk })),
		}
	} else {
		if together != nil {
			pg.Unknown = console.Words{From: "The app server says", Text: together.Why}
		}
		if pg.Old, err = p.oldUse(r.Context(), apps); err != nil {
			return err
		}
	}
	p.show(rw, http.StatusOK, pg)
	return nil
}

func (p *Publisher) connectPage(rw http.ResponseWriter, r *http.Request, u User) error {
	f, err := p.frame(r.Context(), u, "Your agent", "agent")
	if err != nil {
		return err
	}
	if f.Viewer { // has nothing to connect
		return p.appsPage(rw, r, u)
	}
	row, err := p.computersRow(r.Context(), u)
	if err != nil {
		return err
	}
	p.show(rw, http.StatusOK, &console.Connect{Frame: f, Computers: row})
	return nil
}

func (p *Publisher) tile(s *Status) console.Tile {
	t := console.Tile{Name: s.Name, Link: "/apps/" + s.Name, State: s.shown()}
	t.Gray = t.State.Text == notKnown
	if s.runs() {
		t.Open = p.appURL(s.Name)
	}
	return t
}

// mayCreate says whether there is room for another app, in the cloud or at home.
func (p *Publisher) mayCreate(ctx context.Context, u User, apps []Status) (bool, error) {
	cloud, home := 0, 0
	for _, a := range apps {
		if a.Computer == "" {
			cloud++
		} else {
			home++
		}
	}
	if cloud < maxApps || home >= maxHomeApps {
		return cloud < maxApps, nil
	}
	theirs, err := p.computers(ctx, "owner = $1", u.ID)
	return len(theirs) > 0, err
}

// awaySince is for a computer that doesn't answer.
func awaySince(c *computer) string {
	if c.seen.IsZero() {
		return "It hasn’t been here yet."
	}
	return "It was last here " + roughly(time.Since(c.seen)) + " ago."
}

func shownBar(b sharedBar) console.SharedBar {
	s := console.SharedBar{Meter: console.Meter{Name: b.Name, Value: b.Text, Limited: b.Limited, Percent: b.Percent, Level: b.Level, Warning: b.Warning()}}
	for _, a := range b.Shares {
		s.Shares = append(s.Shares, console.Share(a))
	}
	return s
}

// oldUse is what the history has, for when nobody knows how it is now.
func (p *Publisher) oldUse(ctx context.Context, apps []Status) (all []console.OldUse, err error) {
	for _, a := range apps {
		use, at, err := p.lastUse(ctx, a.Name)
		if err != nil {
			return nil, err
		}
		if use != nil {
			all = append(all, console.OldUse{Name: a.Name, Age: roughly(time.Since(at)) + " ago",
				Text: fmt.Sprintf("Memory %s, data %s", ofLimit(use.Memory, use.Limits.MemoryMB), ofLimit(use.Data, use.Limits.DataMB))})
		}
	}
	return all, nil
}

// inWords writes a number up to twelve as a word.
func inWords(n int) string {
	if words := strings.Fields("no one two three four five six seven eight nine ten eleven twelve"); n >= 0 && n < len(words) {
		return words[n]
	}
	return fmt.Sprint(n)
}

// curly has the apostrophes that the pages use. Agents get some of our
// sentences too, with plain ones.
func curly(s string) string { return strings.ReplaceAll(s, "'", "’") }

// The ranks of the table "The sentence" that aren't about one app.
const (
	troubleAway   = 1
	troubleHome   = 5
	troubleCutOff = 4
	troubleShare  = 7
)

const (
	maxAlso = 2

	formerCan = "You can't change these any more, but you can download their data and source."
	mayAsk    = "To publish your own, ask the operator to make you a creator."
	isSeen    = "Whoever publishes here can see your name and username, so that they can share an app with you. Their AI agents can find you by them%s. The apps you open get both too."
)

// ofSeveral is what to say if several apps have the same trouble. Apps with the
// yellow ones differ too much, so there one is the sentence, and others are lines.
var ofSeveral = map[int]trouble{
	troubleStopped:     {Text: " were stopped by the operator.", Help: "Nobody can open them, and they can't be changed until the operator releases them. Ask them why."},
	troubleCrashed:     {Text: " aren't running, and they should be.", Help: "Ask your agent to read their logs, to fix the cause and to deploy them again. If that doesn't help, tell the operator."},
	troubleNeverWorked: {Text: " have no version that works yet, so there is nothing to open.", Help: "Ask your agent to look at why the last ones failed, and to fix them."},
}

type troubled struct {
	app string // or empty
	trouble
}

// troubles finds the worst of each app, and of all together. The worst is first.
func troubles(apps []Status, hits map[string][]Event, t *Together) (all []troubled) {
	away := false
	homes := map[string]bool{}
	for i := range apps {
		s := &apps[i]
		away = away || s.State == workerAway && s.home == nil
		if h := s.home; h != nil && !homes[h.id] && (h.cutOff || s.State == workerAway) {
			homes[h.id] = true
			if h.cutOff {
				all = append(all, troubled{"", trouble{troubleCutOff, "bad", "The computer " + h.name + " was cut off, so nobody can open the apps there.", "They can’t be changed either. Delete those that you no longer need."}})
			} else {
				all = append(all, troubled{"", trouble{troubleHome, "warn", "The computer " + h.name + " doesn't answer.", awaySince(h) + " Its apps are back when it is on and connected."}})
			}
		}
		if found := s.trouble(hits[s.Name]); found != nil && (s.home == nil || !s.home.cutOff) {
			all = append(all, troubled{s.Name, *found})
		}
	}
	if away {
		all = append(all, troubled{"", trouble{troubleAway, "warn", "The app server doesn't answer right now.", "Your apps may be away too. Nothing is lost, and there is nothing you need to do."}})
	}
	if t != nil && t.Why == "" {
		memory := newBar("", "", t.Memory, t.Limits.MemoryMB<<20).Level != ""
		disk := newBar("", "", t.Disk, t.Limits.DiskMB<<20).Level != ""
		what, help := "memory", "All your apps share one amount of memory. Let one of them use less, or delete one that you no longer need."
		if disk {
			what, help = "disk space", "All your apps share one amount of disk space. When it is full, nothing new can be published. Let one of them keep less, or delete one that you no longer need."
		}
		if memory && disk {
			what, help = "memory and disk space", "All your apps share them. When the disk space is full, nothing new can be published. Let one of them use less, or delete one that you no longer need."
		}
		if memory || disk {
			all = append(all, troubled{"", trouble{troubleShare, "warn", "Your apps are close to their shared limit for " + what + ".", help}})
		}
	}
	slices.SortFunc(all, func(a, b troubled) int { return cmp.Or(a.Rank-b.Rank, strings.Compare(a.app, b.app)) })
	return all
}

// sentence is what the page opens with, and the lines below it. Someone without
// apps gets another: see alone.
func sentence(apps []Status, hits map[string][]Event, t *Together, viewer bool) (say console.Say, also []console.Also) {
	name := func(app, text string) console.Phrase {
		return console.Phrase{Name: app, Link: "/apps/" + app, Text: curly(text)}
	}
	all := troubles(apps, hits, t)
	switch {
	case len(all) == 0:
		say.Text = calm(apps)
	default:
		worst := all[0]
		same := 1
		for worst.app != "" && ofSeveral[worst.Rank].Text != "" && same < len(all) && all[same].Rank == worst.Rank {
			same++
		}
		say.Level = worst.Level
		help := worst.Help
		if same > 1 {
			many := ofSeveral[worst.Rank]
			help = many.Help
			// Up to two are named. The tiles say which of more it is.
			if same == 2 {
				say.Text = []console.Phrase{name(all[0].app, " and"), name(all[1].app, many.Text)}
			} else if same == len(apps) {
				say.Text = []console.Phrase{{Text: curly("All " + inWords(same) + " apps" + many.Text)}}
			} else {
				say.Text = []console.Phrase{{Text: curly(capital(inWords(same)) + " apps" + many.Text)}}
			}
		} else if worst.app != "" {
			say.Text = []console.Phrase{name(worst.app, worst.Text)}
		} else {
			say.Text = []console.Phrase{{Text: curly(worst.Text)}}
		}
		if rest := len(apps) - same; worst.Level == "bad" && rest > 0 && running(apps) == rest {
			if rest == 1 {
				say.Text = append(say.Text, console.Phrase{Text: "The other one is running."})
			} else {
				say.Text = append(say.Text, console.Phrase{Text: "The other " + inWords(rest) + " are running."})
			}
		}
		if !viewer || worst.Rank == troubleAway {
			say.Help = []string{curly(help)}
		}
		for _, o := range all[same:min(len(all), same+maxAlso)] {
			also = append(also, console.Also{App: o.app, Text: curly(o.Text)})
		}
	}
	if viewer {
		// They can do nothing about what is wrong, but still get at what they had.
		say.Help = append(say.Help, curly(formerCan))
	}
	return say, also
}

func running(apps []Status) (n int) {
	for i := range apps {
		if apps[i].runs() {
			n++
		}
	}
	return n
}

// calm is the sentence when nothing is wrong. That doesn't mean that all run.
func calm(apps []Status) (text []console.Phrase) {
	var run, unknown, coming, empty []string
	for i := range apps {
		s := &apps[i]
		switch {
		case s.runs():
			run = append(run, s.Name)
		case s.shown().Kind == "building":
			coming = append(coming, s.Name)
		case s.State == neverDeployed:
			empty = append(empty, s.Name)
		default:
			unknown = append(unknown, s.Name)
		}
	}
	add := func(names []string, one, many string) {
		switch n := len(names); {
		case n == 1:
			text = append(text, console.Phrase{Name: names[0], Link: "/apps/" + names[0], Text: curly(one)})
		case n == len(apps) && n == 2:
			text = append(text, console.Phrase{Text: curly("Both apps" + many)})
		case n == len(apps) && n > 2:
			text = append(text, console.Phrase{Text: curly("All " + inWords(n) + " apps" + many)})
		case n > 1:
			text = append(text, console.Phrase{Text: curly(capital(inWords(n)) + " apps" + many)})
		}
	}
	add(run, " is running.", " are running.")
	add(unknown, " can't be checked right now.", " can't be checked right now.")
	add(coming, " is on its way.", " are on their way.")
	add(empty, " has nothing published yet.", " have nothing published yet.")
	return text
}

// isSeen says what others here learn about someone.
func (p *Publisher) isSeen() string {
	if p.cfg.PeopleFromLogin {
		return fmt.Sprintf(isSeen, ", and by your email address, which isn’t shown to them")
	}
	return fmt.Sprintf(isSeen, "")
}
