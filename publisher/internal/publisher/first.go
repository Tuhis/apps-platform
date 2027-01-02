package publisher

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The guide to one's first app (docs/23-first-app.md), and what agents are told
// about it.

// guideStays is how long the guide shows its end, once the app is live.
const guideStays = 24 * time.Hour

// agentSeen notes the first time that an agent of someone's got in. Call it after
// the check of their role.
func (p *Publisher) agentSeen(ctx context.Context, u User) error {
	_, err := p.db.ExecContext(ctx, `UPDATE users SET agent_since = unixepoch() WHERE id = $1 AND agent_since IS NULL`, u.ID)
	return err
}

// firstLive is when an app of theirs was first live, or zero. It stays when the
// app is deleted. Someone who was deleted here and came back starts anew.
func (p *Publisher) firstLive(ctx context.Context, u User) (time.Time, error) {
	var at sql.NullInt64
	err := p.db.QueryRowContext(ctx, `SELECT min(time) FROM audit WHERE user_id = $1 AND event = 'app.published'
		AND time >= (SELECT first_seen FROM users WHERE id = $1)`, u.ID).Scan(&at)
	if err != nil || !at.Valid {
		return time.Time{}, err
	}
	return time.Unix(at.Int64, 0), nil
}

// firstSteps is how far someone is. nil means that they need no guide.
type firstSteps struct {
	connected bool
	app       *Status // or nothing yet
	live      bool
}

// firstSteps reads it from what happened, never from what someone clicked (D4).
// Apps with a trouble that the guide has no words for are for the list.
func (p *Publisher) firstSteps(ctx context.Context, u User, apps []Status) (*firstSteps, error) {
	if viewer, err := p.isViewer(ctx, u); err != nil || viewer || len(apps) > 1 {
		return nil, err
	}
	since, err := p.firstLive(ctx, u)
	if err != nil {
		return nil, err
	}
	s := &firstSteps{live: !since.IsZero()}
	if s.live && (len(apps) == 0 || time.Since(since) > guideStays) {
		return nil, nil
	}
	if err := p.db.QueryRowContext(ctx, `SELECT agent_since IS NOT NULL FROM users WHERE id = $1`, u.ID).Scan(&s.connected); err != nil {
		return nil, err
	}
	if len(apps) == 0 {
		return s, nil
	}
	s.app, s.connected = &apps[0], true
	if s.live {
		// Once it has been shared or there was a second one, the guide stays away.
		var over bool
		if err := p.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM apps WHERE owner = $1) > 1
			OR EXISTS (SELECT FROM audit WHERE app = $2 AND event IN ($3, $4))`, u.ID, s.app.Name, accessChanged, inviteMade).Scan(&over); err != nil {
			return nil, err
		}
		hits, err := p.hitsSince(ctx, s.app.Name, time.Now().Add(-24*time.Hour).Unix())
		if err != nil || over || !s.app.runs() || s.app.trouble(hits) != nil {
			return nil, err
		}
		return s, nil
	}
	if s.app.shown().Kind != "building" && (s.app.Stopped || s.app.paused || s.app.State != neverDeployed && s.app.State != neverWorked) {
		return nil, nil
	}
	return s, nil
}

// waits says whether something is expected to happen soon.
func (s *firstSteps) waits() bool { return s != nil && !s.live }

// differs writes what the guide shows, for following. What it shows of the app
// is there already.
func (s *firstSteps) differs(w io.Writer) {
	if s != nil {
		fmt.Fprintf(w, "first %t %t\n", s.connected, s.live)
	}
}

// guide is the page. What one has chosen comes from the address, and counts only
// if we know it.
func (p *Publisher) guide(f console.Frame, s *firstSteps, chosen url.Values) *console.Guide {
	g := &console.Guide{Frame: f, Address: p.cfg.PublicURL, Agent: console.AgentOf(chosen.Get("agent")), Idea: console.IdeaOf(chosen.Get("idea"))}
	switch {
	case s.app != nil:
		t := p.tile(s.app)
		g.Step, g.App, g.Live = console.StepOpen, &t, s.live
		g.Failed = !s.live && s.app.State == neverWorked && t.State.Kind != "building"
	case s.connected:
		g.Step = console.StepAsk
	case g.Agent != nil:
		g.Step = console.StepConnect
	default:
		g.Step = console.StepChoose
	}
	return g
}

// firstApp is what an agent is told until an app of its person's has been live
// (D8), or nothing.
func (p *Publisher) firstApp(ctx context.Context, u User) string {
	since, err := p.firstLive(ctx, u)
	if err != nil {
		p.log.Warn("asking whether it is someone's first app", "user", u.ID, "err", err)
		return ""
	}
	if !since.IsZero() {
		return ""
	}
	return "\n\n" + aFirstApp
}

const aFirstApp = `This is the person's first app here, so guide them. Keep it small. Ask at most two short questions, and choose the rest yourself, the app's name too. Say in plain words what you are doing and how long it may take. Once it is live, give them the address, say that only they can open it, and suggest one thing to try and one that you could change. Tell them that they can share it, but don't do it unasked.`
