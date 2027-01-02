package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/check"
)

// operator is who sent a command. In the pages it is the person.
var operator = User{ID: "operator", Name: "the operator"}

// news is what the operator's phone is told about a change on the operator's
// pages (docs/04-new-console.md, D19). Who sent a command knows what they did.
func news(by User, format string, args ...any) string {
	if by == operator {
		return ""
	}
	return called(by.Name, by.ID) + " " + fmt.Sprintf(format, args...)
}

// halfDone is a change that didn't get through, or not everywhere. A command
// shows all of it, and a page not the cause, which may be about our network.
type halfDone struct {
	text  string
	again string // how to repeat it, for who sent a command
	err   error
}

func (e *halfDone) Error() string { return e.text + e.again + ": " + e.err.Error() }
func (e *halfDone) Unwrap() error { return e.err }

// AdminHandler is for the operator, who reaches it with a command in the pod
// (`publisher admin`). It has no login, so it must listen on loopback only.
func (p *Publisher) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, f func(ctx context.Context, by User, app string) error) {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			if err := f(context.WithoutCancel(r.Context()), operator, r.PathValue("app")); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			fmt.Fprintln(rw, "done")
		})
	}
	mux.HandleFunc("GET /list", p.adminList)
	mux.HandleFunc("POST /rebuild-all", p.adminRebuildAll)
	mux.HandleFunc("/limits", p.adminLimits)
	mux.HandleFunc("POST /secrets-adopt", p.adminSecrets("adopt"))
	mux.HandleFunc("POST /secrets-rekey", p.adminSecrets("rekey"))
	mux.HandleFunc("POST /secrets-retire/{key}", p.adminSecretsRetire)
	handle("POST /stop/{app}", p.AdminStop)
	handle("POST /release/{app}", p.AdminRelease)
	handle("POST /delete/{app}", p.AdminDelete)
	p.roleRoutes(mux)
	p.feedbackRoutes(mux)
	p.alarmRoutes(mux)
	return mux
}

func (p *Publisher) adminList(rw http.ResponseWriter, r *http.Request) {
	there, workerErr := p.worker.apps(r.Context())
	rows, err := p.db.QueryContext(r.Context(), `SELECT apps.name, users.name, computer IS NOT NULL, live, last, stopped, `+ownerPaused+`, everyone, (SELECT count(*) FROM guests WHERE app = apps.name) FROM apps JOIN users ON users.id = owner WHERE deleted IS NULL ORDER BY apps.name`)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tOWNER\tLIVE\tNEWEST\tOPEN TO\tSTATE")
	for rows.Next() {
		var app, owner string
		var live, last, guests int
		var atHome, stopped, paused, everyone bool
		if err := rows.Scan(&app, &owner, &atHome, &live, &last, &stopped, &paused, &everyone, &guests); err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		state := there[app].State
		if atHome { // which isn't asked, as it may be away
			state = "on its author's computer"
		} else if live != 0 && there[app].Current == 0 && workerErr == nil {
			state = "not on the app server"
		}
		if stopped {
			state += " (stopped by the operator)"
		}
		if paused {
			state += " (its author is paused)"
		}
		if why := there[app].SecretsError; why != "" && !atHome {
			state += ", secrets can't be opened: " + strings.Join(strings.Fields(why), " ")
		}
		open := "all viewers"
		if !everyone {
			open = fmt.Sprintf("author, %d guests", guests)
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\t%s\n", app, owner, live, last, open, state)
		delete(there, app)
	}
	for app, a := range there {
		fmt.Fprintf(w, "%.60q\t-\t%d\t-\tnobody\t%s, but not in the record\n", app, a.Current, a.State)
	}
	w.Flush()
	if err := errors.Join(workerErr, rows.Err()); err != nil {
		fmt.Fprintln(rw, "error:", err)
	}
}

// AdminStop stops an app until AdminRelease. The record comes first, so that
// it holds even if the worker is away: Watch stops what should be stopped.
func (p *Publisher) AdminStop(ctx context.Context, by User, app string) error {
	if err := p.setStopped(ctx, by, app, true); err != nil {
		return err
	}
	pl := p.at(ctx, app)
	if pl.home != nil { // visits end at once, also if the computer is away
		p.tellRelayNow(ctx)
	}
	if err := pl.stop(ctx, app); err != nil && !isStatus(err, http.StatusNotFound) {
		return &halfDone{text: "the author can't change " + app + " any more, but it may still run. This is tried again every half a minute", err: err}
	}
	return nil
}

func (p *Publisher) AdminRelease(ctx context.Context, by User, app string) error {
	if err := p.setStopped(ctx, by, app, false); err != nil {
		return err
	}
	pl := p.at(ctx, app)
	if pl.home != nil {
		p.tellRelayNow(ctx)
	}
	// It starts when its author's pause ends.
	if r, err := p.db.ExecContext(ctx, `UPDATE apps SET paused_ran = true WHERE name = $1 AND live <> 0 AND `+ownerPaused, app); err != nil {
		return err
	} else if n, _ := r.RowsAffected(); n == 1 {
		return nil
	}
	if err := pl.start(ctx, app); err != nil {
		return &halfDone{text: "the author can change " + app + " again, but it didn't start", err: err}
	}
	return nil
}

func (p *Publisher) setStopped(ctx context.Context, by User, app string, stopped bool) error {
	event, message := "app.released", news(by, "released %s", app)
	if stopped {
		event, message = "app.stopped", news(by, "stopped %s", app)
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE apps SET stopped = $1 WHERE name = $2 AND deleted IS NULL`, stopped, app)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return refuse("there is no app called %q", app)
		}
		return p.audit(ctx, tx, by, app, event, "", message)
	})
}

// AdminDelete also deletes an app that only the worker knows.
func (p *Publisher) AdminDelete(ctx context.Context, by User, app string) error {
	if !appRE.MatchString(app) {
		return refuse("bad app name")
	}
	unlock, err := p.lock(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()
	if n, err := unfinished(ctx, p.db, app); err != nil {
		return err
	} else if n != 0 {
		return refuse("version %d is still being deployed", n)
	}
	return p.remove(ctx, by, app, news(by, "deleted %s as an operator", app), true)
}

// Watch asks the worker for its apps twice a minute, for the metrics and to
// stop what should be stopped, and start what ran before its author was paused.
func (p *Publisher) Watch(ctx context.Context) {
	for {
		if err := p.check(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("checking the worker", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func (p *Publisher) check(ctx context.Context) error {
	p.checking.Lock() // so that none goes by what the worker said before another's change
	defer p.checking.Unlock()
	there, err := p.worker.apps(ctx)
	if err == nil {
		p.workerUp.Store(1)
	} else if ctx.Err() == nil {
		p.workerUp.Store(0)
	}
	if err != nil {
		return err
	}
	return p.stopAndStart(ctx, p.cloud(), there)
}

// stopAndStart stops at a place what the operator has stopped and what belongs to
// someone who is paused, and starts what ran before a pause that is over. there
// is what that place has.
func (p *Publisher) stopAndStart(ctx context.Context, pl *place, there map[string]workerApp) error {
	where := ""
	if pl.home != nil {
		where = pl.home.id
	}
	rows, err := p.db.QueryContext(ctx, `SELECT name, stopped, `+ownerPaused+`, paused_ran FROM apps
		WHERE deleted IS NULL AND coalesce(computer, '') = $1 AND (paused_ran OR `+isStopped+`) ORDER BY name`, where)
	if err != nil {
		return err
	}
	defer rows.Close()
	type marked struct {
		name                 string
		stopped, paused, ran bool
	}
	var all []marked
	for rows.Next() {
		var a marked
		if err := rows.Scan(&a.name, &a.stopped, &a.paused, &a.ran); err != nil {
			return err
		}
		all = append(all, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	ran := func(app string, yes bool) error {
		_, err := p.db.ExecContext(ctx, `UPDATE apps SET paused_ran = $1 WHERE name = $2`, yes, app)
		return err
	}
	var failed error
	for _, a := range all {
		running := there[a.name].State == "running"
		if a.stopped || a.paused {
			if a.stopped && !a.paused && a.ran { // a release starts it
				failed = errors.Join(failed, ran(a.name, false))
			}
			if !running {
				continue
			}
			if a.paused && !a.stopped && !a.ran { // before it is stopped, or it would be forgotten
				if err := ran(a.name, true); err != nil {
					failed = errors.Join(failed, err)
					continue
				}
			}
			p.log.Info("stopping an app that the operator has stopped, or whose author is paused", "app", a.name)
			failed = errors.Join(failed, pl.stop(ctx, a.name))
			continue
		}
		if !running {
			p.log.Info("starting an app whose author isn't paused any more", "app", a.name)
			err := pl.start(ctx, a.name)
			if refused := (*workerError)(nil); errors.As(err, &refused) {
				// Once is enough: the author sees that it doesn't run.
				p.log.Warn("an app didn't start after its author's pause", "app", a.name, "err", err)
			} else if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
		}
		failed = errors.Join(failed, ran(a.name, false))
	}
	return failed
}

func (p *Publisher) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ready", check.Ready(p.Ready))
	mux.HandleFunc("GET /metrics", func(rw http.ResponseWriter, r *http.Request) {
		var users, apps, unsent, oldest, live, failed int64
		err := p.db.QueryRowContext(r.Context(), `SELECT
			(SELECT count(*) FROM users WHERE removed IS NULL),
			(SELECT count(*) FROM apps WHERE deleted IS NULL),
			(SELECT count(*) FROM outbox WHERE sent IS NULL),
			(SELECT coalesce(unixepoch() - min(time), 0) FROM outbox WHERE sent IS NULL),
			(SELECT count(*) FROM audit WHERE event IN ('app.published', 'app.updated')),
			(SELECT count(*) FROM audit WHERE event = 'deploy.failed')`).Scan(&users, &apps, &unsent, &oldest, &live, &failed)
		var disk syscall.Statfs_t
		if err := errors.Join(err, syscall.Statfs(p.cfg.DataDir, &disk)); err != nil {
			p.log.Error("metrics", "err", err)
			http.Error(rw, "failed", http.StatusInternalServerError)
			return
		}
		type metric struct {
			name, kind, help string
			value            int64
		}
		all := []metric{
			{"users", "gauge", "People who have signed in.", users},
			{"apps", "gauge", "Apps that aren't deleted.", apps},
			{"notifications_unsent", "gauge", "Notifications ntfy hasn't accepted yet.", unsent},
			{"notifications_oldest_seconds", "gauge", "Age of the oldest unsent notification.", oldest},
			{"logs_dropped_total", "counter", "Log lines left out: an app or one of the VM's services wrote too many, or the collector refused them.", p.logsDropped.Load()},
			{"deployments_live_total", "counter", "Deployments that went live.", live},
			{"deployments_failed_total", "counter", "Deployments that failed.", failed},
			{"disk_free_bytes", "gauge", "Free space for uploads and sources.", int64(disk.Bavail) * disk.Bsize},
			{"disk_size_bytes", "gauge", "Size of that disk.", int64(disk.Blocks) * disk.Bsize},
		}
		// Only the leader knows these.
		if p.leading.Load() {
			all = append(all, metric{"leading", "gauge", "1 on the copy that does what must happen once.", 1})
			if up := p.workerUp.Load(); up >= 0 {
				all = append(all, metric{"worker_up", "gauge", "Whether the worker answered last time.", int64(up)})
			}
			all = append(all, metric{"access_copies_waiting", "gauge", "Apps for which a change of who can open them isn't in force yet.", p.accessWaiting.Load()})
			if n := p.accessDiffers.Load(); n >= 0 {
				all = append(all, metric{"access_differences", "gauge", "What the record and OpenFGA disagree on, and the operator has to decide: publisher admin access-compare.", n})
			}
			if n := p.secretsDiffer.Load(); n >= 0 {
				all = append(all, metric{"secrets_differing", "gauge", "Apps whose secrets on the worker weren't the ones in the database, before the last try to send them.", n})
			}
			if p.cfg.PeopleFromLogin {
				if age, err := p.sinceAnswer(r.Context()); err != nil {
					p.log.Error("metrics", "err", err)
				} else {
					all = append(all, metric{"login_answer_age_seconds", "gauge", "Time since the login last told about everyone with a role.", age},
						metric{"people_waiting", "gauge", "People who are gone from the login, and the operator has to say whether that is so, as they are many at once: publisher admin gone.", p.goneWaiting.Load()})
				}
			}
			if p.cfg.LogsURL != "" {
				all = append(all, metric{"logs_behind_seconds", "gauge", "Time since collecting logs last worked for every app, or since this copy leads. One that writes too much may still be behind.", time.Now().Unix() - p.logsAt.Load()})
			}
		}
		for _, m := range all {
			fmt.Fprintf(rw, "# HELP apps_publisher_%[1]s %[2]s\n# TYPE apps_publisher_%[1]s %[3]s\napps_publisher_%[1]s %[4]d\n", m.name, m.help, m.kind, m.value)
		}
		if err := p.writeAlarmMetrics(r.Context(), rw); err != nil {
			p.log.Error("metrics", "err", err)
		}
		p.access.WriteMetrics(rw, "apps_publisher_access")
	})
	return mux
}
