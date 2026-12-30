package publisher

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The operator's pages (docs/04-new-console.md). They do what the commands do,
// through the same functions. Here are the routes and the changes, and in
// console_operator_pages.go what the pages show.

const maxOperatorForm = 16 << 10

// operatorRoutes adds them, and the one for every address that there isn't. Only
// those who have the new console get this far.
func (p *Publisher) operatorRoutes(mux *http.ServeMux) (patterns []string) {
	signedIn := func(rw http.ResponseWriter, r *http.Request) (u User, ok bool) {
		if u, ok = userFrom(r.Header); !ok {
			http.Error(rw, "sign in first", http.StatusUnauthorized)
			return u, false
		}
		if err := p.Seen(r.Context(), u); err != nil {
			p.failPage(rw, r, u, err)
			return u, false
		}
		return u, true
	}
	// Both answers must be the same to who isn't an operator (D18), and take as
	// long. So this one asks too.
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		if u, ok := signedIn(rw, r); !ok {
			return
		} else if _, err := p.access.Shows(r.Context(), u.ID, access.Operate); err != nil {
			p.failPage(rw, r, u, errCantAsk)
		} else {
			p.failPage(rw, r, u, p.nowhere(r.Context(), u))
		}
	})
	operate := func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error) {
		patterns = append(patterns, pattern)
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			u, ok := signedIn(rw, r)
			if !ok {
				return
			}
			if yes, err := p.access.May(r.Context(), u.ID, access.Operate); err != nil {
				p.failPage(rw, r, u, errCantAsk)
				return
			} else if !yes {
				p.failPage(rw, r, u, p.nowhere(r.Context(), u))
				return
			}
			if err := f(rw, r, u); err != nil {
				p.operatorFailed(rw, r, u, err)
			}
		})
	}
	// change is a page that asks and the form on it. ask makes the page. do
	// makes the change and says where to go then. Its error that is a retry
	// shows the page again.
	change := func(pattern string, ask func(ctx context.Context, r *http.Request) (*console.OperatorChange, error), do func(ctx context.Context, r *http.Request, u User) (next string, err error)) {
		show := func(rw http.ResponseWriter, r *http.Request, u User, status int, wrong string) error {
			page, err := ask(r.Context(), r)
			if err != nil {
				return err
			}
			page.Error = wrong
			if page.OperatorFrame, err = p.operatorFrame(r.Context(), u, "Operator", page.Tab); err != nil {
				return err
			}
			p.show(rw, status, page)
			return nil
		}
		operate("GET "+pattern, func(rw http.ResponseWriter, r *http.Request, u User) error {
			return show(rw, r, u, http.StatusOK, "")
		})
		operate("POST "+pattern, func(rw http.ResponseWriter, r *http.Request, u User) error {
			r.Body = http.MaxBytesReader(rw, r.Body, maxOperatorForm)
			if err := r.ParseForm(); err != nil {
				return refuse("the form didn't arrive whole")
			}
			// It goes on if the person leaves, or half of it could be missing.
			next, err := do(context.WithoutCancel(r.Context()), r, u)
			if again := (retry)(""); errors.As(err, &again) {
				return show(rw, r, u, http.StatusBadRequest, string(again))
			} else if err != nil {
				return err
			}
			http.Redirect(rw, r, next, http.StatusSeeOther)
			return nil
		})
	}

	operate("GET /operator", p.operatorApps)
	operate("GET /operator/apps/{app}", p.operatorApp)
	operate("GET /operator/people", p.operatorPeople)
	operate("GET /operator/people/{id}", p.operatorPerson)
	operate("GET /operator/repairs", p.operatorRepairs)
	operate("GET /operator/notes", p.operatorNotes)

	change("/operator/apps/{app}/limits", p.askAppLimits, func(ctx context.Context, r *http.Request, u User) (string, error) {
		set, err := limitsFrom(r, appAllowances)
		if err != nil {
			return "", err
		}
		_, err = p.setAppLimits(ctx, u, r.PathValue("app"), set)
		return operatorApp(r.PathValue("app")), err
	})
	change("/operator/apps/{app}/stop", p.askStop, func(ctx context.Context, r *http.Request, u User) (string, error) {
		return operatorApp(r.PathValue("app")), p.AdminStop(ctx, u, r.PathValue("app"))
	})
	change("/operator/apps/{app}/release", p.askRelease, func(ctx context.Context, r *http.Request, u User) (string, error) {
		return operatorApp(r.PathValue("app")), p.AdminRelease(ctx, u, r.PathValue("app"))
	})
	change("/operator/apps/{app}/delete", p.askDelete, func(ctx context.Context, r *http.Request, u User) (string, error) {
		app := r.PathValue("app")
		if strings.TrimSpace(r.PostForm.Get("typed")) != app {
			return "", retry("That isn’t the app’s name, so nothing is deleted.")
		}
		return "/operator", p.AdminDelete(ctx, u, app)
	})
	change("/operator/people/{id}/role", p.askRole, func(ctx context.Context, r *http.Request, u User) (string, error) {
		id, name, err := p.operatorsPerson(ctx, r.PathValue("id"))
		if err != nil {
			return "", err
		}
		if !r.PostForm.Has("role") {
			return "", retry("Choose one of the three.")
		}
		_, _, err = p.setRole(ctx, u, id, name, access.Role(r.PostForm.Get("role")))
		return operatorPerson(id), err
	})
	change("/operator/people/{id}/operator", p.askOperator, func(ctx context.Context, r *http.Request, u User) (string, error) {
		id, name, err := p.operatorsPerson(ctx, r.PathValue("id"))
		if err != nil {
			return "", err
		}
		// The page may be old, so the form says what it was about.
		on := r.PostForm.Get("on") == "on"
		if !on && r.PostForm.Get("on") != "off" {
			return "", refuse("the form didn't arrive whole")
		}
		if typed := strings.TrimSpace(r.PostForm.Get("typed")); typed != cmp.Or(name, id) && typed != id {
			return "", retry("That is neither their name nor their ID, so nothing is changed.")
		}
		if err := p.setOperator(ctx, u, id, name, on); err != nil {
			return "", err
		}
		if id == u.ID && !on {
			return "/", nil
		}
		return operatorPerson(id), nil
	})
	change("/operator/people/{id}/limits", p.askUserLimits, func(ctx context.Context, r *http.Request, u User) (string, error) {
		set, err := limitsFrom(r, userAllowances)
		if err != nil {
			return "", err
		}
		_, err = p.setUserLimits(ctx, u, r.PathValue("id"), set)
		return operatorPerson(r.PathValue("id")), err
	})
	change("/operator/repairs/rebuild", p.askRebuild, func(ctx context.Context, _ *http.Request, u User) (string, error) {
		run, err := p.startRebuild(ctx, u)
		if errors.Is(err, errLocked) {
			return "", refuse("a rebuild is under way already. Repairs shows how far it is")
		} else if errors.Is(err, errWorkerAway) {
			return "", told(err)
		} else if err != nil {
			return "", err
		}
		run.do(func(string, ...any) {}) // the page reads the record
		return "/operator/repairs", nil
	})
	change("/operator/notes/{note}/close", p.askClose, func(ctx context.Context, r *http.Request, u User) (string, error) {
		return "/operator/notes", p.deleteFeedback(ctx, u, r.PathValue("note"))
	})
	return patterns
}

// retry is what was wrong with a form that is shown again.
type retry string

func (r retry) Error() string { return string(r) }

func operatorApp(app string) string   { return "/operator/apps/" + url.PathEscape(app) }
func operatorPerson(id string) string { return "/operator/people/" + url.PathEscape(id) }

// nowhere is the answer for an address that there isn't.
func (p *Publisher) nowhere(ctx context.Context, u User) error {
	if err := p.may(ctx, u, access.OpenApps, "an unknown address"); err != nil {
		return err
	}
	return &userError{status: http.StatusNotFound, text: "there is nothing at this address"}
}

func (p *Publisher) operatorFrame(ctx context.Context, u User, title, tab string) (console.OperatorFrame, error) {
	f, err := p.frame(ctx, u, title, "operator")
	return console.OperatorFrame{Frame: f, Tab: tab}, err
}

// operatorFailed is failPage for an operator, whom it leads back to the page
// that they came from.
func (p *Publisher) operatorFailed(rw http.ResponseWriter, r *http.Request, u User, err error) {
	if half := (*halfDone)(nil); errors.As(err, &half) {
		p.log.Error("a change is half done", "path", r.URL.Path, "err", err)
		text, output := half.text, ""
		if half.again != "" {
			text += ". Try again"
		}
		if w := (*workerError)(nil); errors.As(err, &w) {
			output = w.text
		}
		err = &userError{text: text, output: output}
	}
	status, pg := p.failure(r, u, err)
	f, frameErr := p.operatorFrame(r.Context(), u, pg.Title, "")
	f.Bare = frameErr != nil
	back := "/operator"
	if parts := strings.Split(r.URL.Path, "/"); len(parts) > 2 { // our own words, never a name
		for _, tab := range []string{"people", "repairs", "notes"} {
			if parts[2] == tab {
				back += "/" + tab
			}
		}
	}
	p.show(rw, status, &console.Refused{Frame: f.Frame, Heading: strings.ReplaceAll(pg.Title, "'", "’"), Reason: pg.Error,
		Output: console.Words{From: "The app server says", Text: pg.Output}, Back: back})
}

// operatorsPerson finds who an ID in an address stands for. Never by name: two
// people can have the same one. name is empty for someone who never visited.
func (p *Publisher) operatorsPerson(ctx context.Context, id string) (_, name string, err error) {
	if !access.UserID.MatchString(id) {
		return "", "", refuse("that isn't the ID of a login")
	}
	people, err := p.people(ctx)
	for _, u := range people {
		if u.id == id {
			return id, u.name, nil
		}
	}
	return id, "", err
}

// limitsFrom reads the form as the arguments of the command.
func limitsFrom(r *http.Request, known []allowance) (set []string, err error) {
	if r.PostForm.Has("default") {
		return []string{"default"}, nil
	}
	for _, a := range known {
		if n := strings.TrimSpace(r.PostForm.Get(a.name)); n != "" {
			set = append(set, a.name+"="+n)
		}
	}
	if set == nil {
		return nil, retry("Nothing was entered, so nothing is changed.")
	}
	// Apart from the worker's limits, so that a typing error keeps the page.
	var l any = &Limits{}
	if known[1].name == "disk" {
		l = &OwnerLimits{}
	}
	if apply(set, known, l) != nil {
		return nil, retry(fmt.Sprintf("Enter whole numbers from 1 to %d.", maxLimit))
	}
	return set, nil
}
