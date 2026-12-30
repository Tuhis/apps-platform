package publisher

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// The console is for what an agent shouldn't see or can't do: typing secrets,
// and a look at one's apps. The proxy keeps out who isn't signed in.

//go:embed console.html
var consoleFiles embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"ago": func(t time.Time) string { return t.UTC().Format(timeFormat) },
}).ParseFS(consoleFiles, "console.html"))

const maxSecret = 32 << 10 // as in the worker

type page struct {
	User   User
	Viewer bool // may look at their apps, and change nothing
	Title  string
	Notice string
	Error  string
	Output string // from the worker: untrusted, and escaped like everything
	Data   any
}

func (p *Publisher) console() http.Handler {
	h, _ := p.consoleRoutes()
	return h
}

// consoleRoutes also returns the pattern of every route, for the tests.
func (p *Publisher) consoleRoutes() (_ http.Handler, patterns []string) {
	// Someone who has today's console gets today, where the new one's own routes
	// are addresses that don't exist.
	mux, today := http.NewServeMux(), http.NewServeMux()
	// Whatever isn't marked otherwise needs a creator. The question comes before
	// the app is looked up, so a refusal doesn't say whether there is one.
	answer := func(q access.Question, f func(rw http.ResponseWriter, r *http.Request, u User) error) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			u, ok := userFrom(r.Header)
			if !ok {
				http.Error(rw, "sign in first", http.StatusUnauthorized)
				return
			}
			err := p.Seen(r.Context(), u)
			if err == nil {
				err = p.may(r.Context(), u, q, r.Pattern)
			}
			if err == nil {
				err = f(rw, r, u)
			}
			if err != nil {
				p.failPage(rw, r, u, err)
			}
		}
	}
	needs := func(q access.Question, pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error) {
		patterns = append(patterns, pattern)
		mux.HandleFunc(pattern, answer(q, f))
		today.HandleFunc(pattern, answer(q, f))
	}
	handle := func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error) {
		needs(access.Publish, pattern, f)
	}
	needs(access.OpenApps, "GET /{$}", func(rw http.ResponseWriter, r *http.Request, u User) error {
		if p.hasNewConsole(u) {
			return p.newApps(rw, r, u)
		}
		viewer, err := p.isViewer(r.Context(), u)
		if err != nil {
			return err
		}
		apps, err := p.appList(r.Context(), u)
		if err != nil {
			return err
		}
		p.render(rw, http.StatusOK, "apps", page{User: u, Viewer: viewer, Title: "Your apps", Data: apps})
		return nil
	})
	needs(access.OpenApps, "GET /connect", func(rw http.ResponseWriter, r *http.Request, u User) error {
		if p.hasNewConsole(u) {
			return p.newConnect(rw, r, u)
		}
		viewer, err := p.isViewer(r.Context(), u)
		if err != nil {
			return err
		}
		p.render(rw, http.StatusOK, "connect", page{User: u, Viewer: viewer, Title: "Connect your agent", Data: p.cfg})
		return nil
	})
	needs(access.OpenApps, "GET /apps/{app}", p.appPage)
	needs(access.OpenApps, "GET /apps/{app}/versions/{version}/source", func(rw http.ResponseWriter, r *http.Request, u User) error {
		app := r.PathValue("app")
		if _, err := ownApp(r.Context(), p.db, u, app); err != nil {
			return err
		}
		version, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return refuse("bad version")
		}
		if _, err := getVersion(r.Context(), p.db, app, version); err != nil {
			return err
		}
		if _, err := os.Stat(p.sourcePath(app, version)); errors.Is(err, os.ErrNotExist) {
			return refuse("the source of version %d is no longer kept", version)
		}
		p.sendSource(rw, r, app, version)
		return nil
	})
	needs(access.OpenApps, "GET /apps/{app}/data", func(rw http.ResponseWriter, r *http.Request, u User) error {
		// It pauses the app for a moment, so nothing but this console and the
		// address bar can set it off. Friends' apps may count as the same site.
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "none", "same-origin":
		default:
			return refuse("use the link on the app's page here")
		}
		free, err := p.takeSlot(u.ID)
		if err != nil {
			return err
		}
		defer free()
		return p.sendData(rw, r, u, r.PathValue("app"))
	})
	handle("GET /apps/{app}/secrets/{name}", func(rw http.ResponseWriter, r *http.Request, u User) error {
		if p.hasNewConsole(u) {
			return p.newSecretPage(rw, r, u)
		}
		app, name := r.PathValue("app"), r.PathValue("name")
		if _, err := p.RequestSecret(r.Context(), u, app, name); err != nil {
			return err
		}
		p.render(rw, http.StatusOK, "secret", page{User: u, Title: name + " for " + app, Data: map[string]string{"App": app, "Name": name}})
		return nil
	})
	handle("POST /apps/{app}/secrets/{name}", func(rw http.ResponseWriter, r *http.Request, u User) error {
		r.Body = http.MaxBytesReader(rw, r.Body, 4*maxSecret) // encoded
		if err := r.ParseForm(); err != nil {
			return refuse("the form didn't arrive whole, or the value is too long")
		}
		app, name := r.PathValue("app"), r.PathValue("name")
		if r.PostForm.Has("remove") {
			if err := p.SetSecret(r.Context(), u, app, name, nil); p.hasNewConsole(u) {
				return p.newSecretDone(rw, r, u, true, err)
			} else if err != nil {
				return err
			}
			return done(rw, r, app, "", name+" is removed.")
		}
		// Browsers send line breaks as CRLF, and a pasted key often ends in one.
		value := strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get("value"), "\r\n", "\n"))
		if err := p.SetSecret(r.Context(), u, app, name, &value); p.hasNewConsole(u) {
			return p.newSecretDone(rw, r, u, false, err)
		} else if err != nil {
			return err
		}
		return done(rw, r, app, "", name+" is set.")
	})
	p.sharingPages(handle)
	// The new console's own.
	newer := func(q access.Question, pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error) {
		patterns = append(patterns, pattern)
		mux.HandleFunc(pattern, answer(q, f))
	}
	newer(access.OpenApps, "GET /state", p.newState)
	newer(access.OpenApps, "GET /apps/{app}/state", p.newState)
	newer(access.Publish, "POST /apps/{app}/start", p.startPage)
	newer(access.Publish, "GET /apps/{app}/versions/{version}/go-back", p.goBackPage)
	newer(access.Publish, "POST /apps/{app}/versions/{version}/go-back", p.goBackPage)
	newer(access.Publish, "GET /apps/{app}/delete", p.deletePage)
	newer(access.Publish, "POST /apps/{app}/delete", p.deletePage)
	newer(access.Publish, "GET /apps/{app}/secrets/{name}/saved", p.newSecretNow(false))
	newer(access.Publish, "GET /apps/{app}/secrets/{name}/removed", p.newSecretNow(true))
	newer(access.Publish, "GET /apps/{app}/secrets/{name}/remove", p.newSecretRemovePage)
	patterns = append(patterns, p.operatorRoutes(mux)...)
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if u, ok := userFrom(r.Header); ok && !p.hasNewConsole(u) {
			today.ServeHTTP(rw, r)
			return
		}
		mux.ServeHTTP(rw, r)
	})), patterns
}

// isViewer is for what a page says. Someone with less doesn't get that far.
func (p *Publisher) isViewer(ctx context.Context, u User) (bool, error) {
	err := p.may(ctx, u, access.Publish, "a page")
	var told *userError
	if errors.As(err, &told) && told.viewer {
		return true, nil
	}
	return false, err
}

// doneCookie has what a page is to say once. It isn't in the address, as a link
// must not be able to put words in the console's mouth. Browsers take a cookie
// with this prefix only from this very host, so an app can't set it either.
const doneCookie = "__Host-done"

// done forwards to one of the app's pages, which shows the notice.
func done(rw http.ResponseWriter, r *http.Request, app, page, notice string) error {
	setDone(rw, url.QueryEscape(app+" "+notice), 60)
	http.Redirect(rw, r, "/apps/"+url.PathEscape(app)+page, http.StatusSeeOther)
	return nil
}

func setDone(rw http.ResponseWriter, value string, seconds int) {
	http.SetCookie(rw, &http.Cookie{Name: doneCookie, Value: value, Path: "/", MaxAge: seconds, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

// notice returns what done left for a page of this app, once.
func notice(rw http.ResponseWriter, r *http.Request, app string) string {
	c, err := r.Cookie(doneCookie)
	if err != nil {
		return ""
	}
	setDone(rw, "", -1)
	s, _ := url.QueryUnescape(c.Value)
	if of, text, _ := strings.Cut(s, " "); of == app {
		return text
	}
	return ""
}

func (p *Publisher) appPage(rw http.ResponseWriter, r *http.Request, u User) error {
	app := r.PathValue("app")
	viewer, err := p.isViewer(r.Context(), u)
	if err != nil {
		return err
	}
	if _, err := ownApp(r.Context(), p.db, u, app); err != nil {
		return err
	}
	all, together, err := p.Apps(r.Context(), u)
	if err != nil {
		return err
	}
	var data appPageData
	for _, s := range all {
		if s.Name == app {
			data.Status = s
		}
	}
	data.URL = p.appURL(app)
	if data.Page, err = p.appUse(r.Context(), app, data.Use, r.URL.Query().Get("days"), viewer); err != nil {
		return err
	}
	if together != nil {
		data.Page.Why = together.Why
	}
	if data.Shared, err = p.Shared(r.Context(), u, app); err != nil {
		return err
	}
	if data.Recent, err = p.recent(r.Context(), app); err != nil {
		return err
	}
	if p.hasNewConsole(u) {
		return p.newAppPage(rw, r, u, viewer, &data)
	}
	p.render(rw, http.StatusOK, "app", page{User: u, Viewer: viewer, Title: app, Notice: notice(rw, r, app), Data: data})
	return nil
}

type appPageData struct {
	Status
	URL    string
	Page   *appUsePage
	Shared *Shared
	Recent []recentVersion
}

type recentVersion struct {
	Version
	Source bool // still kept
}

func (p *Publisher) recent(ctx context.Context, app string) ([]recentVersion, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT version, created, state, error FROM versions WHERE app = $1 ORDER BY version DESC LIMIT 20`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []recentVersion
	for rows.Next() {
		var v recentVersion
		var created int64
		if err := rows.Scan(&v.Version.Version, &created, &v.State, &v.Error); err != nil {
			return nil, err
		}
		v.Created = time.Unix(created, 0)
		_, err := os.Stat(p.sourcePath(app, v.Version.Version))
		v.Source = err == nil
		all = append(all, v)
	}
	return all, rows.Err()
}

// SetSecret passes the value to the worker, which keeps it. Here it is neither
// stored nor logged. A nil value removes the secret.
func (p *Publisher) SetSecret(ctx context.Context, u User, app, name string, value *string) error {
	if _, err := p.RequestSecret(ctx, u, app, name); err != nil {
		return err
	}
	if value != nil && (*value == "" || len(*value) > maxSecret || strings.ContainsRune(*value, 0)) {
		return refuse("the value is empty, or longer than %d KB", maxSecret>>10)
	}
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := changeable(ctx, p.db, u, app); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	event := "secret.set"
	if value == nil {
		event = "secret.removed"
	}
	// Recorded first: the worker may keep the change even if it answers with an
	// error, and an attempt too many in the audit log does no harm.
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error { return p.audit(ctx, tx, u, app, event, name, "") }); err != nil {
		return err
	}
	err = p.worker.setSecret(ctx, app, name, value)
	var w *workerError
	if errors.As(err, &w) && w.status >= 500 {
		// The worker answers the same whether it failed before or after saving.
		text := fmt.Sprintf("%s may not have been saved, or %s didn't start with it. Look at the reason below, and try again if in doubt", name, app)
		if value == nil {
			text = fmt.Sprintf("%s may not have been removed, or %s didn't start without it. Look at the reason below. If the app's page still lists %s, remove it again", name, app, name)
		}
		return &userError{text: text, output: w.text}
	}
	return told(err)
}

func (p *Publisher) failPage(rw http.ResponseWriter, r *http.Request, u User, err error) {
	status, pg := p.failure(r, u, err)
	if p.hasNewConsole(u) {
		if told := (*userError)(nil); errors.As(err, &told) && told.people != "" {
			pg.Error = capital(told.people) + "."
		}
		p.refused(rw, r, u, status, pg, err)
		return
	}
	p.render(rw, status, "failed", pg)
}

// failure says what went wrong, and logs it unless it is the person's to know.
func (p *Publisher) failure(r *http.Request, u User, err error) (status int, pg page) {
	pg = page{User: u, Title: "That didn't work", Error: "Something went wrong here. Try again later."}
	status = http.StatusInternalServerError
	var told *userError
	if errors.As(err, &told) {
		status, pg.Error, pg.Output = cmp.Or(told.status, http.StatusBadRequest), capital(told.text)+".", told.output
		switch told.status {
		case http.StatusForbidden:
			pg.Title = "No access"
		case http.StatusNotFound:
			pg.Title = "Not found"
		}
	}
	if told == nil || err != error(told) {
		p.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	return status, pg
}

func (p *Publisher) render(rw http.ResponseWriter, status int, name string, pg page) {
	var b strings.Builder
	if err := pages.ExecuteTemplate(&b, name, pg); err != nil {
		p.log.Error("rendering", "page", name, "err", err)
		http.Error(rw, "something went wrong here", http.StatusInternalServerError)
		return
	}
	h := rw.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("Referrer-Policy", "same-origin")
	rw.WriteHeader(status)
	rw.Write([]byte(b.String()))
}
