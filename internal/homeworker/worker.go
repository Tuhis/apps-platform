// Package homeworker builds and runs a creator's apps on a computer of their own
// (docs/20-home-apps.md). It takes the orders that the VM's worker takes, as far
// as they make sense there, and decides by itself how a container is confined. What
// the computer's owner wrote in their file (config.go) goes before any order.
package homeworker

import (
	"context"
	"crypto/hpke"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

// Settings say where things are. The tests have others.
type Settings struct {
	Dir      string // all that it keeps
	File     string // the owner's
	Socket   string // Docker's
	Builder  string // BuildKit's image
	Prepared string // images that builds can begin with. Made if it isn't there
	Cgroups  string
	Version  string
	Every    time.Duration // it looks after the apps and the rule
}

const (
	keepVersions = 3
	trashFor     = 14 * 24 * time.Hour
	startWithin  = 30 * time.Second
	maxUpload    = 50 << 20
	maxImage     = 1536 << 20
	maxLog       = 64 << 10
	maxSecret    = 32 << 10
	spare        = 2 << 30 // bytes that stay free on the disk
	maxApps      = 50      // the publisher allows fewer
)

type (
	m    = map[string]any
	list = []any
)

type Worker struct {
	set    Settings
	docker *docker.Client
	log    *slog.Logger
	fence  *fence
	memory int64  // the computer's, in bytes
	port   string // that apps listen on

	// The tests have others.
	limit func(ctx context.Context, memory int64, processors float64) error
	make  func(ctx context.Context, archive string, log io.Writer) (*Version, error)

	mu       sync.Mutex // guards what follows, and every App and Deployment
	config   *Config
	ended    []Allow // of apps that were deleted
	apps     map[string]*entry
	closed   error // why no app may run now
	fit      bool  // the computer can confine apps
	began    time.Time
	looked   time.Time   // at what apps use
	disk     string      // where Docker keeps images and the builds' cache. "" until it is known
	cache    int64       // that it uses, or -1
	stop     func(error) // ends the build that runs or is made ready
	building bool        // it runs

	builds sync.Mutex // one at a time
	tidied bool       // what an earlier process was building has ended
}

type entry struct {
	name   string
	op     sync.Mutex // held while the app's container or data is changed
	app    App
	deploy *Deployment
	use    use
	visits chan struct{}
	addr   string // of the running container, or ""
}

// App is what is kept about one, in a file beside its data.
type App struct {
	Name     string           `json:"name"`
	Current  int              `json:"current"` // the version that runs, 0 for none
	Last     int              `json:"last"`    // the highest version ever deployed
	Stopped  bool             `json:"stopped"`
	Crashed  bool             `json:"crashed,omitempty"` // stopped because it kept dying, or its data was too large
	Versions map[int]*Version `json:"versions"`
	Pending  *Pending         `json:"pending,omitempty"`
	Events   []Event          `json:"events,omitempty"` // limits that it hit, and its deaths
	Stale    bool             `json:"stale,omitempty"`  // it may have open what the rule no longer allows, so it has to start again
}

type Version struct {
	Image string    `json:"image"` // its ID: names are never trusted
	User  string    `json:"user"`  // that it runs as, never root
	Built time.Time `json:"built"`
	Size  int64     `json:"size"`
	Live  bool      `json:"live"` // it has run and answered
}

// Pending is set while the running version is being replaced. If it is there when
// nothing is replacing it, this program ended halfway. Then that is undone before
// anything else happens to the app.
type Pending struct {
	Version int  `json:"version"`
	Copied  bool `json:"copied"` // the copy of the data is complete
}

// Deployment is the latest attempt to put a version of an app in place.
type Deployment struct {
	Version int    `json:"version"`
	State   string `json:"state"` // queued, building, starting, live, failed
	Error   string `json:"error,omitempty"`
	Log     string `json:"log,omitempty"`
	Output  string `json:"output,omitempty"` // the app's, if it didn't start
	log     *safeTail
}

func (d *Deployment) done() bool { return d.State == "live" || d.State == "failed" }

// userError is one the caller can do something about.
type userError struct {
	status int
	text   string
}

func (e *userError) Error() string { return e.text }

func refuse(status int, format string, args ...any) error {
	return &userError{status, fmt.Sprintf(format, args...)}
}

var errNoApp = refuse(http.StatusNotFound, "no such app")
var errDeleted = errors.New("the app was deleted meanwhile")

func (w *Worker) path(parts ...string) string {
	return filepath.Join(append([]string{w.set.Dir}, parts...)...)
}
func (w *Worker) appDir(name string) string  { return w.path("apps", name) }
func (w *Worker) dataDir(name string) string { return w.path("apps", name, "data") }
func (w *Worker) copyDir(name string) string { return w.path("apps", name, "before") }

func containerName(app string) string { return "apps-home-" + app }
func imageName(app string, version int) string {
	return fmt.Sprintf("apps-home/%s:%d", app, version)
}

// New reads what is kept. It starts nothing yet.
func New(set Settings, log *slog.Logger) (*Worker, error) {
	w := &Worker{set: set, docker: docker.New(set.Socket, "v1.44"), log: log, apps: map[string]*entry{}, began: time.Now(),
		fence: &fence{file: filepath.Join(set.Dir, "rule.json"), run: nft, within: 30 * time.Second}, closed: errStarting, cache: -1, port: "8080"}
	w.limit, w.make = w.slice, w.build
	for _, d := range []string{"apps", "trash"} {
		if err := os.MkdirAll(w.path(d), 0o700); err != nil {
			return nil, err
		}
	}
	// Left by one that ended: half an upload, half a download.
	if err := errors.Join(os.RemoveAll(w.path("tmp")), os.MkdirAll(w.path("tmp"), 0o700)); err != nil {
		return nil, err
	}
	// A release brings them beside its program. One that was built by hand has none.
	if _, err := os.Stat(set.Prepared); err != nil {
		w.set.Prepared = w.path("prepared")
		if err := os.MkdirAll(w.set.Prepared, 0o755); err != nil {
			return nil, err
		}
	}
	var err error
	if w.memory, err = totalMemory(); err != nil {
		return nil, err
	}
	if w.config, err = ReadConfig(set.File); err != nil {
		return nil, err
	}
	if err := files.ReadJSON(w.path("ended.json"), &w.ended); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	all, err := filepath.Glob(w.path("apps", "*", "app.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		e := &entry{visits: make(chan struct{}, maxVisits)}
		if err := files.ReadJSON(f, &e.app); err != nil {
			return nil, err
		}
		if e.app.Name != filepath.Base(filepath.Dir(f)) || !appRE.MatchString(e.app.Name) {
			return nil, fmt.Errorf("%s has the wrong name %.80q", f, e.app.Name)
		}
		if e.app.Versions == nil {
			e.app.Versions = map[int]*Version{}
		}
		e.name = e.app.Name
		w.apps[e.name] = e
	}
	return w, nil
}

func totalMemory() (int64, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			n, err := strconv.ParseInt(f[1], 10, 64)
			return n << 10, err
		}
	}
	return 0, errors.New("/proc/meminfo doesn't tell how much memory there is")
}

func (w *Worker) entry(name string) (*entry, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if e := w.apps[name]; e != nil {
		return e, nil
	}
	return nil, errNoApp
}

func (w *Worker) get(e *entry) App {
	w.mu.Lock()
	defer w.mu.Unlock()
	return copied(e.app)
}

func copied(a App) App {
	versions := map[int]*Version{}
	for n, v := range a.Versions {
		c := *v
		versions[n] = &c
	}
	a.Versions = versions
	if a.Pending != nil {
		p := *a.Pending
		a.Pending = &p
	}
	a.Events = slices.Clone(a.Events)
	return a
}

func (w *Worker) update(e *entry, change func(*App)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.updateLocked(e, change)
}

func (w *Worker) updateLocked(e *entry, change func(*App)) error {
	next := copied(e.app)
	change(&next)
	if err := files.WriteJSON(filepath.Join(w.appDir(next.Name), "app.json"), &next); err != nil {
		return err
	}
	e.app = next
	return nil
}

func (w *Worker) all() []App {
	w.mu.Lock()
	defer w.mu.Unlock()
	apps := make([]App, 0, len(w.apps))
	for _, e := range w.apps {
		apps = append(apps, copied(e.app))
	}
	slices.SortFunc(apps, func(a, b App) int { return strings.Compare(a.Name, b.Name) })
	return apps
}

// busy says whether an update should wait, as it would cut something off.
func (w *Worker) busy() bool {
	if !w.builds.TryLock() {
		return true
	}
	w.builds.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.apps {
		if e.deploy != nil && !e.deploy.done() {
			return true
		}
	}
	return false
}

func (w *Worker) owners() *Config {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.config
}

// ensure makes an app that isn't there yet. Call it with w.mu held.
func (w *Worker) ensure(name string) (*entry, error) {
	if e := w.apps[name]; e != nil {
		return e, nil
	}
	if len(w.apps) >= maxApps {
		return nil, refuse(http.StatusInsufficientStorage, "no room for another app")
	}
	if err := os.MkdirAll(w.appDir(name), 0o700); err != nil {
		return nil, err
	}
	// Whatever user the app runs as must be able to write. Only root gets as far as
	// this directory from outside.
	if err := errors.Join(os.MkdirAll(w.dataDir(name), 0o777), os.Chmod(w.dataDir(name), 0o777)); err != nil {
		return nil, err
	}
	e := &entry{name: name, app: App{Name: name, Versions: map[int]*Version{}}, visits: make(chan struct{}, maxVisits)}
	if err := w.updateLocked(e, func(*App) {}); err != nil {
		return nil, err
	}
	w.apps[name] = e
	return e, nil
}

// Deploy accepts a version of an app and returns once its source is here. The rest
// happens in the background.
func (w *Worker) Deploy(ctx context.Context, name string, version int, source io.Reader) error {
	if !appRE.MatchString(name) {
		return refuse(http.StatusBadRequest, "bad app name")
	}
	var err error
	if w.builds.TryLock() {
		err = w.makeRoom(ctx)
		w.builds.Unlock()
	} else { // a build runs, which has the cache
		err = w.needRoom(ctx)
	}
	if err != nil {
		return err
	}
	w.mu.Lock()
	err = mayDeploy(w.apps[name], version)
	w.mu.Unlock()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(w.path("tmp"), name+"-*")
	if err != nil {
		return err
	}
	kept := false
	defer func() {
		f.Close()
		if !kept {
			os.Remove(f.Name())
		}
	}()
	n, err := io.Copy(f, io.LimitReader(source, maxUpload+1))
	if err != nil {
		return refuse(http.StatusBadRequest, "the upload broke off")
	}
	if n > maxUpload {
		return refuse(http.StatusRequestEntityTooLarge, "the source is larger than %d MB", maxUpload>>20)
	}
	e, d, err := w.accept(name, version)
	if err != nil {
		return err
	}
	kept = true
	go func() {
		defer os.Remove(f.Name())
		w.deploy(context.WithoutCancel(ctx), e, d, f.Name())
	}()
	return nil
}

func mayDeploy(e *entry, version int) error {
	switch {
	case e == nil:
		return nil
	case e.deploy != nil && !e.deploy.done():
		return refuse(http.StatusConflict, "version %d is still being deployed", e.deploy.Version)
	case version <= e.app.Last:
		return refuse(http.StatusConflict, "version %d is not newer than %d", version, e.app.Last)
	}
	return nil
}

func (w *Worker) accept(name string, version int) (*entry, *Deployment, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := mayDeploy(w.apps[name], version); err != nil {
		return nil, nil, err
	}
	e, err := w.ensure(name)
	if err != nil {
		return nil, nil, err
	}
	if err := w.updateLocked(e, func(a *App) { a.Last = version }); err != nil {
		return nil, nil, err
	}
	e.deploy = &Deployment{Version: version, State: "queued", log: &safeTail{Tail: docker.Tail{Max: maxLog}}}
	return e, e.deploy, nil
}

func (w *Worker) setState(d *Deployment, state string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d.State = state
}

func (w *Worker) deploy(ctx context.Context, e *entry, d *Deployment, archive string) {
	began := time.Now()
	output, err := w.buildAndSwitch(ctx, e, d, archive)
	w.mu.Lock()
	d.State, d.Output = "live", output
	if err != nil {
		d.State, d.Error = "failed", err.Error()
	}
	w.mu.Unlock()
	w.log.Info("deploy finished", "app", e.name, "version", d.Version, "err", err, "took", time.Since(began).Round(time.Second))
}

func (w *Worker) buildAndSwitch(ctx context.Context, e *entry, d *Deployment, archive string) (output string, err error) {
	name := e.name
	tag := imageName(name, d.Version)
	v, err := func() (*Version, error) {
		w.builds.Lock()
		defer w.builds.Unlock()
		if now, err := w.entry(name); err != nil || now != e {
			return nil, errNoApp // while it waited
		}
		w.setState(d, "building")
		if err := w.makeRoom(ctx); err != nil { // the builds that it waited for have used some
			return nil, err
		}
		v, err := w.make(ctx, archive, d.log)
		if err == nil {
			// From here on it is only removed by this name: another app may have the
			// very same image.
			if err = w.docker.Tag(ctx, v.Image, "apps-home/"+name, strconv.Itoa(d.Version)); err != nil {
				w.dropNameless(ctx, v.Image)
			}
		}
		return v, err
	}()
	if errors.Is(err, errNoApp) {
		return "", errDeleted
	} else if err != nil {
		return "", err
	}
	registered := false
	err = w.locked(ctx, name, func(now *entry, _ App) error {
		if now != e {
			return errNoApp
		}
		w.setState(d, "starting")
		if err := w.update(e, func(a *App) { a.Versions[d.Version] = v }); err != nil {
			return err
		}
		registered = true
		if output, err = w.switchTo(ctx, e, d.Version); err != nil {
			w.forget(ctx, e, d.Version)
			return err
		}
		a := w.get(e)
		for _, n := range outdated(&a) {
			w.forget(ctx, e, n)
		}
		return nil
	})
	if err != nil && !registered {
		if err := w.docker.RemoveImage(ctx, tag); err != nil {
			w.log.Warn("removing an image", "image", tag, "err", err)
		}
	}
	if errors.Is(err, errNoApp) {
		return "", errDeleted
	}
	return output, err
}

// outdated are all but the newest few, and the one that runs.
func outdated(a *App) (drop []int) {
	var all []int
	for n := range a.Versions {
		all = append(all, n)
	}
	slices.Sort(all)
	for _, n := range all[:max(0, len(all)-keepVersions)] {
		if n != a.Current {
			drop = append(drop, n)
		}
	}
	return drop
}

// switchTo replaces the running version. If the new one doesn't answer, the old one
// and its data come back, and the new one's output is returned.
func (w *Worker) switchTo(ctx context.Context, e *entry, version int) (output string, err error) {
	name := e.name
	// Without its secrets the new one can't start, nor the old one again.
	secrets, err := w.secrets(name)
	if err != nil {
		return "", err
	}
	if err := w.update(e, func(a *App) { a.Pending = &Pending{Version: version} }); err != nil {
		return "", err
	}
	err = func() error {
		// Two versions must not write one database at once, so the old one goes first.
		if err := w.halt(ctx, e); err != nil {
			return err
		}
		if err := w.copyData(ctx, name); err != nil {
			return err
		}
		if err := w.update(e, func(a *App) { a.Pending.Copied = true }); err != nil {
			return err
		}
		if err := w.start(ctx, e, version, secrets); err != nil {
			return err
		}
		return w.waitReady(ctx, e)
	}()
	if err == nil {
		err = w.update(e, func(a *App) {
			a.Current, a.Stopped, a.Crashed, a.Pending = version, false, false, nil
			a.Versions[version].Live = true
		})
	}
	if err == nil {
		w.forgive(e)
		if err := os.RemoveAll(w.copyDir(name)); err != nil {
			w.log.Warn("removing a copy", "app", name, "err", err)
		}
		return "", nil
	}
	output, _ = w.docker.Logs(ctx, containerName(name), 100, maxLog)
	if undoErr := w.undo(ctx, e); undoErr != nil {
		return output, errors.Join(err, fmt.Errorf("going back to the old version: %w", undoErr))
	}
	if a := w.get(e); a.Current != 0 && !a.Stopped {
		if startErr := w.start(ctx, e, a.Current, secrets); startErr != nil {
			return output, errors.Join(err, fmt.Errorf("starting the old version again: %w", startErr))
		}
		w.waitReady(ctx, e) // only to hold the app's lock until it serves again
	}
	return output, err
}

// undo removes a new version that didn't make it, and what it did to the data.
func (w *Worker) undo(ctx context.Context, e *entry) error {
	a := w.get(e)
	if a.Pending == nil {
		return nil
	}
	// Without the copy the new version never started.
	if a.Pending.Copied {
		if err := w.halt(ctx, e); err != nil {
			return err
		}
		if err := w.restoreData(ctx, a.Name); err != nil {
			return err
		}
	}
	if err := w.update(e, func(a *App) { a.Pending = nil }); err != nil {
		return err
	}
	return os.RemoveAll(w.copyDir(a.Name))
}

// copyData keeps the data as it is before a new version gets it. The app must not
// be running: cp can be led astray by a tree that changes.
func (w *Worker) copyData(ctx context.Context, name string) error {
	size, _, err := measure(w.dataDir(name), 1<<62, 1<<62)
	if err != nil {
		return err
	}
	if free, err := freeOn(w.set.Dir); err != nil {
		return err
	} else if free < size+spare/2 {
		return refuse(http.StatusInsufficientStorage, "the computer has no room for a copy of the app's data")
	}
	if err := os.RemoveAll(w.copyDir(name)); err != nil {
		return err
	}
	return clone(ctx, w.dataDir(name), w.copyDir(name))
}

// restoreData can be repeated until it succeeds: the copy stays.
func (w *Worker) restoreData(ctx context.Context, name string) error {
	if _, err := os.Stat(w.copyDir(name)); err != nil {
		return err // before anything is removed
	}
	data := w.dataDir(name)
	entries, err := os.ReadDir(data)
	if err != nil {
		return err
	}
	for _, x := range entries {
		if err := os.RemoveAll(filepath.Join(data, x.Name())); err != nil {
			return err
		}
	}
	return clone(ctx, w.copyDir(name), data)
}

// clone takes no time or space where the disk can share what is the same.
func clone(ctx context.Context, from, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "cp", "-a", "--reflink=auto", from+"/.", to).CombinedOutput(); err != nil {
		return fmt.Errorf("copying the data: %w: %.300s", err, out)
	}
	return nil
}

func (w *Worker) forget(ctx context.Context, e *entry, version int) {
	a := w.get(e)
	if a.Pending != nil && a.Pending.Version == version {
		return
	}
	if err := w.update(e, func(a *App) { delete(a.Versions, version) }); err != nil {
		w.log.Error("forgetting a version", "app", a.Name, "version", version, "err", err)
		return
	}
	if err := w.docker.RemoveImage(ctx, imageName(a.Name, version)); err != nil {
		w.log.Warn("removing an image", "app", a.Name, "version", version, "err", err)
	}
}

// locked runs change while nothing else touches the app, and only once nothing that
// was interrupted is left.
func (w *Worker) locked(ctx context.Context, name string, change func(e *entry, a App) error) error {
	return w.lockedAsItIs(name, func(e *entry, a App) error {
		if a.Pending != nil {
			if err := w.undo(ctx, e); err != nil {
				return fmt.Errorf("undoing an interrupted deploy: %w", err)
			}
		}
		return change(e, w.get(e))
	})
}

func (w *Worker) lockedAsItIs(name string, change func(e *entry, a App) error) error {
	e, err := w.entry(name)
	if err != nil {
		return err
	}
	e.op.Lock()
	defer e.op.Unlock()
	if now, err := w.entry(name); err != nil || now != e {
		return errNoApp
	}
	return change(e, w.get(e))
}

// Rollback runs an earlier version on the data as it is now.
func (w *Worker) Rollback(ctx context.Context, name string, version int) (output string, err error) {
	err = w.locked(ctx, name, func(e *entry, a App) error {
		if a.Versions[version] == nil {
			return refuse(http.StatusNotFound, "version %d is no longer here", version)
		}
		if a.Current == version && !a.Stopped {
			return nil
		}
		output, err = w.switchTo(ctx, e, version)
		return err
	})
	return output, err
}

func (w *Worker) Stop(ctx context.Context, name string) error {
	return w.lockedAsItIs(name, func(e *entry, _ App) error {
		if err := w.update(e, func(a *App) { a.Stopped, a.Crashed = true, false }); err != nil {
			return err
		}
		return w.halt(ctx, e)
	})
}

func (w *Worker) Start(ctx context.Context, name string) error {
	return w.locked(ctx, name, func(e *entry, a App) error {
		if a.Current == 0 {
			return refuse(http.StatusConflict, "the app has no version that works")
		}
		secrets, err := w.secrets(name)
		if err != nil {
			return err
		}
		if err := w.start(ctx, e, a.Current, secrets); err != nil {
			return err
		}
		if err := w.update(e, func(a *App) { a.Stopped, a.Crashed = false, false }); err != nil {
			return err
		}
		w.forgive(e)
		return w.waitReady(ctx, e)
	})
}

// Delete stops an app, removes its secrets and keeps its data for two weeks.
func (w *Worker) Delete(ctx context.Context, name string) error {
	return w.lockedAsItIs(name, func(e *entry, a App) error {
		if err := w.halt(ctx, e); err != nil {
			return err
		}
		if err := w.docker.RemoveNetwork(ctx, containerName(name)); err != nil {
			return err
		}
		// Before the app is gone: a later app of this name must not get them.
		if err := w.endExceptions(ctx, name); err != nil {
			return err
		}
		trash := w.path("trash", fmt.Sprintf("%s-%d", name, time.Now().UnixNano()))
		if err := os.Rename(w.appDir(name), trash); err != nil {
			return err
		}
		w.mu.Lock()
		delete(w.apps, name)
		w.mu.Unlock()
		for _, f := range []string{"sealed.json", "before", "last.log"} {
			if err := os.RemoveAll(filepath.Join(trash, f)); err != nil {
				w.log.Error("removing what a deleted app had", "app", name, "err", err)
			}
		}
		for n := range a.Versions {
			if err := w.docker.RemoveImage(ctx, imageName(name, n)); err != nil {
				w.log.Warn("removing an image", "app", name, "version", n, "err", err)
			}
		}
		return nil
	})
}

func (w *Worker) emptyTrash() {
	entries, err := os.ReadDir(w.path("trash"))
	if err != nil {
		w.log.Error("reading the trash", "err", err)
	}
	for _, x := range entries {
		i := strings.LastIndex(x.Name(), "-")
		at, err := strconv.ParseInt(x.Name()[i+1:], 10, 64)
		if err != nil || time.Since(time.Unix(0, at)) < trashFor {
			// Secrets go at once. If that failed, now.
			os.Remove(w.path("trash", x.Name(), "sealed.json"))
			continue
		}
		if err := os.RemoveAll(w.path("trash", x.Name())); err != nil {
			w.log.Error("emptying the trash", "err", err)
		}
	}
}

// Export writes the app's data as a tar.
func (w *Worker) Export(ctx context.Context, name string, begin func() io.Writer) error {
	tmp, err := os.MkdirTemp(w.path("tmp"), name+"-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	err = w.locked(ctx, name, func(e *entry, a App) error {
		size, _, err := measure(w.dataDir(name), 1<<62, 1<<62)
		if err != nil {
			return err
		}
		if free, err := freeOn(w.set.Dir); err != nil {
			return err
		} else if free < size+spare/2 {
			return refuse(http.StatusInsufficientStorage, "the computer has no room for a copy of the app's data")
		}
		// Frozen while it is copied, so that the copy is of one moment.
		c, err := w.docker.Inspect(ctx, containerName(name))
		if err != nil && !docker.IsStatus(err, http.StatusNotFound) {
			return err
		}
		if err == nil && c.State.Running {
			path, ctx := "/containers/"+containerName(name), context.WithoutCancel(ctx)
			if err := w.docker.Call(ctx, "POST", path+"/pause", nil, nil); err != nil {
				return err
			}
			defer func() {
				if err := w.docker.Call(ctx, "POST", path+"/unpause", nil, nil); err != nil {
					w.log.Error("unpausing", "app", name, "err", err)
				}
			}()
		}
		return clone(ctx, w.dataDir(name), tmp)
	})
	if err != nil {
		return err
	}
	// A file can claim any size without using it.
	size, err := files.WriteTar(nil, tmp)
	if err != nil {
		return err
	}
	if most := w.owners().AppDataMB; most > 0 && size > 4*most<<20 {
		return refuse(http.StatusConflict, "the files add up to more than %d MB, holes included", 4*most)
	}
	_, err = files.WriteTar(begin(), tmp)
	return err
}

func (w *Worker) sealedFile(app string) string { return filepath.Join(w.appDir(app), "sealed.json") }

func (w *Worker) keys() (map[string]hpke.PrivateKey, error) { return sealed.Keys(w.path("keys")) }

// set is nil for an app that never got one.
func (w *Worker) sealedSet(app string) (*sealed.Set, error) {
	s := &sealed.Set{}
	if err := files.ReadJSON(w.sealedFile(app), s); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return s, nil
}

func (w *Worker) open(app string, s *sealed.Set) (map[string]string, error) {
	keys, err := w.keys()
	if id := s.Missing(keys); id != "" {
		w.log.Error("a key for secrets is missing", "key", id, "err", err)
		return nil, refuse(http.StatusPreconditionFailed, "this computer has no key %.40q to open the app's secrets with", id)
	}
	values, err := s.Open(app, keys)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%v", err)
	}
	return values, nil
}

func (w *Worker) secrets(app string) (map[string]string, error) {
	s, err := w.sealedSet(app)
	if err != nil || s == nil {
		return nil, err
	}
	return w.open(app, s)
}

// SetSecrets replaces all secrets of an app, which may be one that isn't deployed
// yet. problem says why the app didn't start with them: they are kept all the same.
func (w *Worker) SetSecrets(ctx context.Context, name string, set *sealed.Set) (problem, err error) {
	if !appRE.MatchString(name) {
		return nil, refuse(http.StatusBadRequest, "bad app name")
	}
	if set.Revision < 1 || set.Secrets == nil || len(set.Secrets) > sealed.Max {
		return nil, refuse(http.StatusBadRequest, "not a set of at most %d sealed secrets", sealed.Max)
	}
	for key := range set.Secrets {
		if sealed.BadName(key) {
			return nil, refuse(http.StatusBadRequest, "bad secret name: capital letters, digits and _, and not PORT")
		}
	}
	values, err := w.open(name, set)
	if err != nil {
		return nil, err
	}
	for key, value := range values {
		if !goodValue(value) {
			return nil, refuse(http.StatusBadRequest, "bad value of %s: at most %d bytes of UTF-8, without NUL", key, maxSecret)
		}
	}
	w.mu.Lock()
	_, err = w.ensure(name)
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	err = w.locked(ctx, name, func(e *entry, a App) error {
		old, err := w.sealedSet(name)
		if err != nil { // it is only a copy
			w.log.Warn("the copy of an app's secrets is damaged and gets replaced", "app", name, "err", err)
		}
		if old != nil && (set.Revision < old.Revision || set.Revision == old.Revision && !set.Equal(old)) {
			return refuse(http.StatusConflict, "revision %d of the secrets is not newer than %d", set.Revision, old.Revision)
		}
		if old == nil || !set.Equal(old) {
			if err := files.WriteJSON(w.sealedFile(name), set); err != nil {
				return err
			}
		}
		if a.Current == 0 || a.Stopped {
			return nil
		}
		if c, err := w.docker.Inspect(ctx, containerName(name)); err == nil && c.State.Running && c.Config.Labels[labelSecrets] == set.Digest() {
			return nil // it runs with these
		}
		if problem = w.start(ctx, e, a.Current, values); problem == nil {
			problem = w.waitReady(ctx, e)
		}
		return nil
	})
	return problem, err
}

// Seal gives the publisher what is sealed here, if it lost its own. Nothing here
// was ever not sealed, or for another key.
func (w *Worker) Seal(name, id string) (set *sealed.Set, err error) {
	err = w.lockedAsItIs(name, func(*entry, App) error {
		if set, err = w.sealedSet(name); err != nil {
			return err
		}
		if set == nil {
			set = &sealed.Set{Secrets: map[string]sealed.Secret{}}
		}
		for _, s := range set.Secrets {
			if s.Key != id {
				return refuse(http.StatusPreconditionFailed, "this computer has no key %.40q", id)
			}
		}
		return nil
	})
	return set, err
}

// goodValue is one that the environment can hold.
func goodValue(s string) bool {
	return len(s) <= maxSecret && !strings.ContainsRune(s, 0) && utf8.ValidString(s)
}

type safeTail struct {
	mu sync.Mutex
	docker.Tail
}

func (t *safeTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Tail.Write(p)
}

func (t *safeTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Tail.String()
}
