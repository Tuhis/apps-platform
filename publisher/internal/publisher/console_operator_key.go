package publisher

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The operator's page about the key for secrets, and those that ask before
// secrets-adopt, secrets-rekey and secrets-retire. Keys are shown by their IDs, and
// no page names a secret (D20).

const keyPage = "/operator/repairs/key"

// cant is an error for what can't be done now, with a page that says why.
type cant struct {
	say  console.Say
	apps []console.OperatorBlock
}

func (c *cant) Error() string { return c.say.Text[0].Text }

func (p *Publisher) showCant(rw http.ResponseWriter, r *http.Request, u User, c *cant) error {
	f, err := p.operatorFrame(r.Context(), u, "Operator: the key for secrets", "repairs")
	if err != nil {
		return err
	}
	status := http.StatusConflict
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		status = http.StatusOK
	}
	p.show(rw, status, &console.OperatorCant{OperatorFrame: f, Say: c.say, Apps: c.apps, Back: keyPage})
	return nil
}

func says(level, text string, help ...string) console.Say {
	return console.Say{Level: level, Text: []console.Phrase{phrase(text)}, Help: help}
}

// secretsRefused says on a page what the functions behind the commands refused.
func secretsRefused(err error) error {
	needs := stillNeeded(nil)
	switch {
	case errors.Is(err, errSecretsBusy):
		return refuse("another step for apps' secrets is under way already. The page about the key shows how far it is")
	case errors.Is(err, errWorkerAway):
		return told(err)
	case errors.As(err, &needs):
		return needs.page()
	}
	return err
}

func (s stillNeeded) page() *cant {
	return &cant{says("warn", "This key can’t be retired yet.", "Nothing was deleted. "+capital(counted(len(s), "app", "apps"))+" may still need it:"), blocks(s)}
}

func blocks(why []needed) (all []console.OperatorBlock) {
	for _, n := range why {
		text := n.page
		if text == "" {
			text = capital(n.why) + "."
		}
		if n.stranger {
			all = append(all, console.OperatorBlock{App: shortName(n.app), Known: appRE.MatchString(n.app), Text: text})
		} else {
			all = append(all, console.OperatorBlock{App: n.app, Known: true, Text: text})
		}
	}
	return all
}

// keyState is what the pages go by.
type keyState struct {
	ours    string          // the ID of the key in use, or empty
	retired map[string]bool // by ID
	saved   map[string]*savedSet
	rows    []string     // the other keys that the database has values for
	w       *workerState // nil if it is away
}

func (p *Publisher) keyState(ctx context.Context) (*keyState, error) {
	s := &keyState{retired: map[string]bool{}}
	if p.sealer != nil {
		s.ours = p.sealer.id
	}
	var err error
	if s.saved, err = p.savedSecrets(ctx); err != nil {
		return nil, err
	}
	if s.rows, err = p.otherKeys(ctx); err != nil {
		return nil, err
	}
	rows, err := p.db.QueryContext(ctx, `SELECT id FROM retired_keys`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		s.retired[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.w, err = p.worker.state(ctx); err != nil {
		p.log.Warn("asking the worker for its keys", "err", err)
		s.w = nil
	}
	return s, nil
}

// cant is why none of the steps can work now, or nil. The functions behind them
// check the same again.
func (s *keyState) cant() *cant {
	switch {
	case s.ours == "":
		return &cant{say: says("", "No key for secrets is set.", "So only the app server keeps apps’ secrets, and there is nothing to take over, to seal again or to retire.",
			"With SECRETS_PUBLIC_KEY set, the database keeps them too, sealed so that only the app server can open them.")}
	case s.retired[s.ours]:
		return &cant{say: says("bad", "The key in SECRETS_PUBLIC_KEY was retired.", "So no secret can be saved. Set the key that replaced it.")}
	case s.w == nil:
		return &cant{say: says("warn", "The app server doesn’t answer.", "So what it has isn’t known now, and nothing can be done about apps’ secrets.")}
	case !s.w.keys[s.ours]:
		return &cant{say: says("bad", "The app server doesn’t hold the private key for SECRETS_PUBLIC_KEY.", "The ID of that key is "+s.ours+". Until the app server has it, it can’t open what is sealed now, and nothing can be done here.")}
	}
	return nil
}

// sealedFor counts the apps that have a secret whose newest value is for a key.
func (s *keyState) sealedFor(key string) (n int) {
	for _, set := range s.saved {
		for _, one := range set.Secrets {
			if one.Key == key {
				n++
				break
			}
		}
	}
	return n
}

// takes says that secrets-adopt would take over secrets of an app.
func (s *keyState) takes(app string) bool {
	return s.w.mustAdopt(app, s.saved[app]) || s.w.apps[app].ahead(s.saved[app])
}

// unlike are the apps whose secrets aren't the same here and there, or that
// something is wrong with. An app that isn't there gets its secrets with a deployment.
func (s *keyState) unlike() (all []needed) {
	for _, app := range slices.Sorted(maps.Keys(s.saved)) {
		ours := s.saved[app]
		there, known := s.w.apps[app]
		text := ""
		switch {
		case !known:
			continue
		case there.SecretsError != "":
			text = there.cantOpen()
		case s.w.mustAdopt(app, ours):
			text = "Some of its secrets are nowhere but on the app server, and not sealed. Take them over."
		case there.ahead(ours):
			text = "The app server has newer or other secrets than the database. Take them over."
		case !s.w.has(ours, ours.names()):
			text = "The app server doesn’t hold a key that its secrets are sealed for."
		case there.wants(ours):
			text = "The app server hasn’t taken its newest secrets yet. They are sent again by themselves."
		default:
			continue
		}
		all = append(all, needed{app: app, page: text})
	}
	strangers := 0
	for _, app := range slices.Sorted(maps.Keys(s.w.apps)) {
		if there := s.w.apps[app]; s.saved[app] == nil && (len(there.Secrets) > 0 || there.SecretsError != "" || there.SecretsPlaintext) && strangers < maxStrangers {
			strangers++
			all = append(all, needed{app: app, stranger: true, page: "Only the app server knows it, and it has secrets of it."})
		}
	}
	return all
}

func (p *Publisher) operatorKey(rw http.ResponseWriter, r *http.Request, u User) error {
	s, err := p.keyState(r.Context())
	if err != nil {
		return err
	}
	last, err := p.lastSecretsRun(r.Context())
	if err != nil {
		return err
	}
	page := &console.OperatorKeys{Keys: s.keys()}
	if last != nil {
		page.Run = secretsRunPage(last)
	}
	if s.w != nil && s.ours != "" {
		page.Unlike = blocks(s.unlike())
	}
	old := 0
	for _, key := range s.rows {
		old += s.sealedFor(key)
	}
	switch c := s.cant(); {
	case c != nil:
		page.Say = c.say
	case len(page.Unlike) > 0:
		page.Say = says("", "The secrets of "+counted(len(page.Unlike), "app", "apps")+" aren’t the same here and on the app server.")
	case old > 0:
		page.Say = says("", "Some apps’ secrets are still sealed for an old key.")
	case len(s.rows) > 0:
		page.Say = says("", "All secrets are sealed for the key in use.", "Old values are still there, sealed for an old key.")
	default:
		page.Say = says("", "All secrets are sealed for the key in use.")
	}
	if s.cant() == nil && (last == nil || !last.underWay) {
		page.Steps = []console.OperatorStep{
			{Text: "Take over what only the app server has", Now: s.adoptNow(), Link: keyPage + "/adopt", Do: "Take over"},
			{Text: "Seal all secrets for the key in use", Now: s.rekeyNow(), Link: keyPage + "/rekey", Do: "Seal again"},
		}
	}
	if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator: the key for secrets", "repairs"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// keys lists those that the database or the worker has, ours first.
func (s *keyState) keys() (all []console.OperatorKey) {
	holds := func(id string) string {
		switch {
		case s.w == nil:
			return "Whether the app server holds its private half isn’t known now."
		case s.w.keys[id]:
			return "The app server holds its private half."
		}
		return "The app server doesn’t hold its private half."
	}
	sealed := func(id string) string {
		n := s.sealedFor(id)
		if n == 1 {
			return "One app’s secrets are sealed for it."
		}
		return capital(inWords(n)) + " apps’ secrets are sealed for it."
	}
	if s.ours != "" {
		key := console.OperatorKey{ID: s.ours, Name: "In use", Text: []string{sealed(s.ours), holds(s.ours)}}
		if s.retired[s.ours] {
			key.Name = "In use, and retired"
		}
		all = append(all, key)
	}
	for _, id := range s.rows {
		key := console.OperatorKey{ID: id, Name: "An old key", Text: []string{sealed(id), holds(id)}}
		if s.sealedFor(id) == 0 {
			key.Text[0] = "Only older values are sealed for it, and no app’s newest."
		}
		if s.ours == "" {
			key.Name = "A key from before"
		}
		if s.cant() == nil {
			key.Link, key.Do = retirePage(id), "Retire"
			if why := s.w.whyNotRetire(s.saved, id); len(why) > 0 {
				key.Text = append(key.Text, "It can’t be retired yet: "+counted(len(why), "app", "apps")+" may need it.")
				key.Do = "See why not"
			}
		}
		all = append(all, key)
	}
	if s.w != nil {
		for _, id := range slices.Sorted(maps.Keys(s.w.keys)) {
			if id == s.ours || slices.Contains(s.rows, id) {
				continue
			}
			key := console.OperatorKey{ID: id, Name: "Only on the app server", Text: []string{"Nothing in the database is sealed for it. It may be the next key."}}
			if s.retired[id] {
				key.Name, key.Text = "Retired", []string{"The app server still holds its private half, which can be removed there."}
			}
			all = append(all, key)
		}
	}
	return all
}

func retirePage(key string) string { return keyPage + "/retire/" + key }

func (s *keyState) adoptNow() string {
	n := 0
	for app := range s.saved {
		if s.takes(app) {
			n++
		}
	}
	if n == 0 {
		return "No app needs it now"
	}
	return "It would take over secrets of " + counted(n, "app", "apps")
}

func (s *keyState) rekeyNow() string {
	n, first := 0, 0
	for app, set := range s.saved {
		for _, one := range set.Secrets {
			if one.Key != s.ours {
				if n++; s.takes(app) {
					first++
				}
				break
			}
		}
	}
	switch {
	case n == 0:
		return "No app needs it now"
	case first > 0:
		return fmt.Sprintf("%s, of which %s to be taken over first", capital(needIt(n)), hasOrHave(first))
	}
	return capital(needIt(n))
}

func needIt(n int) string {
	if n == 1 {
		return "one app needs it"
	}
	return inWords(n) + " apps need it"
}

func hasOrHave(n int) string {
	if n == 1 {
		return "one has"
	}
	return inWords(n) + " have"
}

func secretsRunPage(s *secretsRunState) *console.OperatorRebuild {
	page := &console.OperatorRebuild{By: startedBy(s.by), Started: s.started, Ended: s.ended, UnderWay: s.underWay, None: "There was no app."}
	what := "taking over"
	if s.kind == "rekey" {
		what = "sealing again"
	}
	switch {
	case s.underWay:
		page.Heading = capital(what) + " is under way"
	case s.ended.IsZero():
		page.Heading = "The last run, " + what + ", was cut short"
	default:
		page.Heading = "The last run: " + what
	}
	for _, a := range s.apps {
		row := console.OperatorRebuilt{Name: a.name, Why: a.said}
		say := func(kind, text string) { row.State = console.State{Kind: kind, Text: text} }
		switch a.result {
		case "":
			if say("unknown", "Not reached"); s.underWay {
				say("unknown", "Waits for its turn")
			}
		case "begun":
			if say("stopped", "Interrupted"); s.underWay {
				say("building", "Its turn now")
			}
		case "done":
			say("live", "Done")
		case "same":
			say("live", "Nothing to do")
		case "left":
			say("stopped", "Not settled yet")
		case "failed":
			say("stopped", "Failed")
		default:
			say("unknown", "Not known")
		}
		page.Apps = append(page.Apps, row)
	}
	return page
}

func (p *Publisher) askSecretsRun(kind string) func(context.Context, *http.Request) (*console.OperatorChange, error) {
	return func(ctx context.Context, _ *http.Request) (*console.OperatorChange, error) {
		s, err := p.keyState(ctx)
		if err != nil {
			return nil, err
		} else if c := s.cant(); c != nil {
			return nil, c
		}
		page := &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "repairs"}, Back: keyPage}
		goesOn := []console.OperatorFact{fact(phrase("It goes on when you leave the page.")), fact(phrase("If it is cut short, it can be started again.")), notified}
		if kind == "adopt" {
			page.Heading = []console.Phrase{phrase("Take over what only the app server has?")}
			page.Lines = [][]console.Phrase{{phrase("The app server seals the secrets that the database doesn’t have, or has older or other ones of, and the database takes them. One app after another.")}, {phrase(s.adoptNow() + ".")}}
			page.Button = []console.Phrase{phrase("Take them over")}
			page.Facts = []console.OperatorFact{mind(phrase("Where both have a secret, one of the two values is given up. The page then says of how many, and the publisher’s log of which.")),
				fact(phrase("An app is restarted only if the database had secrets, or newer values, that the app server lacked."))}
		} else {
			page.Heading = []console.Phrase{phrase("Seal all secrets for the key in use?")}
			page.Lines = [][]console.Phrase{{phrase("The app server opens every app’s secrets and seals them for the key " + s.ours + ". One app after another.")}, {phrase(s.rekeyNow() + ".")}}
			page.Button = []console.Phrase{phrase("Seal them again")}
			page.Facts = []console.OperatorFact{fact(phrase("No app is restarted.")), fact(phrase("What is sealed for an old key stays until you retire that key."))}
		}
		page.Facts = append(page.Facts, goesOn...)
		return page, nil
	}
}

func (p *Publisher) askRetire(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	key := r.PathValue("key")
	s, err := p.keyState(ctx)
	if err != nil {
		return nil, err
	}
	switch c := s.cant(); {
	case c != nil:
		return nil, c
	case !keyIDRE.MatchString(key):
		return nil, refuse("that is not the ID of a key, which has 16 digits from 0 to f")
	case key == s.ours:
		return nil, &cant{say: says("warn", "This key is in use.", "Only one that was replaced can be retired.")}
	case !slices.Contains(s.rows, key) && !s.w.keys[key] && !s.retired[key]:
		return nil, refuse("neither the database nor the app server knows this key")
	}
	if why := s.w.whyNotRetire(s.saved, key); len(why) > 0 {
		return nil, stillNeeded(why).page()
	}
	n := 0
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM secrets WHERE key = $1`, key).Scan(&n); err != nil {
		return nil, err
	}
	page := &console.OperatorChange{OperatorFrame: console.OperatorFrame{Tab: "repairs"}, Back: keyPage, Danger: true,
		Heading: []console.Phrase{phrase("Retire the key"), {Name: key, Text: "?"}},
		Lines: [][]console.Phrase{{phrase("This deletes " + counted(n, "value", "values") + " sealed for it from the database, and can’t be undone.")},
			{phrase("Nothing can be sealed for this key again.")}},
		Type: "Type the key’s ID to retire it", Button: []console.Phrase{phrase("Retire it")},
		Facts: []console.OperatorFact{fact(phrase("No app’s newest secrets need it.")),
			mind(phrase("Backups of the database from before the key was replaced open only with its private half. Keep that, encrypted and outside the VM, until they have expired, except after a leak.")), notified}}
	if !slices.Contains(s.rows, key) && !s.retired[key] {
		page.Facts = append([]console.OperatorFact{mind(phrase("Nothing in the database is sealed for it. If it is the next key, don’t: it could never be used."))}, page.Facts...)
	}
	return page, nil
}
