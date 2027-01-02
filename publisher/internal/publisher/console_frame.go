package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// What the console's pages have in common (docs/04-new-console.md).

// frame is what the page has around it. current is the menu's entry for it.
func (p *Publisher) frame(ctx context.Context, u User, title, current string) (console.Frame, error) {
	viewer, err := p.isViewer(ctx, u)
	f := console.Frame{Brand: p.cfg.Name, Title: title, User: u.Name, Current: current, Viewer: viewer, Account: err == nil && p.cfg.AccountClient != ""}
	noRole := false
	if told := (*userError)(nil); errors.As(err, &told) {
		noRole = told.status == http.StatusForbidden
	}
	if err == nil || noRole {
		// Without an answer there is just no entry.
		yes, askErr := p.access.Shows(ctx, u.ID, access.Operate)
		f.Operator = yes && askErr == nil
	}
	if noRole && f.Operator { // who needs no role to be here, and has nothing to connect
		f.Viewer, err = true, nil
	}
	return f, err
}

// show sends a page. The policy is set here, so none can lack it.
func (p *Publisher) show(rw http.ResponseWriter, status int, page console.Page) {
	p.showAs(rw, status, page, "same-origin")
}

func (p *Publisher) showAs(rw http.ResponseWriter, status int, page console.Page, referrer string) {
	b, err := console.Render(page)
	if err != nil {
		p.log.Error("rendering", "err", err)
		http.Error(rw, "something went wrong here", http.StatusInternalServerError)
		return
	}
	h := rw.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", console.Policy(page))
	h.Set("Referrer-Policy", referrer)
	rw.WriteHeader(status)
	rw.Write(b)
}

func (p *Publisher) refused(rw http.ResponseWriter, r *http.Request, u User, status int, why failed, cause error) {
	f := console.Frame{Brand: p.cfg.Name, Title: why.title, User: u.Name, Bare: true}
	// Someone who may do nothing here gets no menu. Neither does anyone while
	// access can't be checked: its entries would only refuse them too, and
	// asking again would make them wait twice.
	if !errors.Is(cause, errCantAsk) {
		if with, err := p.frame(r.Context(), u, why.title, ""); err == nil {
			f = with
		}
	}
	p.show(rw, status, &console.Refused{Frame: f, Heading: why.title, Reason: why.text, Output: console.Words{From: "The app server says", Text: why.output}})
}

// following is what a page that shows these apps puts into its Frame, so that the
// script loads it again when it would look different. address is the one of
// state that answers for the same apps. shared and first are only on the list.
func (p *Publisher) following(ctx context.Context, address string, apps []Status, shared *sharedApps, first *firstSteps) (console.Follow, error) {
	f := console.Follow{Address: address}
	h := sha256.New()
	// Nothing that changes all the time, such as what an app uses.
	for _, s := range apps {
		hits, err := p.hitsSince(ctx, s.Name, time.Now().Add(-24*time.Hour).Unix())
		if err != nil {
			return f, err
		}
		fmt.Fprintf(h, "%q %q %t %t %d %d %d %q %q %q\n", s.Name, s.State, s.Stopped, s.Away, s.Live, s.Newest,
			slices.Sorted(slices.Values(s.Versions)), slices.Sorted(slices.Values(s.Secrets)), s.SecretsNote, s.SecretsError)
		if v := s.Latest; v != nil {
			fmt.Fprintf(h, "%d %q %q\n", v.Version, v.State, v.Error)
		}
		for _, e := range hits {
			fmt.Fprintf(h, "%d %q\n", e.At, e.Kind)
		}
		f.Busy = f.Busy || s.shown().Kind == "building"
	}
	shared.differs(h)
	first.differs(h)
	f.Busy = f.Busy || first.waits()
	f.State = hex.EncodeToString(h.Sum(nil))[:16]
	return f, nil
}

// state answers the script: for all of one's apps, or for the one in the
// address.
func (p *Publisher) state(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	if app != "" {
		if _, err := ownApp(r.Context(), p.db, u, app); err != nil {
			return err
		}
	}
	var apps []Status
	var shared *sharedApps
	var err error
	if app == "" {
		apps, _, shared, err = p.appsAndShared(r.Context(), u)
	} else {
		apps, _, err = p.Apps(r.Context(), u)
	}
	if err != nil {
		return err
	}
	if shared != nil && shared.unknown {
		return errCantAsk // a page that has a list keeps it
	}
	if app != "" {
		apps = slices.DeleteFunc(apps, func(s Status) bool { return s.Name != app })
	}
	var first *firstSteps
	if app == "" {
		if first, err = p.firstSteps(r.Context(), u, apps); err != nil {
			return err
		}
	}
	f, err := p.following(r.Context(), r.URL.Path, apps, shared, first)
	if err != nil {
		return err
	}
	rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(rw, f.State)
	return nil
}
