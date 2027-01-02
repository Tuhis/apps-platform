package publisher

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// What the operator's pages show: no more than the commands do, and no data,
// source, secrets' names or logs (docs/04-new-console.md, D20).

// The app server is less trusted, and could name any number of apps.
const maxStrangers = 50

// The oldest wait until some are closed.
const maxNotesShown = 100

// counted is "one app" or "three apps".
func counted(n int, one, more string) string {
	if n == 1 {
		return "one " + one
	}
	return inWords(n) + " " + more
}

func phrase(text string) console.Phrase { return console.Phrase{Text: text} }

// shortName is for a name that the app server made up.
func shortName(s string) string { return short(s, 60) }

// short is one line of at most n letters and a sign that more was cut.
func short(s string, n int) string {
	s = strings.Join(strings.Fields(clean(s)), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func operatorRow(s *Status, by string) console.OperatorApp {
	row := console.OperatorApp{Name: s.Name, State: s.shown(), By: by}
	if s.Use != nil {
		row.Use = "Memory " + inMB(s.Use.Memory) + " MB"
		if of := s.Use.Limits.MemoryMB; of > 0 {
			row.Use = fmt.Sprintf("Memory %s of %d MB", inMB(s.Use.Memory), of)
		}
	}
	return row
}

func (p *Publisher) operatorApps(rw http.ResponseWriter, r *http.Request, u User) error {
	all, there, _, workerErr, err := p.statuses(r.Context(), "true")
	if err != nil {
		return err
	}
	names, err := p.names(r.Context())
	if err != nil {
		return err
	}
	page := &console.OperatorApps{}
	owners := map[string]bool{}
	stopped, missing := 0, 0
	for i := range all {
		s := &all[i]
		owners[s.Owner] = true
		switch s.State {
		case stoppedByOperator, authorPaused, crashed, "stopped":
			stopped++
		case notOnWorker:
			missing++
		}
		page.Apps = append(page.Apps, operatorRow(s, names[s.Owner]))
		delete(there, s.Name)
	}
	for i, name := range slices.Sorted(maps.Keys(there)) {
		if i == maxStrangers {
			page.More = len(there) - i
			break
		}
		page.Strangers = append(page.Strangers, console.OperatorStranger{Name: shortName(name), Valid: appRE.MatchString(name)})
	}
	say := &page.Say
	switch {
	case len(all) == 0:
		say.Text = []console.Phrase{phrase("No apps yet.")}
	default:
		say.Text = []console.Phrase{phrase(capital(counted(len(all), "app", "apps")) + " from " + counted(len(owners), "person", "people") + ".")}
	}
	switch {
	case workerErr != nil:
		say.Level = "warn"
		say.Text = append(say.Text, phrase("The app server doesn’t answer."))
		say.Help = []string{"So how they are isn’t known now. Changes that need it don’t work until it is back."}
	default:
		if stopped > 0 {
			say.Text = append(say.Text, phrase(capital(counted(stopped, "is", "are"))+" stopped."))
		}
		if missing > 0 {
			say.Text = append(say.Text, phrase(capital(counted(missing, "is", "are"))+" missing on the app server."))
			say.Help = []string{"Repairs can bring back what the app server has lost."}
		}
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: apps", "apps"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// anApp is one that the record or, if s is nil, only the app server knows.
type anApp struct {
	s     *Status
	owner console.OperatorWho
	use   *usage
	there bool // on the app server
	state console.State
}

func (p *Publisher) findApp(ctx context.Context, app string) (*anApp, error) {
	none := refuse("there is no app called %q", app)
	if !appRE.MatchString(app) {
		return nil, none
	}
	all, there, use, workerErr, err := p.statuses(ctx, "name = $1", app)
	if err != nil {
		return nil, err
	}
	w, ok := there[app]
	if len(all) == 0 {
		if workerErr != nil {
			return nil, told(workerErr)
		}
		if !ok {
			return nil, none
		}
		state := console.State{Kind: "unknown", Text: "Not known"}
		switch w.State {
		case "running":
			state = console.State{Kind: "live", Text: "Running"}
		case "stopped":
			state = console.State{Kind: "stopped", Text: "Stopped"}
		}
		return &anApp{state: state, there: true}, nil
	}
	names, err := p.names(ctx)
	if err != nil {
		return nil, err
	}
	s := &all[0]
	return &anApp{s: s, owner: console.OperatorWho{ID: s.Owner, Name: names[s.Owner]}, use: use, there: ok || workerErr != nil, state: s.shown()}, nil
}

// limitTexts are how the pages name them.
var limitTexts = map[string]string{"memory": "Memory", "cpu": "CPU", "data": "Data", "disk": "Disk space"}

func limitText(name string, n int64) string {
	if name == "cpu" {
		return cores(n)
	}
	return fmt.Sprintf("%d MB", n)
}

// limitRows shows limits as the command does: what is set, else what is in force.
func limitRows(known []allowance, set, inForce any, since map[string]time.Time) (rows []console.OperatorLimit) {
	for _, a := range known {
		row := console.OperatorLimit{Name: limitTexts[a.name], Value: "Not known"}
		now := *a.of(inForce)
		if n := *a.of(set); n != 0 {
			row.Own, row.Since, row.Value = true, since[a.name], limitText(a.name, n)
			if now != 0 && now != n {
				row.Notes = append(row.Notes, "The app server still has "+limitText(a.name, now)+".")
			}
		} else if now != 0 {
			row.Value = limitText(a.name, now)
		}
		rows = append(rows, row)
	}
	return rows
}

// limitsSince says when each limit got its value, from the audit log: of an app
// since it was created, or of a person if app is "".
func (p *Publisher) limitsSince(ctx context.Context, app, user string) (map[string]time.Time, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT time, detail FROM audit WHERE event = 'limits.changed' AND app = $1
		AND id > (SELECT coalesce(max(id), 0) FROM audit WHERE app = $1 AND event = 'app.created') ORDER BY id`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	since := map[string]time.Time{}
	for rows.Next() {
		var at int64
		var detail string
		if err := rows.Scan(&at, &detail); err != nil {
			return nil, err
		}
		if app == "" {
			mine := false
			if detail, mine = strings.CutPrefix(detail, user+": "); !mine {
				continue
			}
		}
		for _, set := range strings.Fields(detail) {
			name, _, _ := strings.Cut(set, "=")
			since[name] = time.Unix(at, 0)
		}
	}
	return since, rows.Err()
}

// appLimitRows are for the app's page, and for the one to change them.
func (p *Publisher) appLimitRows(ctx context.Context, a *anApp) ([]console.OperatorLimit, error) {
	record, err := p.orders(ctx, a.s.Name)
	if err != nil {
		return nil, err
	}
	since, err := p.limitsSince(ctx, a.s.Name, "")
	if err != nil {
		return nil, err
	}
	set, inForce := record[a.s.Name].Limits, Limits{}
	if a.s.Use != nil {
		inForce = a.s.Use.Limits
	}
	rows := limitRows(appAllowances, &set, &inForce, since)
	if u := a.s.Use; u != nil {
		rows[0].Notes = append(rows[0].Notes, "Uses "+inMB(u.Memory)+" MB, at most "+inMB(u.MemoryPeak)+" MB in the last hour.")
		rows[1].Notes = append(rows[1].Notes, "Uses "+cores(u.MilliCPU)+".")
		rows[2].Notes = append(rows[2].Notes, "Uses "+inMB(u.Data)+" MB.")
	}
	for i := range rows {
		if rows[i].Own && !a.there {
			rows[i].Notes = append(rows[i].Notes, "The app server gets it with the next deployment.")
		}
	}
	return rows, nil
}

func (p *Publisher) operatorApp(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	a, err := p.findApp(r.Context(), app)
	if err != nil {
		return err
	}
	page := &console.OperatorOne{App: app, State: a.state, Stranger: a.s == nil, Owner: a.owner}
	if a.s != nil {
		page.Stopped = a.s.Stopped
		if a.s.runs() {
			page.Version = a.s.Live
		}
		if page.Limits, err = p.appLimitRows(r.Context(), a); err != nil {
			return err
		}
		page.Why = whyNoNumbers(a.use)
		shared, err := p.sharedNow(r.Context(), app)
		if err != nil {
			return err
		}
		switch n := len(shared.Guests); {
		case shared.Everyone:
			page.OpenTo = "Everyone who has access here."
		case n > 0:
			page.OpenTo = "Its author and " + counted(n, "guest", "guests") + "."
		default:
			page.OpenTo = "Only its author."
		}
		page.NotYet = shared.notInForce(untilDecided)
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: "+app, "apps"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

func whyNoNumbers(use *usage) console.Words {
	return console.Words{From: "There are no numbers now. The app server says", Text: use.Why}
}

var roleTexts = map[access.Role]string{access.Creator: "Creator", access.Viewer: "Viewer", "": "No role"}

func whoIs(u person, now *access.Standing, paused map[string]*pausedPerson) console.OperatorWho {
	one := paused[u.id]
	if one == nil {
		one = &pausedPerson{}
	}
	var deletion time.Time
	if one.why == whyGone {
		deletion = one.deletion()
	}
	return console.OperatorWho{Paused: one.since, Gone: one.why == whyGone, Deletion: deletion, Held: one.held, AtOnce: one.atOnce, Unsure: one.unsure, Name: u.name, ID: u.id, Role: roleTexts[now.Roles[u.id]], Operator: now.Operators[u.id], First: u.firstSeen,
		Apps: capital(counted(u.apps, "app", "apps")) + ".", Invites: u.invites, InvitedBy: u.invitedBy,
		NoAgent: u.noAgent && now.Roles[u.id] == access.Creator}
}

func (p *Publisher) operatorPeople(rw http.ResponseWriter, r *http.Request, u User) error {
	if q := r.URL.Query(); q.Has("id") { // of the form for someone who never visited
		id := strings.TrimSpace(q.Get("id"))
		if !access.UserID.MatchString(id) {
			return refuse("that isn't the ID of a login. It has only letters, digits and hyphens")
		}
		http.Redirect(rw, r, operatorPerson(id), http.StatusSeeOther)
		return nil
	}
	people, err := p.people(r.Context())
	if err != nil {
		return err
	}
	now, err := p.standing(r.Context())
	if err != nil {
		p.log.Error("asking for the roles", "err", err)
		return errCantAsk
	}
	paused, err := p.pausedOrUnsure(r.Context())
	if err != nil {
		return err
	}
	page := &console.OperatorPeople{}
	var waiting, rest []console.OperatorWho
	for _, u := range people {
		// An operator got in, so they wait for nothing.
		if who := whoIs(u, now, paused); !now.Knows(u.id) && paused[u.id] == nil {
			waiting = append(waiting, who)
		} else {
			rest = append(rest, who)
		}
	}
	names, err := p.names(r.Context())
	if err != nil {
		return err
	}
	for _, id := range neverHere(people, now) {
		who := whoIs(person{id: id}, now, paused)
		who.Login = names[id]
		rest = append(rest, who)
	}
	page.People = append(waiting, rest...)
	switch len(waiting) {
	case 0:
		page.Say.Text = []console.Phrase{phrase(capital(counted(len(rest), "person", "people")) + "."), phrase("Nobody is waiting for a role.")}
	case 1:
		page.Say.Text = []console.Phrase{{Name: waiting[0].Shown(), Text: " is waiting for a role."}}
	default:
		page.Say.Text = []console.Phrase{phrase(capital(inWords(len(waiting))) + " people are waiting for a role.")}
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: people", "people"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// personPage is who an ID stands for, also if nobody with it has been here.
func (p *Publisher) personPage(ctx context.Context, id string) (*console.OperatorWho, error) {
	id, name, err := p.operatorsPerson(ctx, id)
	if err != nil {
		return nil, err
	}
	now, err := p.standing(ctx)
	if err != nil {
		p.log.Error("asking for the roles", "err", err)
		return nil, errCantAsk
	}
	paused, err := p.pausedOrUnsure(ctx)
	if err != nil {
		return nil, err
	}
	who := whoIs(person{id: id, name: name}, now, paused)
	if name == "" {
		names, err := p.names(ctx)
		if err != nil {
			return nil, err
		}
		who.Login = names[id]
	} else {
		people, err := p.people(ctx)
		if err != nil {
			return nil, err
		}
		for _, u := range people {
			if u.id == id {
				who = whoIs(u, now, paused)
			}
		}
	}
	return &who, nil
}

func (p *Publisher) userLimitRows(ctx context.Context, id string) ([]console.OperatorLimit, console.Words, error) {
	_, number, set, err := p.limitsOf(ctx, id)
	if err != nil {
		return nil, console.Words{}, err
	}
	since, err := p.limitsSince(ctx, "", id)
	if err != nil {
		return nil, console.Words{}, err
	}
	use := p.usage(ctx)
	var inForce OwnerLimits
	o := use.Owners[number]
	if o != nil {
		inForce = o.Limits
	}
	rows := limitRows(userAllowances, &set, &inForce, since)
	if o != nil {
		rows[0].Notes = append(rows[0].Notes, "They use "+inMB(o.Memory)+" MB.")
		rows[1].Notes = append(rows[1].Notes, "They use "+inMB(o.Disk)+" MB.")
	}
	return rows, whyNoNumbers(use), nil
}

func (p *Publisher) operatorPerson(rw http.ResponseWriter, r *http.Request, u User) error {
	who, err := p.personPage(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	page := &console.OperatorPerson{Who: *who}
	if who.Name != "" {
		if page.Limits, page.Why, err = p.userLimitRows(r.Context(), who.ID); err != nil {
			return err
		}
		all, _, _, _, err := p.statuses(r.Context(), "owner = $1", who.ID)
		if err != nil {
			return err
		}
		for i := range all {
			page.Apps = append(page.Apps, operatorRow(&all[i], ""))
		}
		if page.Invites, err = p.invitesCard(r.Context(), who); err != nil {
			return err
		}
		if p.relay != nil {
			if card, err := p.computersCard(r.Context(), who); err != nil {
				return err
			} else if card.Change || card.Connected != nil {
				page.Computers = card
			}
		}
		if by, _, err := p.inviterOf(r.Context(), who.ID); err != nil {
			return err
		} else if by != nil {
			page.By = &console.OperatorWho{ID: by.ID, Name: by.Name}
		}
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: a person", "people"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// differences are where the record and the app server disagree. One that is
// being deployed does so for a moment, and is left out. So is one that runs on its
// author's computer.
func (p *Publisher) differences(ctx context.Context, there map[string]workerApp) (all []console.Also, lost int, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT name, computer IS NOT NULL, live, `+isStopped+`, EXISTS (SELECT 1 FROM versions WHERE app = name AND state NOT IN ('live', 'failed'))
		FROM apps WHERE deleted IS NULL ORDER BY name`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var app string
		var live int
		var atHome, stopped, busy bool
		if err := rows.Scan(&app, &atHome, &live, &stopped, &busy); err != nil {
			return nil, 0, err
		}
		known[app] = true
		w := there[app]
		differs := func(format string, args ...any) {
			all = append(all, console.Also{App: app, Text: fmt.Sprintf(format, args...)})
		}
		switch {
		case busy || atHome:
		case live != 0 && w.Current == 0 && stopped:
			differs("The app server has lost it. A rebuild skips it while it is stopped.")
		case live != 0 && w.Current == 0:
			lost++
			differs("The app server has lost it.")
		case stopped && w.State == "running":
			differs("It is stopped, but the app server still runs it. It is told again every half a minute.")
		case w.Current != live && w.Current > 0:
			differs("The app server has version %d, and the record says %d.", w.Current, live)
		}
	}
	strangers := 0
	for _, app := range slices.Sorted(maps.Keys(there)) {
		if !known[app] && appRE.MatchString(app) && strangers < maxStrangers {
			strangers++
			all = append(all, console.Also{App: app, Text: "Only the app server knows it."})
		}
	}
	return all, lost, rows.Err()
}

func (p *Publisher) operatorRepairs(rw http.ResponseWriter, r *http.Request, u User) error {
	page := &console.OperatorRepairs{}
	last, err := p.lastRebuild(r.Context())
	if err != nil {
		return err
	}
	disagree, waiting, accessErr := p.accessDifferences(r.Context(), page)
	there, workerErr := p.worker.apps(r.Context())
	if workerErr != nil {
		p.log.Warn("asking the worker for its apps", "err", workerErr)
		page.Say = console.Say{Level: "warn", Text: []console.Phrase{phrase("The app server doesn’t answer.")}, Help: []string{"So what it has isn’t known now."}}
	} else {
		lost := 0
		if page.Differences, lost, err = p.differences(r.Context(), there); err != nil {
			return err
		}
		switch n := len(page.Differences); {
		case n == 0 && accessErr == nil && disagree == 0:
			page.Say.Text = []console.Phrase{phrase("Nothing to repair.")}
			page.Say.Help = []string{"The app server and OpenFGA have what the record says."}
			if waiting > 0 {
				page.Say.Help = []string{"The app server has what the record says."}
			}
		case n == 0:
			page.Say.Help = []string{"The app server has what the record says."}
		default:
			page.Say.Text = []console.Phrase{phrase("The record and the app server disagree on " + counted(n, "app", "apps") + ".")}
			if lost > 0 {
				page.Say.Help = []string{"A rebuild brings back what the app server has lost."}
			}
		}
	}
	switch {
	case accessErr != nil:
		p.log.Error("comparing who may do what", "err", accessErr)
		page.Say.Level = "warn"
		page.Say.Text = append(page.Say.Text, phrase("Who may do what couldn’t be compared."))
	case disagree > 0:
		page.Say.Text = append(page.Say.Text, phrase("Who may do what differs from the record in "+counted(disagree, "place", "places")+"."))
	}
	if waiting > 0 {
		page.Say.Help = append(page.Say.Help, "A change of who can open "+counted(waiting, "app", "apps")+" isn’t in force yet. That is tried again every few seconds.")
	}
	if last != nil {
		page.Run = rebuildPage(last)
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: repairs", "repairs"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// startedBy is empty for a command.
func startedBy(u User) string {
	if u.ID == operator.ID {
		return ""
	}
	return cmp.Or(u.Name, u.ID)
}

func rebuildPage(s *rebuildState) *console.OperatorRebuild {
	page := &console.OperatorRebuild{Heading: "The last rebuild", Started: s.started, Ended: s.ended, UnderWay: s.underWay}
	page.By = startedBy(s.by)
	cut := !s.underWay && s.ended.IsZero()
	switch {
	case s.underWay:
		page.Heading = "A rebuild is under way"
	case cut:
		page.Heading = "The last rebuild was cut short"
	}
	for _, a := range s.apps {
		row := console.OperatorRebuilt{Name: a.name, Lost: a.lost, Why: a.why}
		say := func(kind, format string, args ...any) {
			row.State = console.State{Kind: kind, Text: fmt.Sprintf(format, args...)}
		}
		switch a.result {
		case "":
			if say("unknown", "Not reached"); s.underWay {
				say("unknown", "Waits for its turn")
			}
		case "begun":
			if say("stopped", "Interrupted"); s.underWay {
				say("building", "Its turn now")
			}
		case "skipped":
			say("unknown", "Skipped, as it is stopped")
			row.Why = "An operator stopped it, or its author is paused. Start a rebuild again when it isn’t."
		case "there":
			say("live", "Still there")
		case "failed":
			say("stopped", "Failed before it got a version")
		case "deployed":
			switch a.state {
			case "live":
				say("live", "Live again, as version %d", a.version)
			case "failed":
				say("stopped", "Version %d didn’t work", a.version)
			case "":
				say("unknown", "Got version %d, and was deleted since", a.version)
			default:
				say("building", "Version %d is on its way", a.version)
			}
		default:
			say("unknown", "Not known")
		}
		page.Apps = append(page.Apps, row)
	}
	return page
}

var noteTitles = map[string]string{"error": "Something went wrong", "unclear": "Unclear instruction", "missing": "Something is missing"}

func notePage(n agentNote) console.OperatorNote {
	page := console.OperatorNote{ID: n.id, Title: noteTitles[n.kind], By: n.name, ByID: n.user, App: n.app, Time: n.time,
		Words: console.Words{From: "The agent says", Text: n.text}}
	if page.Title == "" {
		page.Title = "A note"
	}
	if n.client != "" {
		page.Words.Text += "\n\nClient: " + n.client
	}
	switch {
	case n.app == "":
	case n.newest == 0:
		page.Was = "It had no version then"
	case n.live == 0:
		page.Was = fmt.Sprintf("No version worked then, and the newest was %d", n.newest)
	default:
		page.Was = fmt.Sprintf("Version %d worked then, and the newest was %d", n.live, n.newest)
	}
	return page
}

func (p *Publisher) operatorNotes(rw http.ResponseWriter, r *http.Request, u User) error {
	all, err := p.agentNotes(r.Context(), 0)
	if err != nil {
		return err
	}
	page := &console.OperatorNotes{Say: console.Say{Text: []console.Phrase{phrase(capital(counted(len(all), "note from an agent", "notes from agents")) + ".")}}}
	if len(all) == 0 {
		page.Say.Help = []string{"Agents write here when the platform itself gets in their way."}
	}
	if len(all) > maxNotesShown {
		page.More, all = len(all)-maxNotesShown, all[:maxNotesShown]
	}
	for _, n := range all {
		page.Notes = append(page.Notes, notePage(n))
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: notes", "notes"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// The pages that ask before a change. Loading one changes nothing.

func fact(text ...console.Phrase) console.OperatorFact { return console.OperatorFact{Text: text} }
func mind(text ...console.Phrase) console.OperatorFact {
	return console.OperatorFact{Text: text, Mind: true}
}

var notified = fact(phrase("The operator’s phone gets a notification, as for every change made here."))

// asksAbout starts such a page. known says that only the record's apps will do.
func (p *Publisher) asksAbout(ctx context.Context, r *http.Request, known bool) (*anApp, *console.OperatorChange, error) {
	app := r.PathValue("app")
	a, err := p.findApp(ctx, app)
	if err != nil {
		return nil, nil, err
	}
	if known && a.s == nil {
		return nil, nil, refuse("only the app server knows %s, so it can only be deleted", app)
	}
	return a, &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "apps"}, App: app, Back: operatorApp(app)}, nil
}

func fields(known []allowance, rows []console.OperatorLimit, r *http.Request) (all []console.OperatorField) {
	units := map[string]string{"cpu": "in thousandths of a core"}
	for i, a := range known {
		unit := units[a.name]
		if unit == "" {
			unit = "in MB"
		}
		now := "Now " + rows[i].Value
		if !rows[i].Own {
			now += ", everyone’s default"
		}
		// What was typed stays if the form is shown again.
		all = append(all, console.OperatorField{Name: a.name, Label: limitTexts[a.name] + ", " + unit, Now: now, Value: r.PostForm.Get(a.name)})
	}
	return all
}

func (p *Publisher) askAppLimits(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	a, page, err := p.asksAbout(ctx, r, true)
	if err != nil {
		return nil, err
	}
	rows, err := p.appLimitRows(ctx, a)
	if err != nil {
		return nil, err
	}
	page.Heading = []console.Phrase{phrase("What may it use?")}
	page.Lines = [][]console.Phrase{{phrase("A field that stays empty changes nothing.")}}
	page.Fields = fields(appAllowances, rows, r)
	page.Button, page.Other = []console.Phrase{phrase("Change the limits")}, "Back to everyone’s defaults"
	page.Facts = []console.OperatorFact{fact(phrase("They last through new versions and a rebuild.")), notified}
	return page, nil
}

func (p *Publisher) askStop(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	a, page, err := p.asksAbout(ctx, r, true)
	if err != nil {
		return nil, err
	}
	page.Heading = []console.Phrase{{Text: "Stop"}, {Name: page.App, Text: "?"}}
	page.Lines = [][]console.Phrase{{phrase("Nobody can open it then, and"), {Name: a.owner.Shown(), Text: " can’t start or change it until you release it."}}}
	page.Button = []console.Phrase{phrase("Stop"), {Name: page.App}}
	page.Facts = []console.OperatorFact{fact(phrase("Its data stays.")), notified}
	return page, nil
}

func (p *Publisher) askRelease(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	a, page, err := p.asksAbout(ctx, r, true)
	if err != nil {
		return nil, err
	}
	page.Heading = []console.Phrase{{Text: "Release"}, {Name: page.App, Text: "?"}}
	page.Lines = [][]console.Phrase{{phrase("It starts again, and"), {Name: a.owner.Shown(), Text: " can change it again."}}}
	page.Button = []console.Phrase{phrase("Release"), {Name: page.App}}
	page.Facts = []console.OperatorFact{notified}
	return page, nil
}

func (p *Publisher) askDelete(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	a, page, err := p.asksAbout(ctx, r, false)
	if err != nil {
		return nil, err
	}
	page.Heading = []console.Phrase{{Text: "Delete"}, {Name: page.App, Text: "?"}}
	line := []console.Phrase{phrase("Its versions, data and secrets go with it.")}
	if a.s != nil {
		line = append(line, phrase("It belongs to"), console.Phrase{Name: a.owner.Shown(), Text: ", who isn’t asked."})
		if a.s.Use != nil {
			line = append(line, phrase("It keeps "+inMB(a.s.Use.Data)+" MB of data."))
		}
	}
	page.Lines = [][]console.Phrase{line}
	page.Type = "Type " + page.App + " to delete it"
	page.Button, page.Danger = []console.Phrase{phrase("Delete"), {Name: page.App}}, true
	page.Facts = []console.OperatorFact{mind(phrase("Its data can still be brought back for 14 days, on the app server.")), notified}
	return page, nil
}

func (p *Publisher) asksAboutPerson(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	who, err := p.personPage(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	page := &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "people"}, Who: who, Back: operatorPerson(who.ID)}
	if who.Name == "" && who.Login == "" {
		page.Facts = []console.OperatorFact{mind(phrase("Nobody with this ID has been here yet. Check that it is right."))}
	}
	if !who.Paused.IsZero() {
		page.Facts = append(page.Facts, mind(phrase("They are paused, which their account in the login decides. What you choose here counts when that ends.")))
	}
	return page, nil
}

func (p *Publisher) askRole(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	page, err := p.asksAboutPerson(ctx, r)
	if err != nil {
		return nil, err
	}
	who := page.Who
	page.Heading = []console.Phrase{phrase("What may"), {Name: who.Shown(), Text: " do?"}}
	if who.Name == "" {
		page.Heading = []console.Phrase{phrase("What may whoever has this ID do?")}
	}
	now := who.Role
	for _, c := range []struct {
		role             access.Role
		name, text, true string
	}{{access.Viewer, "Viewer", "Open apps", "Viewer"}, {access.Creator, "Creator", "Also run code here", "Creator"}, {access.None, "Nothing", "Sign in only", "No role"}} {
		// Someone new most often becomes a viewer.
		chosen := now == c.true && now != "No role" || now == "No role" && c.role == access.Viewer
		page.Choices = append(page.Choices, console.OperatorChoice{Value: string(c.role), Name: c.name, Text: c.text, Chosen: chosen})
	}
	page.Button = []console.Phrase{phrase("Give this role")}
	if now == "Creator" {
		if line, err := p.aboutInviter(ctx, who.ID); err != nil {
			return nil, err
		} else if line != nil {
			page.Lines = append(page.Lines, line)
		}
		if who.Invites > 0 {
			page.Facts = append(page.Facts, mind(phrase("As a viewer or with nothing, they also lose their invites, and their open links end. Whom they invited stays a creator.")))
		}
		page.Facts = append(page.Facts, mind(phrase("As a viewer they can’t change their apps any more, but still download copies. Their apps go on running until you stop them.")))
	}
	page.Facts = append(page.Facts, mind(phrase("With nothing, they can’t download copies of their apps’ data and source either.")),
		fact(phrase("It counts from the next request.")), notified)
	apps, err := p.guestOf(ctx, who.ID)
	if err != nil {
		return nil, err
	}
	if len(apps) > 0 {
		page.Facts = append(page.Facts, mind(phrase("They are still a guest of "+counted(len(apps), "app", "apps")+". With nothing they can’t open any, but could again with a role. It also ends those apps’ invite links.")))
	}
	if open, err := p.joinedByOpenLink(ctx, who.ID); err != nil {
		return nil, err
	} else if open {
		page.Facts = append(page.Facts, mind(phrase("They became a creator through a link that is still open. As a viewer or with nothing, it ends too.")))
	}
	if now != "Creator" {
		return page, p.mindMadeByLink(ctx, page, "Before you make them a creator")
	}
	return page, nil
}

// mindMadeByLink says what to do before someone gets more rights than a viewer
// has. The command says it too: warnMadeByLink.
func (p *Publisher) mindMadeByLink(ctx context.Context, page *console.OperatorChange, before string) error {
	made, err := p.madeByLink(ctx, page.Who.ID)
	if made {
		page.Facts = append(page.Facts, mind(phrase("This account was made through an invite link. "+before+", take it out of the group for such accounts in the login’s administration. Until then, the registrar’s credential can take it over.")))
	}
	return err
}

// askGone is for decideGone.
func (p *Publisher) askGone(what string) func(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	return func(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
		page, err := p.asksAboutPerson(ctx, r)
		if err != nil {
			return nil, err
		}
		who, name := page.Who, console.Phrase{Name: page.Who.Shown()}
		with, err := withTheirApps(ctx, p.db, who.ID)
		if err != nil {
			return nil, err
		}
		goes := phrase("Deleted are their role, their places on guest lists, their links, and the name that is known here" + with + ".")
		if with == "" {
			goes = phrase("Deleted are their role, their places on guest lists, their links, and the name that is known here. They have no apps.")
		}
		page.Facts = []console.OperatorFact{notified}
		switch what {
		case holdGone:
			page.Heading = []console.Phrase{phrase("Keep"), {Name: name.Name, Text: " here?"}}
			page.Lines = [][]console.Phrase{{phrase("They stay paused, and nothing of theirs is deleted until you say so. Use it to fetch their data, or to bring the account back in the login.")}}
			page.Button = []console.Phrase{phrase("Don’t delete them")}
		case unholdGone:
			page.Heading = []console.Phrase{phrase("Let"), {Name: name.Name, Text: " be deleted?"}}
			page.Lines = [][]console.Phrase{{phrase("It happens seven days after the account was gone, and at least a day after another notification.")}, {goes}}
			page.Button = []console.Phrase{phrase("Let it happen")}
		case confirmGone:
			page.Heading = []console.Phrase{phrase("Is the account of"), {Name: name.Name, Text: " really gone?"}}
			page.Lines = [][]console.Phrase{{phrase("The login says so about many people at once, which can also be a fault there, or an old backup. Look in the login’s administration first. If you agree, they are paused now and deleted after seven days.")}, {goes}}
			page.Button, page.Danger = []console.Phrase{phrase("Yes, it is gone")}, true
		case deleteGone:
			page.Heading = []console.Phrase{phrase("Delete"), {Name: name.Name, Text: " now?"}}
			page.Lines = [][]console.Phrase{{phrase("This doesn’t wait for the seven days.")}, {goes}}
			page.Type = "Type their name, or their ID, to delete them"
			page.Button, page.Danger = []console.Phrase{phrase("Delete them")}, true
		}
		return page, nil
	}
}

func (p *Publisher) askOperator(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	page, err := p.asksAboutPerson(ctx, r)
	if err != nil {
		return nil, err
	}
	who := page.Who
	name, label := console.Phrase{Name: who.Shown()}, "their name, or their ID,"
	if who.Name == "" {
		label = "the ID"
	}
	if who.Operator {
		page.On = "off"
		page.Heading = []console.Phrase{phrase("Take the operator’s pages from"), {Name: name.Name, Text: "?"}}
		page.Lines = [][]console.Phrase{{phrase("They keep their role, if they have one.")}}
		page.Type, page.Button = "Type "+label+" to take them away", []console.Phrase{phrase("Take them away")}
	} else {
		page.On = "on"
		page.Heading = []console.Phrase{phrase("Make"), {Name: name.Name, Text: " an operator?"}}
		page.Lines = [][]console.Phrase{{phrase("An operator can do everything on these pages: give and take roles, change limits, stop and delete anyone’s apps, and make others an operator or take that from them, also from you.")}}
		page.Type, page.Button = "Type "+label+" to go on", []console.Phrase{phrase("Make them an operator")}
	}
	page.Danger = true
	page.Facts = append(page.Facts, fact(phrase("It counts from the next request.")), notified)
	if !who.Operator {
		return page, p.mindMadeByLink(ctx, page, "Before you make them an operator")
	}
	return page, nil
}

func (p *Publisher) askUserLimits(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	page, err := p.asksAboutPerson(ctx, r)
	if err != nil {
		return nil, err
	}
	rows, _, err := p.userLimitRows(ctx, page.Who.ID)
	if err != nil {
		return nil, err
	}
	page.Heading = []console.Phrase{phrase("What may all their apps use together?")}
	page.Lines = [][]console.Phrase{{phrase("A field that stays empty changes nothing.")}}
	page.Fields = fields(userAllowances, rows, r)
	page.Button, page.Other = []console.Phrase{phrase("Change the limits")}, "Back to everyone’s defaults"
	page.Facts = append(page.Facts, notified)
	return page, nil
}

func (p *Publisher) askRebuild(context.Context, *http.Request) (*console.OperatorChange, error) {
	lost := "Data and secrets don’t come back with it."
	if p.sealer != nil {
		lost = "Data doesn’t come back with it, and neither do secrets that only the app server had."
	}
	return &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "repairs"}, Heading: []console.Phrase{phrase("Rebuild all apps?")},
		Lines:  [][]console.Phrase{{phrase("Every app that is missing on the app server is deployed again from its kept source, one after another. One that is there is left alone.")}},
		Button: []console.Phrase{phrase("Start the rebuild")}, Back: "/operator/repairs",
		Facts: []console.OperatorFact{mind(phrase(lost)), fact(phrase("It goes on when you leave the page.")),
			fact(phrase("If it is cut short, it can be started again.")), notified}}, nil
}

func (p *Publisher) askClose(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	id, err := noteNumber(r.PathValue("note"))
	if err != nil {
		return nil, err
	}
	all, err := p.agentNotes(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(all) != 1 {
		return nil, refuse("there is no note %d", id)
	}
	note := notePage(all[0])
	return &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "notes"}, Note: &note, Heading: []console.Phrase{phrase("Close this note?")},
		Lines:  [][]console.Phrase{{phrase("It is removed for good. Its agent isn’t told.")}},
		Button: []console.Phrase{phrase("Close and remove")}, Back: "/operator/notes", Facts: []console.OperatorFact{notified}}, nil
}

func (p *Publisher) operatorSharing(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	s, err := p.sharedNow(r.Context(), app)
	if err != nil {
		return err
	}
	names, err := p.names(r.Context())
	if err != nil {
		return err
	}
	roles, err := p.access.Roles(r.Context())
	if err != nil {
		return errors.Join(errCantAsk, err)
	}
	paused, err := pauses(r.Context(), p.db)
	if err != nil {
		return err
	}
	page := &console.OperatorSharing{}
	if page.SharingForms, err = p.sharingForms(r.Context(), s, operatorApp(app)+"/access"); err != nil {
		return err
	}
	page.Author = console.OperatorWho{ID: s.Owner, Name: names[s.Owner]}.Shown()
	page.NotYet = s.notInForce(untilDecided)
	page.Find = lookedFor(r)
	for i := range page.Guests {
		g := &page.Guests[i]
		g.Shown = g.ID
		if names[g.ID] == "" { // which is the ID already
			g.Shown = ""
			g.Notes = append(g.Notes, "Never been here")
		}
		if paused[g.ID] != nil {
			g.Notes = append(g.Notes, "Paused, so they can’t open it")
		} else if roles[g.ID] == "" {
			g.Notes = append(g.Notes, "No role, so they can’t open it")
		}
	}
	for i := range page.CanAdd {
		page.CanAdd[i].Shown = page.CanAdd[i].ID
	}
	links, err := p.openLinks(r.Context(), nil, app)
	if err != nil {
		return err
	}
	page.Link = len(links) > 0
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: who can open "+app, "apps"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

func (p *Publisher) askEveryone(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	_, page, err := p.asksAbout(ctx, r, true)
	if err != nil {
		return nil, err
	}
	page.Heading = []console.Phrase{phrase("Open"), {Name: page.App, Text: " to everyone here?"}}
	page.Lines = [][]console.Phrase{{phrase("Everyone who has a role here, now or later, can open it then.")}}
	page.Button, page.Back = []console.Phrase{phrase("Open it to everyone here")}, operatorApp(page.App)+"/access"
	page.Facts = []console.OperatorFact{fact(phrase("It can be closed again, and its guests stay on the list.")), notified}
	return page, nil
}

// operatorLinks is about invite links, and never shows one.
func (p *Publisher) operatorLinks(rw http.ResponseWriter, r *http.Request, u User) error {
	key, err := p.inviteKey()
	off := err != nil
	if off {
		p.logKey(err)
	}
	links, err := p.openLinks(r.Context(), key, "")
	if err != nil {
		return err
	}
	page := &console.OperatorLinks{}
	if page.Joins, err = p.joinsPage(r.Context(), guestJoins, key); err != nil {
		return err
	}
	page.Say.Text = []console.Phrase{phrase("No open invite links.")}
	if len(links) > 0 {
		page.Say.Text = []console.Phrase{phrase(capital(counted(len(links), "invite link is", "invite links are")) + " open.")}
		page.Say.Help = []string{"Whoever has one can join that app until its link ends."}
	}
	if off {
		page.Say = console.Say{Level: "warn", Text: []console.Phrase{phrase("Invite links are switched off.")}, Help: []string{"There is no key for them that works, so nobody can join, and links that were open let nobody in."}}
	}
	for _, l := range links {
		page.Links = append(page.Links, linkPage(l))
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: invite links", "apps"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// joinsPage are the joins that aren't finished. key is nil if there is none.
func (p *Publisher) joinsPage(ctx context.Context, k *joinKind, key inviteKey) (all []console.OperatorJoin, err error) {
	joins, err := p.openJoins(ctx, k)
	if err != nil {
		return nil, err
	}
	for _, j := range joins {
		one := console.OperatorJoin{App: j.app, Name: j.name, Since: time.Unix(j.taken, 0), Text: "Their account is being made"}
		if access.UserID.MatchString(j.user) {
			one.ID = j.user
		}
		if j.state == joinRecorded {
			one.Text = "Waits for the role"
		}
		if key == nil || j.key != key.id() {
			one.Text += ", and stays so, as the key for links isn’t the one from then. Give them a role, or none"
		}
		all = append(all, one)
	}
	return all, nil
}

func linkPage(l openLink) console.OperatorLink {
	page := console.OperatorLink{App: l.app, By: console.OperatorWho{ID: l.owner, Name: l.name}, Made: l.made, Joined: "Nobody has joined through it"}
	if l.joined > 0 {
		page.Joined = capital(counted(l.joined, "person has", "people have")) + " joined through it"
	}
	if l.other {
		page.Joined += ". It is of another key, so it lets nobody in"
	}
	return page
}

func (p *Publisher) askEndLink(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	_, page, err := p.asksAbout(ctx, r, true)
	if err != nil {
		return nil, err
	}
	links, err := p.openLinks(ctx, nil, page.App)
	if err != nil {
		return nil, err
	} else if len(links) == 0 {
		return nil, refuse("%s has no invite link", page.App)
	}
	page.Heading = []console.Phrase{phrase("End the invite link of"), {Name: page.App, Text: "?"}}
	page.Lines = [][]console.Phrase{{phrase("Nobody can join through it any more. Its author can make a new one.")}}
	page.Button, page.Back = []console.Phrase{phrase("End the link")}, "/operator/links"
	page.Facts = []console.OperatorFact{fact(phrase("Whoever joined through it stays a guest.")), notified}
	return page, nil
}

// accessDifferences adds to Repairs where the record and OpenFGA disagree.
func (p *Publisher) accessDifferences(ctx context.Context, page *console.OperatorRepairs) (n, waiting int, err error) {
	f, waiting, err := p.leftToDecide(ctx)
	if err != nil {
		return 0, 0, err
	}
	names, err := p.names(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, d := range f.apps {
		id := d.grant.User()
		row := console.OperatorAccess{App: d.app, Whom: capital(strings.TrimSpace(kindOf(d.grant)))}
		to := "everyone"
		if id == "" {
			row.Whom = "Everyone here"
		} else {
			to = id
			row.Who = &console.OperatorWho{ID: id, Name: names[id]}
		}
		at := "/operator/repairs/access/" + url.PathEscape(d.app)
		row.Give = at + "/give/" + url.PathEscape(to)
		if d.grant != access.Owner(id) { // an app is always its author's
			row.Drop = at + "/drop/" + url.PathEscape(to)
		}
		page.Access = append(page.Access, row)
	}
	says := func(role access.Role) string {
		switch role {
		case "":
			return "none was ever set"
		case access.None:
			return "none"
		}
		return string(role)
	}
	for _, d := range f.roles {
		page.People = append(page.People, console.OperatorPersonDiffers{Who: console.OperatorWho{ID: d.user, Name: names[d.user]},
			Text: "Role in OpenFGA: " + says(d.openfga) + ". Set last: " + says(d.record) + "."})
	}
	for _, d := range f.operators {
		text := "An operator in OpenFGA, but not as it was set last."
		if !d.openfga {
			text = "Was made an operator, but isn’t one in OpenFGA."
		}
		page.People = append(page.People, console.OperatorPersonDiffers{Who: console.OperatorWho{ID: d.user, Name: names[d.user]}, Text: text})
	}
	return f.count(), waiting, nil
}

// settling reads what an address says is to be decided.
func settling(r *http.Request) (what, user string, err error) {
	what, user = r.PathValue("what"), r.PathValue("who")
	if what != "give" && what != "drop" {
		return "", "", refuse("it must be give or drop")
	}
	if user == "everyone" {
		return what, "", nil
	} else if !access.UserID.MatchString(user) {
		return "", "", refuse("that isn't the ID of a login")
	}
	return what, user, nil
}

func (p *Publisher) askSettle(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	what, user, err := settling(r)
	if err != nil {
		return nil, err
	}
	app := r.PathValue("app")
	s, have, haveErr, err := p.readBoth(ctx, app)
	if err != nil {
		return nil, err
	} else if haveErr != nil {
		return nil, errors.Join(errCantAsk, haveErr)
	}
	d := compareAccess(app, s, have)
	i := slices.IndexFunc(d.left, func(d difference) bool { return d.grant.User() == user })
	if i < 0 {
		return nil, refuse("there is no such difference any more")
	}
	page := &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "repairs"}, App: app, Back: "/operator/repairs", Facts: []console.OperatorFact{notified}}
	whom := phrase("everyone here")
	if user != "" {
		names, err := p.names(ctx)
		if err != nil {
			return nil, err
		}
		page.Who = &console.OperatorWho{ID: user, Name: names[user]}
		whom = console.Phrase{Name: page.Who.Shown()}
	}
	if what == "give" {
		page.Heading = []console.Phrase{phrase("Let"), whom, phrase("in again?")}
		page.Lines = [][]console.Phrase{{phrase("The record says that they can open it. Choose this if the record is right, and OpenFGA has lost it.")}}
		page.Button = []console.Phrase{phrase("Let in")}
		return page, nil
	}
	if d.left[i].grant == access.Owner(user) {
		return nil, refuse("%s is its author's. Let them in, or delete it", app)
	}
	page.Heading = []console.Phrase{phrase("Take"), whom, phrase("out of the record?")}
	page.Lines = [][]console.Phrase{{phrase("They don’t get in now, and it stays that way. Choose this if they were removed, and the record came back from a backup.")}}
	page.Button = []console.Phrase{phrase("Take out")}
	if links, err := p.openLinks(ctx, nil, app); err != nil {
		return nil, err
	} else if user != "" && len(links) > 0 {
		page.Facts = append([]console.OperatorFact{mind(phrase("It also ends the app’s invite link."))}, page.Facts...)
	}
	return page, nil
}

// askingTakes is how long a page may wait for the answers about every app.
const askingTakes = 20 * time.Second

func (p *Publisher) operatorAsk(rw http.ResponseWriter, r *http.Request, u User) error {
	ctx, cancel := context.WithTimeout(r.Context(), askingTakes)
	defer cancel()
	_, all, names, err := p.askAll(ctx)
	if err != nil {
		p.log.Error("asking about everyone and every app", "err", err)
		return errCantAsk
	}
	page := &console.OperatorAsk{Say: console.Say{Text: []console.Phrase{phrase("Who gets in now.")}, Help: []string{"What the access check answers about everyone with a role and every app. Asking changes nothing."}}}
	if len(all) == 0 {
		page.Say.Text = []console.Phrase{phrase("No apps yet.")}
	}
	for _, a := range all {
		row := console.OperatorAsked{App: a.app}
		for _, id := range a.refused {
			row.Refused = append(row.Refused, console.OperatorWho{ID: id, Name: names[id]})
		}
		page.Apps = append(page.Apps, row)
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: who gets in", "repairs"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

func (p *Publisher) operatorClose(rw http.ResponseWriter, r *http.Request, u User) error {
	open, err := p.toClose(r.Context())
	if err != nil {
		p.log.Error("asking for the roles", "err", err)
		return errCantAsk
	}
	before, err := p.closedEarlier(r.Context())
	if err != nil {
		return err
	}
	names, err := p.names(r.Context())
	if err != nil {
		return err
	}
	by := func(id string) string { return console.OperatorWho{ID: id, Name: names[id]}.Shown() }
	page := &console.OperatorClose{}
	still := map[string]bool{}
	for _, a := range open {
		still[a.name] = true
		row := console.OperatorUnset{App: a.name, By: by(a.owner)}
		if a.former {
			row.Text = "Its author can’t publish any more, so choose for them."
		} else {
			page.Any = true
		}
		page.Open = append(page.Open, row)
	}
	for _, a := range before {
		if still[a.name] || a.gone {
			continue
		}
		row := console.OperatorUnset{App: a.name, By: by(a.owner)}
		if a.set {
			row.Text = "Set by somebody since."
		} else if s, err := p.sharedNow(r.Context(), a.name); err != nil {
			return err
		} else {
			row.Text = s.notInForce(untilDecided)
		}
		page.Closed = append(page.Closed, row)
	}
	if len(open) == 0 {
		page.Say = console.Say{Text: []console.Phrase{phrase("Nothing to close.")}, Help: []string{"Somebody has chosen who can open each app, or it was invite-only from the start."}}
	} else {
		page.Say = console.Say{Text: []console.Phrase{phrase(capital(counted(len(open), "app is", "apps are")) + " open to everyone here, and nobody chose that.")},
			Help: []string{"They are from before authors could choose."}}
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: apps to close", "repairs"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

var alarmTitles = map[string]string{"program": "A program ran that has no business there", "killed": "A process made a forbidden system call", "lost": "The kernel dropped records", "other": "Something else"}

func alarmPage(a storedAlarm) console.OperatorAlarm {
	page := console.OperatorAlarm{ID: a.id, Title: alarmTitles[a.kind], Time: time.Unix(a.time, 0), More: a.more, Words: console.Words{From: "What the VM says", Text: a.detail}}
	if a.acknowledged > 0 {
		page.Acknowledged = time.Unix(a.acknowledged, 0)
	}
	return page
}

// The oldest wait until some are acknowledged.
const maxAlarmsShown = 100

func (p *Publisher) operatorAlarms(rw http.ResponseWriter, r *http.Request, u User) error {
	all, err := p.storedAlarms(r.Context(), 0)
	if err != nil {
		return err
	}
	var drilled int64
	if err := p.db.QueryRowContext(r.Context(), `SELECT drill_seen FROM alarm_state`).Scan(&drilled); err != nil {
		return err
	}
	page := &console.OperatorAlarms{}
	open := 0
	for _, a := range all {
		switch {
		case a.acknowledged > 0:
			page.Closed = append(page.Closed, alarmPage(a))
			continue
		case open < maxAlarmsShown:
			page.Open = append(page.Open, alarmPage(a))
		default:
			page.More++
		}
		open++
	}
	say := &page.Say
	say.Text = []console.Phrase{phrase("No open alarms.")}
	if open > 0 {
		say.Level = "bad"
		say.Text = []console.Phrase{phrase(capital(counted(open, "alarm is", "alarms are")) + " open.")}
		say.Help = []string{"Something in the VM did what nothing there should. Find out what it was before you acknowledge it."}
	}
	if drilled > 0 {
		page.Drill = time.Unix(drilled, 0)
		if time.Since(page.Drill) > drillEvery+2*drillRetry {
			if say.Level == "" {
				say.Level = "warn"
			}
			say.Text = append(say.Text, phrase("The daily drill raised none."))
			say.Help = append(say.Help, "So the watch may not work, and an alarm may not get here.")
		}
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: alarms", "alarms"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

func (p *Publisher) askAcknowledge(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	id, err := alarmNumber(r.PathValue("alarm"))
	if err != nil {
		return nil, err
	}
	all, err := p.storedAlarms(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(all) != 1 || all[0].acknowledged > 0 {
		return nil, refuse("there is no open alarm %d", id)
	}
	alarm := alarmPage(all[0])
	return &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "alarms"}, Alarm: &alarm, Heading: []console.Phrase{phrase("Acknowledge this alarm?")},
		Lines:  [][]console.Phrase{{phrase("Do it once you know what it was. It stays on the list of those acknowledged lately.")}},
		Button: []console.Phrase{phrase("Acknowledge")}, Back: "/operator/alarms", Facts: []console.OperatorFact{notified}}, nil
}

func (p *Publisher) askTestAlarm(context.Context, *http.Request) (*console.OperatorChange, error) {
	return &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "alarms"}, Heading: []console.Phrase{phrase("Raise a test alarm?")},
		Lines:  [][]console.Phrase{{phrase("A harmless program starts in the VM that must raise an alarm. It goes the whole way, as a true one would.")}},
		Button: []console.Phrase{phrase("Raise it")}, Back: "/operator/alarms",
		Facts: []console.OperatorFact{mind(phrase("The alarm stays open until you acknowledge it.")), fact(phrase("It can take a moment to show up here.")), notified}}, nil
}
