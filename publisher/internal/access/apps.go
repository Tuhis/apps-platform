package access

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Who can open an app: docs/02-app-access.md. The publisher's database has the
// record of it, and what is here is a copy that carries the record's revision.

// Grant is one way into an app.
type Grant struct{ user, relation string }

var (
	Owner    = func(user string) Grant { return Grant{"user:" + user, "owner"} }
	Guest    = func(user string) Grant { return Grant{"user:" + user, "guest"} }
	Everyone = Grant{platform + "#viewer", "guest"} // who has a role
)

// User is the ID of the person, or "" for Everyone.
func (g Grant) User() string {
	id, _ := strings.CutPrefix(g.user, "user:")
	if id == g.user {
		return ""
	}
	return id
}

func (g Grant) String() string {
	if g == Everyone {
		return "everyone"
	}
	return g.relation + " " + strings.TrimPrefix(g.user, "user:")
}

// AppAccess is what OpenFGA has about an app.
type AppAccess struct {
	Revision int64   // the highest, or -1 if there is none
	Late     []int64 // lower ones, which only a write that came late leaves
	Grants   map[Grant]bool
}

func appObject(app string) string { return "app:" + app }

func (a *AppAccess) add(t tuple) {
	if t.Relation != "copied" {
		a.Grants[Grant{t.User, t.Relation}] = true
		return
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(t.User, "revision:"), 10, 64)
	if err != nil || n < 0 { // nothing of ours writes that
		return
	}
	if n > a.Revision {
		n, a.Revision = a.Revision, n
	}
	if n >= 0 {
		a.Late = append(a.Late, n)
	}
}

func newAppAccess() *AppAccess { return &AppAccess{Revision: -1, Grants: map[Grant]bool{}} }

// App reads what there is about an app. One that OpenFGA doesn't know has no
// revision.
func (c *Client) App(ctx context.Context, app string) (*AppAccess, error) {
	a := newAppAccess()
	err := c.read(ctx, map[string]string{"object": appObject(app)}, func(t tuple) { a.add(t) })
	return a, err
}

// All reads who has what, and what there is about each app.
func (c *Client) All(ctx context.Context) (*Standing, map[string]*AppAccess, error) {
	people, apps := newStanding(), map[string]*AppAccess{}
	err := c.read(ctx, nil, func(t tuple) {
		if t.Object == platform {
			people.add(t)
		} else if app, ok := strings.CutPrefix(t.Object, "app:"); ok {
			if apps[app] == nil {
				apps[app] = newAppAccess()
			}
			apps[app].add(t)
		}
	})
	return people, apps, err
}

// ChangeApp replaces the revision of what was read before, together with the
// grants, in one write. If that revision isn't there any more, or anything else
// isn't as it was read, nothing changes and the error is ErrChanged. So the
// write does no harm however late it comes. From no revision, it only sets the
// first one, 0.
func (c *Client) ChangeApp(ctx context.Context, app string, from *AppAccess, to int64, add, remove []Grant) error {
	object := appObject(app)
	revision := func(n int64) tuple { return tuple{fmt.Sprintf("revision:%d", n), "copied", object} }
	var writes, deletes []tuple
	if from.Revision < 0 {
		if to != 0 || add != nil || remove != nil {
			return errors.New("an app's first revision is 0, and has nothing with it")
		}
	} else {
		if to <= from.Revision {
			return fmt.Errorf("revision %d isn't newer than %d", to, from.Revision)
		}
		for _, n := range append(slices.Clone(from.Late), from.Revision) {
			deletes = append(deletes, revision(n))
		}
	}
	writes = append(writes, revision(to))
	for _, g := range add {
		writes = append(writes, tuple{g.user, g.relation, object})
	}
	for _, g := range remove {
		deletes = append(deletes, tuple{g.user, g.relation, object})
	}
	at, err := c.find(ctx)
	if err != nil {
		return err
	}
	// By default, removing what isn't there is an error, and so is adding what is.
	body := map[string]any{"authorization_model_id": at.model, "writes": map[string]any{"tuple_keys": writes}}
	if deletes != nil {
		body["deletes"] = map[string]any{"tuple_keys": deletes}
	}
	err = c.once(ctx, http.MethodPost, "/stores/"+at.store+"/write", body, nil)
	var s *status
	if errors.As(err, &s) && (s.code == http.StatusConflict || strings.Contains(s.text, "write_failed_due_to_invalid_input")) {
		return ErrChanged
	}
	return err
}

// ErrChanged is for something else having been written meanwhile.
var ErrChanged = errors.New("OpenFGA has something else by now")

// MayOpen asks both questions about opening an app: whether someone may open
// apps at all, and whether they may open this one. Only two clear yeses are a
// yes. An empty app is none. With an error the caller must refuse: there was no
// answer that decides it.
func (c *Client) MayOpen(ctx context.Context, user, app string) (apps, this bool, err error) {
	if !UserID.MatchString(user) {
		c.failed.Add(1)
		return false, false, errors.New("not a user's ID")
	}
	asked, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var thisErr error
	var second sync.WaitGroup
	if app != "" {
		second.Go(func() { this, thisErr = c.askAbout(asked, user, "can_open", appObject(app)) })
	}
	apps, err = c.ask(asked, user, OpenApps)
	second.Wait()
	if err == nil && apps {
		err = thisErr
	}
	switch {
	case err != nil && left(ctx):
	case err != nil:
		c.failed.Add(1)
	case apps && this:
		c.allowed.Add(1)
	default:
		c.refused.Add(1)
	}
	c.note(ctx, errors.Join(err, thisErr))
	if err != nil {
		return false, false, err
	}
	return apps, apps && this, nil
}

const readTime = 10 * time.Second // for all pages

// read goes through all tuples that match. Those that are written meanwhile may
// be missing.
func (c *Client) read(ctx context.Context, match map[string]string, f func(tuple)) error {
	ctx, cancel := context.WithTimeout(ctx, readTime)
	defer cancel()
	at, err := c.find(ctx)
	if err != nil {
		return err
	}
	for token := ""; ; {
		var page struct {
			Tuples *[]struct {
				Key tuple `json:"key"`
			} `json:"tuples"`
			Next string `json:"continuation_token"`
		}
		q := map[string]any{"page_size": 100, "continuation_token": token, "consistency": "HIGHER_CONSISTENCY"}
		if match != nil {
			q["tuple_key"] = match
		}
		if err := c.call(ctx, http.MethodPost, "/stores/"+at.store+"/read", q, &page); err != nil {
			return err
		}
		if page.Tuples == nil { // or everything would look removed
			return errors.New("OpenFGA's answer has no list")
		}
		for _, t := range *page.Tuples {
			f(t.Key)
		}
		if token = page.Next; token == "" {
			return nil
		}
	}
}

// perBatch is how many questions OpenFGA takes at once, unless set otherwise.
const perBatch = 50

// Opening says which of these apps someone can open, as MayOpen would for each.
// With an error nothing is known. It is for what a page shows, so a no isn't
// counted as a refusal.
func (c *Client) Opening(ctx context.Context, user string, apps []string) (map[string]bool, error) {
	if len(apps) == 0 {
		return nil, nil
	}
	open, err := map[string]bool(nil), errors.New("not a user's ID")
	if UserID.MatchString(user) {
		open, err = c.opening(ctx, user, apps)
	}
	if err != nil && !left(ctx) {
		c.failed.Add(1)
	}
	c.note(ctx, err)
	return open, err
}

func (c *Client) opening(ctx context.Context, user string, apps []string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	at, err := c.find(ctx)
	if err != nil {
		return nil, err
	}
	type question struct {
		Key tuple  `json:"tuple_key"`
		ID  string `json:"correlation_id"`
	}
	open := map[string]bool{}
	for some := range slices.Chunk(apps, perBatch-1) {
		// Each batch has both of MayOpen's questions.
		ask := []question{{tuple{"user:" + user, string(OpenApps), platform}, "apps"}}
		for i, app := range some {
			ask = append(ask, question{tuple{"user:" + user, "can_open", appObject(app)}, strconv.Itoa(i)})
		}
		var answer struct {
			Result map[string]struct {
				Allowed *bool
				Error   any
			}
		}
		if err := c.call(ctx, http.MethodPost, "/stores/"+at.store+"/batch-check", map[string]any{
			"authorization_model_id": at.model,
			"checks":                 ask,
			"consistency":            "HIGHER_CONSISTENCY",
		}, &answer); err != nil {
			return nil, err
		}
		for _, q := range ask {
			if a, ok := answer.Result[q.ID]; !ok || a.Allowed == nil || a.Error != nil {
				return nil, fmt.Errorf("OpenFGA didn't answer all questions: %.200q", fmt.Sprint(a.Error))
			}
		}
		for i, app := range some {
			if *answer.Result["apps"].Allowed && *answer.Result[strconv.Itoa(i)].Allowed {
				open[app] = true
			}
		}
	}
	return open, nil
}
