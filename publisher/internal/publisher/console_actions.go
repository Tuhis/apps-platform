package publisher

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// What a creator can do to an app in the console. It is what the agents'
// tools do, by the same functions (D16). Afterwards the browser goes to a page
// that shows how things are, so that loading it again repeats nothing.

const maxActionForm = 4 << 10

func (p *Publisher) startPage(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	if err := p.StartApp(r.Context(), u, app); err != nil {
		return err
	}
	http.Redirect(rw, r, "/apps/"+url.PathEscape(app), http.StatusSeeOther)
	return nil
}

// one is a person's app as it is now.
func (p *Publisher) one(ctx context.Context, u User, app string) (*Status, error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return nil, err
	}
	all, _, err := p.Apps(ctx, u)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(s Status) bool { return s.Name == app })
	if i < 0 { // deleted a moment ago
		return nil, refuse("you have no app called %q", app)
	}
	return &all[i], nil
}

// canGoBackTo says whether the app server can still run a version that doesn't
// run now.
func (s *Status) canGoBackTo(v Version) bool {
	return !s.Stopped && v.State == "live" && v.Version != s.Live && slices.Contains(s.Versions, v.Version)
}

func (p *Publisher) goBackPage(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	s, err := p.one(r.Context(), u, app)
	if err != nil {
		return err
	}
	number, err := strconv.Atoi(r.PathValue("version"))
	if err != nil {
		return refuse("bad version")
	}
	if _, err := changeable(r.Context(), p.db, u, app); err != nil {
		return err
	}
	v, err := getVersion(r.Context(), p.db, app, number)
	if err != nil {
		return err
	}
	switch {
	case number == s.Live && r.Method == http.MethodPost: // a second tap
		http.Redirect(rw, r, "/apps/"+url.PathEscape(app), http.StatusSeeOther)
		return nil
	case number == s.Live:
		return refuse("version %d is the one that %s has now", number, app)
	case s.State == workerAway:
		return refuse("%s", s.where("the app server doesn't answer. Try again in a few minutes"))
	case !s.canGoBackTo(*v):
		return refuse(s.where("the app server")+" can't run version %d any more. Your agent can build it again from its source, if that is still kept", number)
	}
	if r.Method == http.MethodPost {
		if err := p.Rollback(r.Context(), u, app, number); err != nil {
			return err
		}
		http.Redirect(rw, r, "/apps/"+url.PathEscape(app), http.StatusSeeOther)
		return nil
	}
	f, err := p.frame(r.Context(), u, "Go back to version "+strconv.Itoa(number), "apps")
	if err != nil {
		return err
	}
	pg := &console.GoBack{Frame: f, App: app, Version: number, Deployed: v.Created}
	if slices.Contains(s.Versions, s.Live) {
		pg.Kept = s.Live
	}
	p.show(rw, http.StatusOK, pg)
	return nil
}

func (p *Publisher) deletePage(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	if _, err := ownApp(r.Context(), p.db, u, app); err != nil {
		return err
	}
	status, wrong := http.StatusOK, false
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(rw, r.Body, maxActionForm)
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole")
		}
		// Byte for byte, and only from the form: a link can't bring the name.
		if r.PostForm.Get("name") == app {
			if err := p.DeleteApp(r.Context(), u, app); err != nil {
				return err
			}
			http.Redirect(rw, r, "/", http.StatusSeeOther)
			return nil
		}
		status, wrong = http.StatusBadRequest, true
	}
	if _, err := changeable(r.Context(), p.db, u, app); err != nil {
		return err
	}
	s, err := p.one(r.Context(), u, app)
	if err != nil {
		return err
	}
	f, err := p.frame(r.Context(), u, "Delete "+app, "apps")
	if err != nil {
		return err
	}
	pg := &console.Delete{Frame: f, App: app, Data: s.Live != 0, Wrong: wrong}
	use, at := s.Use, time.Now()
	if use == nil {
		if use, at, err = p.lastUse(r.Context(), app); err != nil {
			return err
		}
	}
	if use != nil {
		pg.Keeps = showBytes(use.Data)
		if old := time.Since(at); old > pointEvery {
			pg.Age = roughly(old)
		}
	}
	p.show(rw, status, pg)
	return nil
}
