package publisher

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The new console (docs/04-new-console.md). The routes, who may use them and
// what they do are the same as for today's. Only the pages differ, for those
// whom the setting names (D14).

func (p *Publisher) hasNewConsole(u User) bool {
	for id := range strings.SplitSeq(p.cfg.NewConsole, ",") {
		if id = strings.TrimSpace(id); id == "everyone" || id != "" && id == u.ID {
			return true
		}
	}
	return false
}

// frame is what the page has around it. current is the menu's entry for it.
func (p *Publisher) frame(ctx context.Context, u User, title, current string) (console.Frame, error) {
	viewer, err := p.isViewer(ctx, u)
	return console.Frame{Brand: p.cfg.Name, Title: title, User: u.Name, Current: current, Viewer: viewer}, err
}

// show sends a page. The policy is set here, so none can lack it.
func (p *Publisher) show(rw http.ResponseWriter, status int, page console.Page) {
	b, err := console.Render(page)
	if err != nil {
		p.log.Error("rendering", "err", err)
		http.Error(rw, "something went wrong here", http.StatusInternalServerError)
		return
	}
	h := rw.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", console.Policy(page))
	h.Set("Referrer-Policy", "same-origin")
	rw.WriteHeader(status)
	rw.Write(b)
}

func (p *Publisher) refused(rw http.ResponseWriter, r *http.Request, u User, status int, old page, why error) {
	f := console.Frame{Brand: p.cfg.Name, Title: old.Title, User: u.Name, Bare: true}
	// Someone who may do nothing here gets no menu. Neither does anyone while
	// access can't be checked: its entries would only refuse them too, and
	// asking again would make them wait twice.
	if !errors.Is(why, errCantAsk) {
		if with, err := p.frame(r.Context(), u, old.Title, ""); err == nil {
			f = with
		}
	}
	p.show(rw, status, &console.Refused{Frame: f, Heading: strings.ReplaceAll(old.Title, "'", "’"), Reason: old.Error,
		Output: console.Words{From: "The app server says", Text: old.Output}})
}
