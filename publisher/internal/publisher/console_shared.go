package publisher

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The apps of others that someone can open (docs/05-shared-with-you.md).

type sharedApps struct {
	apps    []sharedApp
	unknown bool // OpenFGA didn't say which, so there are none here
	away    bool // the app server doesn't answer, so whether they run isn't known
}

type sharedApp struct {
	name, author string
	down         bool // there is nothing to open right now
}

// appsAndShared is Apps, and what others share with them. The worker is asked
// once for both.
func (p *Publisher) appsAndShared(ctx context.Context, u User) ([]Status, *Together, *sharedApps, error) {
	mine, there, use, workerErr, err := p.statuses(ctx, "owner = $1", u.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	t, err := p.together(ctx, u, mine, use)
	if err != nil {
		return nil, nil, nil, err
	}
	s, err := p.sharedWith(ctx, u, there, workerErr != nil)
	return mine, t, s, err
}

// sharedWith asks OpenFGA about the apps that the record says are shared with
// this person. Only what both agree on is listed (D2).
func (p *Publisher) sharedWith(ctx context.Context, u User, there map[string]workerApp, away bool) (*sharedApps, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT apps.name, users.name, `+isStopped+`, live, computer IS NOT NULL, coalesce(seen, 0) FROM apps JOIN users ON users.id = apps.owner LEFT JOIN computers ON computers.id = computer
		WHERE deleted IS NULL AND apps.owner <> $1 AND (everyone OR EXISTS (SELECT FROM guests WHERE app = apps.name AND user_id = $1)) ORDER BY apps.name`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []sharedApp
	var names []string
	for rows.Next() {
		var a sharedApp
		var stopped bool
		var live int
		var atHome bool
		var seen int64
		if err := rows.Scan(&a.name, &a.author, &stopped, &live, &atHome, &seen); err != nil {
			return nil, err
		}
		// Someone else's computer isn't asked: this page would wait for it.
		w, away := there[a.name], away
		if atHome {
			w, away = workerApp{}, false
			if time.Since(time.Unix(seen, 0)) < answersLately {
				w.State = "running"
			}
		}
		if live == 0 && w.Current == 0 { // no version has worked yet
			continue
		}
		a.down = stopped || !away && w.State != "running"
		found, names = append(found, a), append(names, a.name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s := &sharedApps{away: away}
	open, err := p.access.Opening(ctx, u.ID, names)
	if err != nil { // the access package logs why
		s.unknown = true
		return s, nil
	}
	for _, a := range found {
		if open[a.name] {
			s.apps = append(s.apps, a)
		}
	}
	return s, nil
}

// differs writes what the page shows, for following. For nothing it is nothing.
func (s *sharedApps) differs(w io.Writer) {
	if s == nil || !s.unknown && s.apps == nil {
		return
	}
	fmt.Fprintf(w, "shared %t %t\n", s.unknown, s.away)
	for _, a := range s.apps {
		fmt.Fprintf(w, "%q %q %t\n", a.name, a.author, a.down)
	}
}

const (
	cantTellShared = "Which apps you can open can’t be told right now."
	tryLater       = "Try again in a few minutes."
	appsAwayToo    = "The apps may be away too. Nothing is lost, and there is nothing you need to do."
)

// section is the part of the page, or nil if it has nothing to say. alone is for
// a page that has nothing else, whose sentence is alone's.
func (p *Publisher) section(s *sharedApps, alone bool) *console.Shared {
	if s.apps == nil && (alone || !s.unknown) {
		return nil
	}
	c := &console.Shared{Alone: alone}
	if s.unknown {
		c.Note = cantTellShared + " " + tryLater
	}
	for _, a := range s.apps {
		t := console.Tile{Name: a.name, By: a.author, Link: p.appURL(a.name)}
		if a.down {
			t.Link, t.Gray, t.State = "", true, console.State{Kind: "unknown", Text: "Not running right now"}
		}
		c.Tiles = append(c.Tiles, t)
	}
	return c
}

// alone is the sentence of a viewer who has no apps from before.
func (s *sharedApps) alone() console.Say {
	say := func(level, text string, help ...string) console.Say {
		return console.Say{Level: level, Text: []console.Phrase{{Text: text}}, Help: help}
	}
	switch n := len(s.apps); {
	case s.unknown:
		return say("warn", cantTellShared, tryLater)
	case n == 0:
		return say("", "Nothing is shared with you yet.", "When someone here shares an app with you, it shows up on this page.")
	case s.away:
		return say("warn", "The app server doesn’t answer right now.", appsAwayToo)
	case n == 1:
		return say("", "One app is shared with you.")
	default:
		return say("", capital(inWords(n))+" apps are shared with you.")
	}
}

// awayToo is for a page that doesn't say otherwise that the app server is away.
func (p *Publisher) awayToo(c *console.Shared, s *sharedApps) {
	if c != nil && s.away {
		c.Note = "The app server doesn’t answer right now. " + appsAwayToo
	}
}
