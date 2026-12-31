package publisher

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

// The new console's pages about a secret (docs/04-new-console.md, "Entering a
// secret"). SetSecret does the work, as for today's pages.

func secretPath(app, name, after string) string {
	return "/apps/" + url.PathEscape(app) + "/secrets/" + url.PathEscape(name) + after
}

// aboutSecret checks the address, and finds the app as it is now.
func (p *Publisher) aboutSecret(ctx context.Context, u User, app, name string) (s Status, f console.Frame, err error) {
	if _, err = p.RequestSecret(ctx, u, app, name); err != nil {
		return
	}
	all, _, err := p.Apps(ctx, u)
	if err != nil {
		return
	}
	for _, s = range all {
		if s.Name == app {
			f, err = p.frame(ctx, u, name+" for "+app, "")
			return
		}
	}
	return s, f, refuse("you have no app called %q", app) // deleted meanwhile
}

func (s *Status) hasSecret(name string) bool { return slices.Contains(s.Secrets, name) }

func (p *Publisher) newSecretPage(rw http.ResponseWriter, r *http.Request, u User) error {
	app, name := r.PathValue("app"), r.PathValue("name")
	s, f, err := p.aboutSecret(r.Context(), u, app, name)
	if err != nil {
		return err
	}
	p.show(rw, http.StatusOK, &console.Secret{Frame: f, App: app, Name: name, Set: s.hasSecret(name)})
	return nil
}

func (p *Publisher) newSecretRemovePage(rw http.ResponseWriter, r *http.Request, u User) error {
	app, name := r.PathValue("app"), r.PathValue("name")
	s, f, err := p.aboutSecret(r.Context(), u, app, name)
	if err != nil {
		return err
	}
	if !s.Away && !s.hasSecret(name) {
		http.Redirect(rw, r, secretPath(app, name, "/removed"), http.StatusSeeOther)
		return nil
	}
	p.show(rw, http.StatusOK, &console.SecretRemove{Frame: f, App: app, Name: name})
	return nil
}

// newSecretNow is the page after a change. Anyone can make a link to it, so it
// asks how things are and takes only the names from the address.
func (p *Publisher) newSecretNow(removed bool) func(http.ResponseWriter, *http.Request, User) error {
	return func(rw http.ResponseWriter, r *http.Request, u User) error {
		app, name := r.PathValue("app"), r.PathValue("name")
		s, f, err := p.aboutSecret(r.Context(), u, app, name)
		if err != nil {
			return err
		}
		now := &console.SecretNow{Frame: f, App: app, Name: name, Removed: removed, Known: !s.Away, Set: s.hasSecret(name), State: s.shown()}
		if s.sealed {
			// What is saved is known here. But the app server can have one that was never
			// saved here.
			if s.Away && !now.Set {
				lost, err := p.lostSecrets(r.Context(), app, nil)
				if err != nil {
					return err
				}
				now.Known = !slices.Contains(lost, name)
			}
			now.Known, now.Away = now.Known || now.Set, s.Away
			// The note is about all of the app's secrets, and may be about another one.
			has, err := p.appHas(r.Context(), &s, name, now.Set)
			if err != nil {
				return err
			}
			if !has {
				if now.Waiting = s.SecretsNote == secretsBehind && !s.unconfirmed; !now.Waiting {
					now.Note = curly(s.SecretsNote)
				}
			}
		}
		if s.runs() {
			now.Open = p.appURL(app)
		}
		p.show(rw, http.StatusOK, now)
		return nil
	}
}

// appHas says whether the app server surely has a secret as it is saved here: set,
// or not.
func (p *Publisher) appHas(ctx context.Context, s *Status, name string, set bool) (has bool, err error) {
	if there := slices.Contains(s.there.Secrets, name); !set || !there {
		return set == there, nil
	} else if s.SecretsNote != secretsBehind {
		return s.SecretsNote == "", nil
	} else if s.unconfirmed {
		return false, nil
	}
	// It has an older set of ours. Was this one in it?
	err = p.db.QueryRowContext(ctx, `SELECT coalesce(max(revision), 0) <= $3 FROM secrets WHERE app = $1 AND name = $2`, s.Name, name, s.there.SecretsRevision).Scan(&has)
	return has, err
}

// newSecretDone answers a change that SetSecret made, or didn't. After one that
// worked, loading the page again must send nothing twice. What the app server
// said is kept nowhere, so that answer can't be an address of its own.
func (p *Publisher) newSecretDone(rw http.ResponseWriter, r *http.Request, u User, removing bool, err error) error {
	app, name := r.PathValue("app"), r.PathValue("name")
	if err == nil {
		after := "/saved"
		if removing {
			after = "/removed"
		}
		http.Redirect(rw, r, secretPath(app, name, after), http.StatusSeeOther)
		return nil
	}
	var told *userError
	if !errors.As(err, &told) || told.output == "" {
		return err
	}
	// It then has a title that says so.
	f, ferr := p.frame(r.Context(), u, cmp.Or(told.title, "That didn't work"), "")
	if ferr != nil {
		return err
	}
	p.show(rw, cmp.Or(told.status, http.StatusBadRequest), &console.SecretFailed{Frame: f, App: app, Name: name, Removing: removing, Saved: told.title != "",
		Reason: capital(told.text) + ".", Output: console.Words{From: "The app server says", Text: told.output}})
	return nil
}
