// Package worker builds and runs friends' apps on the VM. It does what the
// publisher asks, after checking it again, and decides by itself how a
// container is confined.
package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

// For Docker's API and our own answers.
type (
	m    = map[string]any
	list = []any
)

type Worker struct {
	cfg    *Config
	docker *docker.Client
	log    *slog.Logger
	memory int64 // the VM's

	mu         sync.Mutex // guards what follows, and every App and Deployment
	apps       map[string]*entry
	counters   map[string]int
	owners     map[int]OwnerLimits // as told, 0 for a default
	looked     time.Time           // when use was last read
	oomSeen    map[string]int64    // by person's group
	used       map[int]int64       // disk space by project, then
	trash      map[string]int64    // and of deleted apps by person's group
	applied    map[string]bool     // slices that this worker has set up
	buildKills int64               // by the kernel, before the build that runs
	buildFull  bool                // the build that runs was ended for memory
	waiting    int                 // deployments that wait for their turn to build
	stopReady  func()              // ends Prepare's work, if it is at it

	routeMu sync.Mutex
	builds  sync.Mutex // one at a time. Use takeTurn for a deployment's

	refused refused
}

type entry struct {
	op     sync.Mutex // held while the app's container or data is changed
	stale  bool       // it may run with old secrets. Guarded by op
	app    App
	deploy *Deployment
	use    watched
}

// Deployment is the latest attempt to put a version of an app in place.
type Deployment struct {
	Version int    `json:"version"`
	State   string `json:"state"` // queued, building, starting, live, failed
	Error   string `json:"error,omitempty"`
	Log     string `json:"log,omitempty"`    // the build's output
	Output  string `json:"output,omitempty"` // the app's, if it didn't start
	asked   Asked
	log     *lockedTail

	// The last two are zero if it didn't get that far.
	accepted, began, built time.Time
}

// Asked is what the publisher says about an app, from its own record.
type Asked struct {
	Limits      Limits      `json:"limits"`
	Owner       int         `json:"owner"` // 0: it doesn't say
	OwnerLimits OwnerLimits `json:"owner_limits"`
}

func (w *Worker) check(a Asked) error {
	if a.Owner < 0 {
		return refuse(http.StatusBadRequest, "bad owner")
	}
	if err := a.Limits.orDefault(w.cfg.DefaultLimits).within(w.cfg.MaxLimits); err != nil {
		return refuse(http.StatusBadRequest, "%v", err)
	}
	if err := a.OwnerLimits.orDefault(w.cfg.DefaultOwner).within(w.cfg.MaxOwner); err != nil {
		return refuse(http.StatusBadRequest, "%v", err)
	}
	return nil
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

func New(ctx context.Context, cfg *Config, log *slog.Logger) (*Worker, error) {
	w := &Worker{cfg: cfg, docker: docker.New(cfg.DockerSocket, "v1.51"), log: log, apps: map[string]*entry{}, counters: map[string]int{}, owners: map[int]OwnerLimits{}, applied: map[string]bool{}}
	var err error
	if w.memory, err = totalMemory(); err != nil {
		return nil, err
	}
	for _, dir := range []string{"apps", "trash", "tmp"} {
		if err := os.MkdirAll(filepath.Join(cfg.AppData, dir), 0o700); err != nil {
			return nil, err
		}
	}
	// Left by a worker that died: half an upload, half a build, half a download.
	for _, dir := range []string{filepath.Join(cfg.Scratch, "uploads"), filepath.Join(cfg.AppData, "tmp")} {
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := w.cleanBuild(ctx); err != nil {
		return nil, err
	}
	half, err := filepath.Glob(filepath.Join(cfg.AppData, "apps", "*", ".tmp-*")) // of writeFile
	for _, f := range half {
		err = errors.Join(err, os.Remove(f))
	}
	if err != nil {
		return nil, err
	}
	apps, err := w.loadApps()
	if err != nil {
		return nil, err
	}
	for name, a := range apps {
		if a.Versions == nil {
			a.Versions = map[int]*Version{}
		}
		e := &entry{app: *a, stale: true} // until recoverSecrets has looked
		if err := files.ReadJSON(w.historyFile(name), &e.use.history); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Warn("an app's events are lost", "app", name, "err", err)
			e.use.history = history{}
		}
		w.apps[name] = e
	}
	if err := files.ReadJSON(w.ownersFile(), &w.owners); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return w, nil
}

// Recover brings the containers in line with the stored state. One app's
// trouble doesn't keep the others down.
func (w *Worker) Recover(ctx context.Context) {
	if err := w.divide(ctx); err != nil {
		w.log.Error("dividing the VM's memory", "err", err)
	}
	if err := w.route(ctx); err != nil {
		w.log.Error("routing", "err", err)
	}
	for _, a := range w.appStates() {
		if err := w.recoverApp(ctx, a.Name); err != nil {
			w.log.Error("recovering", "app", a.Name, "err", err)
		}
	}
	if err := w.sweepImages(ctx); err != nil {
		w.log.Error("removing old images", "err", err)
	}
	w.emptyTrash()
}

func (w *Worker) recoverApp(ctx context.Context, name string) error {
	e, err := w.entry(name)
	if err != nil {
		return err
	}
	e.op.Lock()
	defer e.op.Unlock()
	if err := w.settle(ctx, e); err != nil {
		return err
	}
	// What the disks forget, or an older worker never wrote down.
	a := w.get(e)
	for n, v := range a.Versions {
		if v.Size == 0 {
			w.measure(ctx, e, n)
		}
	}
	if err := w.countCopies(ctx, &a); err != nil {
		w.log.Warn("counting copies", "app", name, "err", err)
	}
	err = w.applyQuota(ctx, &a, a.limits(w.cfg.DefaultLimits)) // the defaults may be new
	return errors.Join(err, w.recoverSecrets(ctx, e))
}

// measure notes how large the image of a version is.
func (w *Worker) measure(ctx context.Context, e *entry, version int) {
	a := w.get(e)
	i, err := w.docker.Image(ctx, a.Versions[version].Image)
	if err == nil {
		err = w.update(e, func(a *App) {
			v := *a.Versions[version]
			v.Size = i.Size
			a.Versions[version] = &v
		})
	}
	if err != nil {
		w.log.Warn("measuring an image", "app", a.Name, "version", version, "err", err)
	}
}

// settle finishes what was interrupted and makes the container what the state
// says. Call it with the app's lock held.
func (w *Worker) settle(ctx context.Context, e *entry) error {
	a := w.get(e)
	name := a.Name
	if a.Pending != nil {
		w.log.Warn("undoing an interrupted deploy", "app", name, "version", a.Pending.Version)
		if err := w.undo(ctx, e, a.Pending); err != nil {
			return err
		}
	}
	for n, v := range a.Versions {
		if !v.Live { // it was being deployed
			w.forget(ctx, e, n)
		}
	}
	if a.Stopped || a.Current == 0 {
		return w.docker.Remove(ctx, containerName(name))
	}
	c, err := w.docker.Inspect(ctx, containerName(name))
	switch {
	case err == nil && c.Config.Labels["apps.runtime"] != w.cfg.RuntimeVersion:
		// An update is for the apps that run already too.
		secrets, err := w.secretValues(name)
		if err != nil {
			return err // it runs on as it is
		}
		w.log.Info("starting on the current runtime", "app", name)
		if err := w.docker.Stop(ctx, containerName(name)); err != nil {
			w.log.Warn("stopping an app for the current runtime", "app", name, "err", err)
		}
		return w.startWith(ctx, a, a.Current, secrets)
	case err == nil && c.State.Paused: // the worker died while copying its data
		return w.docker.Call(ctx, "POST", "/containers/"+containerName(name)+"/unpause", nil, nil)
	case err == nil && c.State.Running && c.Config.Labels["apps.version"] == strconv.Itoa(a.Current):
		// Once its owner is known, a container from before that moves, which
		// takes a restart. Not earlier, or it would take two.
		if a.Owner != 0 && c.HostConfig.CgroupParent != a.slice() {
			secrets, err := w.secretValues(name)
			if err != nil {
				return err // it runs on where it is
			}
			w.log.Info("moving an app to its owner's group", "app", name, "owner", a.Owner)
			if err := w.docker.Stop(ctx, containerName(name)); err != nil {
				return err
			}
			return w.startWith(ctx, a, a.Current, secrets)
		}
		return w.enforce(ctx, &a, c)
	case err != nil && !docker.IsStatus(err, 404):
		return err
	}
	return w.start(ctx, w.get(e), a.Current)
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
	return copyApp(e.app)
}

func (w *Worker) update(e *entry, change func(*App)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	next := copyApp(e.app)
	change(&next)
	if err := w.save(&next); err != nil {
		return err
	}
	e.app = next
	return nil
}

func copyApp(a App) App {
	versions := map[int]*Version{}
	for n, v := range a.Versions {
		versions[n] = v
	}
	a.Versions = versions
	if a.Pending != nil {
		p := *a.Pending
		a.Pending = &p
	}
	if a.Set != nil {
		s := *a.Set
		a.Set = &s
	}
	return a
}

func (w *Worker) appStates() []App {
	w.mu.Lock()
	defer w.mu.Unlock()
	apps := make([]App, 0, len(w.apps))
	for _, e := range w.apps {
		apps = append(apps, copyApp(e.app))
	}
	return apps
}

// Deploy accepts version of an app and returns once its source is stored. The
// rest happens in the background; ask for it with Deployment.
func (w *Worker) Deploy(ctx context.Context, name string, version int, asked Asked, source io.Reader) error {
	if !appRE.MatchString(name) {
		return refuse(http.StatusBadRequest, "bad app name")
	}
	if version < 1 {
		return refuse(http.StatusBadRequest, "bad version")
	}
	if err := w.check(asked); err != nil {
		return err
	}
	if err := w.needRoom(); err != nil {
		return err
	}
	if err := w.roomForPerson(ctx, name, asked, 0); err != nil {
		return err
	}
	// Again in accept. This one spares the upload.
	w.mu.Lock()
	err := w.mayDeploy(w.apps[name], version)
	w.mu.Unlock()
	if err != nil {
		return err
	}

	f, err := os.CreateTemp(filepath.Join(w.cfg.Scratch, "uploads"), name+"-*")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		f.Close()
		if !keep {
			os.Remove(f.Name())
		}
	}()
	n, err := io.Copy(f, io.LimitReader(source, w.cfg.MaxUpload+1))
	if err != nil {
		return refuse(http.StatusBadRequest, "the upload broke off")
	}
	if n > w.cfg.MaxUpload {
		return refuse(http.StatusRequestEntityTooLarge, "the source is larger than %d MB", w.cfg.MaxUpload>>20)
	}
	if err := f.Close(); err != nil {
		return err
	}

	e, d, err := w.accept(ctx, name, version, asked)
	if err != nil {
		return err
	}
	keep = true
	go func() {
		defer os.Remove(f.Name())
		w.deploy(context.WithoutCancel(ctx), e, d, f.Name())
	}()
	return nil
}

func (w *Worker) mayDeploy(e *entry, version int) error {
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

// accept registers the deployment, and the app if it is new.
func (w *Worker) accept(ctx context.Context, name string, version int, asked Asked) (*entry, *Deployment, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := &Deployment{Version: version, State: "queued", accepted: time.Now(), asked: asked, log: &lockedTail{Tail: docker.Tail{Max: int(w.cfg.MaxLog)}}}
	e := w.apps[name]
	if err := w.mayDeploy(e, version); err != nil {
		return nil, nil, err
	}
	if e == nil {
		var err error
		if e, err = w.newEntry(ctx, name, asked); err != nil {
			return nil, nil, err
		}
	}
	if err := w.setOwner(asked); err != nil {
		return nil, nil, err
	}
	next := copyApp(e.app)
	if next.Last == 0 && asked.Owner != 0 { // its secrets came first, without saying whose it is
		next.Owner = asked.Owner
	}
	next.Last = version
	if err := w.save(&next); err != nil {
		return nil, nil, err
	}
	e.app, e.deploy = next, d
	w.apps[name] = e
	return e, d, nil
}

// newEntry makes a new app's directories. The caller saves and registers it.
func (w *Worker) newEntry(ctx context.Context, name string, asked Asked) (*entry, error) {
	if err := w.roomForOne(); err != nil {
		return nil, err
	}
	port, err := w.freePort()
	if err != nil {
		return nil, err
	}
	project, err := w.nextProject()
	if err != nil {
		return nil, err
	}
	e := &entry{app: App{Name: name, Port: port, Project: project, Owner: asked.Owner, Versions: map[int]*Version{}}}
	return e, w.create(ctx, &e.app, asked.Limits.orDefault(w.cfg.DefaultLimits))
}

func (w *Worker) freePort() (int, error) {
	used := map[int]bool{}
	for _, e := range w.apps {
		used[e.app.Port] = true
	}
	for p := w.cfg.FirstPort; p <= w.cfg.LastPort; p++ {
		if !used[p] {
			return p, nil
		}
	}
	return 0, refuse(http.StatusInsufficientStorage, "no room for another app")
}

func (w *Worker) deploy(ctx context.Context, e *entry, d *Deployment, archive string) {
	name := w.get(e).Name
	log := w.log.With("app", name, "version", d.Version)
	err := w.buildAndSwitch(ctx, e, d, archive)
	took := w.countBuild(e, d, err == nil)
	w.mu.Lock()
	d.State = "live"
	if err != nil {
		d.State, d.Error = "failed", err.Error()
	}
	w.counters[d.State]++
	w.mu.Unlock()
	log.Info("deploy finished", "state", d.State, "err", err, "wait", took.Wait, "build", took.Build, "start", took.Start)
}

// countBuild keeps how long a deployment took that has just ended.
func (w *Worker) countBuild(e *entry, d *Deployment, live bool) (took Took) {
	if d.began.IsZero() {
		return took // refused before
	}
	seconds := func(from, to time.Time) float64 { return math.Round(to.Sub(from).Seconds()*10) / 10 }
	now := time.Now()
	took.Wait = seconds(d.accepted, d.began)
	if d.built.IsZero() {
		took.Build = seconds(d.began, now)
	} else {
		took.Build, took.Start = seconds(d.began, d.built), seconds(d.built, now)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.apps[e.app.Name] != e {
		return took // deleted meanwhile, and there may be a new one of that name
	}
	next := copyApp(e.app)
	if d.built.IsZero() {
		next.Builds.Failed++
	} else {
		next.Builds.Good++
		next.Builds.Seconds += took.Build
	}
	if live {
		next.Builds.Last = &took
	}
	if err := w.save(&next); err != nil {
		w.log.Warn("keeping how long a build took", "app", next.Name, "err", err)
		return took
	}
	e.app = next
	return took
}

func (w *Worker) buildAndSwitch(ctx context.Context, e *entry, d *Deployment, archive string) error {
	name := w.get(e).Name
	image := imageName(name, d.Version)
	id, err := func() (string, error) {
		w.takeTurn()
		defer w.builds.Unlock()
		w.setState(d, "building")
		// Again: the builds that it waited for have used some.
		if err := w.needRoom(); err != nil {
			return "", err
		}
		d.began = time.Now()
		id, err := w.build(ctx, archive, d.log)
		if err == nil {
			d.built = time.Now()
			// From here on it is only removed by this name: another app may
			// have the very same image.
			err = w.docker.Tag(ctx, id, "apps/"+name, strconv.Itoa(d.Version))
		}
		if err != nil {
			if err := w.docker.PruneNameless(ctx); err != nil {
				w.log.Warn("removing a failed image", "app", name, "err", err)
			}
		}
		return id, err
	}()
	if err != nil {
		return err
	}

	if i, err := w.docker.Image(ctx, id); err != nil {
		return err
	} else if err := w.roomForPerson(ctx, name, w.askedNow(d), max(1, i.Size)); err != nil {
		if err := w.docker.RemoveImage(ctx, image); err != nil {
			w.log.Warn("removing an image", "app", name, "version", d.Version, "err", err)
		}
		return err
	}

	registered := false
	err = w.locked(ctx, name, func(current *entry, a App) error {
		if current != e {
			return errNoApp
		}
		w.setState(d, "starting")
		if err := w.update(e, func(a *App) { // it holds w.mu, which guards d.asked
			set := d.asked.Limits
			a.Versions[d.Version] = &Version{Image: id, Built: time.Now().UTC(), Limits: set.orDefault(w.cfg.DefaultLimits), Set: &set}
			if d.asked.Owner != 0 {
				a.Owner = d.asked.Owner
			}
		}); err != nil {
			return err
		}
		registered = true
		w.measure(ctx, e, d.Version)
		if a.Owner != w.get(e).Owner {
			defer w.dropSlice(ctx, &a)
		}
		output, err := w.switchTo(ctx, e, d.Version)
		if err != nil {
			w.mu.Lock()
			d.Output = output
			w.mu.Unlock()
			w.forget(ctx, e, d.Version)
			return err
		}
		w.prune(ctx, e)
		return nil
	})
	if err != nil && !registered {
		if err := w.docker.RemoveImage(ctx, image); err != nil {
			w.log.Warn("removing an image", "app", name, "version", d.Version, "err", err)
		}
	}
	if errors.Is(err, errNoApp) {
		return errors.New("the app was deleted meanwhile")
	}
	return err
}

func (w *Worker) askedNow(d *Deployment) Asked {
	w.mu.Lock()
	defer w.mu.Unlock()
	return d.asked
}

func (w *Worker) setState(d *Deployment, state string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d.State = state
}

// switchTo replaces the running version. If the new one doesn't answer, the old
// one and its data are put back, and the new one's output is returned.
func (w *Worker) switchTo(ctx context.Context, e *entry, version int) (output string, err error) {
	name := w.get(e).Name
	// Without its secrets the new version can't start, and the old one couldn't
	// either once it is stopped.
	secrets, err := w.secretValues(name)
	if err != nil {
		return "", err
	}
	if err := w.update(e, func(a *App) { a.Pending = &Pending{Version: version} }); err != nil {
		return "", err
	}
	err = func() error {
		// Two versions must not write one database at once, so the old one
		// goes first. That costs a few seconds of downtime.
		if err := w.docker.Stop(ctx, containerName(name)); err != nil {
			return err
		}
		if err := w.docker.Remove(ctx, containerName(name)); err != nil {
			return err
		}
		a := w.get(e)
		if err := w.snapshot(ctx, &a, version); err != nil {
			return err
		}
		if err := w.update(e, func(a *App) { a.Pending.Snapshot = true }); err != nil {
			return err
		}
		if err := w.trimCopies(ctx, &a, a.limits(w.cfg.DefaultLimits), version); err != nil {
			w.log.Warn("dropping old copies", "app", name, "err", err)
		}
		a = w.get(e)
		if err := w.applyQuota(ctx, &a, a.limitsWith(version, w.cfg.DefaultLimits)); err != nil {
			return err
		}
		if err := w.startWith(ctx, a, version, secrets); err != nil {
			return err
		}
		return w.waitReady(ctx, w.get(e))
	}()
	if err == nil {
		err = w.update(e, func(a *App) {
			a.Current, a.Stopped, a.Crashed, a.Pending = version, false, false, nil
			v := *a.Versions[version]
			if !v.Live && v.Set != nil {
				a.Set = v.Set
			}
			v.Live, v.Set = true, nil
			a.Versions[version] = &v
		})
	}
	if err == nil {
		w.forgive(e)
		// The version runs either way, and housekeeping tries again.
		if err := w.route(ctx); err != nil {
			w.log.Error("routing", "err", err)
		}
		return "", nil
	}
	output, _ = w.docker.Logs(ctx, containerName(name), 100, w.cfg.MaxLog)
	if undoErr := w.undo(ctx, e, w.get(e).Pending); undoErr != nil {
		return output, errors.Join(err, fmt.Errorf("going back to the old version: %w", undoErr))
	}
	if a := w.get(e); a.Current != 0 && !a.Stopped {
		if startErr := w.startWith(ctx, a, a.Current, secrets); startErr != nil {
			return output, errors.Join(err, fmt.Errorf("starting the old version again: %w", startErr))
		}
		// Not to hide the reason why we are here, but to hold the app's lock
		// until it serves again.
		w.waitReady(ctx, a)
	}
	return output, err
}

// undo removes a new version that didn't make it, and what it did to the data.
func (w *Worker) undo(ctx context.Context, e *entry, p *Pending) error {
	a := w.get(e)
	if p == nil {
		return nil
	}
	// Without the copy the new version was never started, and what is there, if
	// anything, is the old one.
	if p.Snapshot {
		if err := w.docker.Remove(ctx, containerName(a.Name)); err != nil {
			return err
		}
		if err := w.restore(ctx, &a, p.Version); err != nil {
			return err
		}
	}
	return w.update(e, func(a *App) { a.Pending = nil })
}

func containerName(app string) string { return "app-" + app }

// start creates the container. Everything that confines it is decided here and
// in the VM's Docker settings, nothing by the request or the image.
func (w *Worker) start(ctx context.Context, a App, version int) error {
	// First, so that what runs stays if they can't be opened.
	secrets, err := w.secretValues(a.Name)
	if err != nil {
		return err
	}
	return w.startWith(ctx, a, version, secrets)
}

func (w *Worker) startWith(ctx context.Context, a App, version int, secrets map[string]string) error {
	v := a.Versions[version]
	if v == nil {
		return refuse(http.StatusNotFound, "version %d is no longer here", version)
	}
	name := containerName(a.Name)
	if err := w.docker.EnsureNetwork(ctx, name); err != nil {
		return err
	}
	if err := w.docker.Remove(ctx, name); err != nil {
		return err
	}
	env := []string{"PORT=8080"}
	for k, value := range secrets {
		env = append(env, k+"="+value)
	}
	limits := a.limitsWith(version, w.cfg.DefaultLimits)
	if err := w.confine(ctx, &a, limits); err != nil {
		return err
	}
	memory := limits.memoryCeiling()
	err := w.docker.Call(ctx, "POST", "/containers/create?name="+name, m{
		"Image":        v.Image,
		"Hostname":     a.Name,
		"Env":          env,
		"Labels":       m{"apps.version": strconv.Itoa(version), "apps.runtime": w.cfg.RuntimeVersion},
		"ExposedPorts": m{"8080/tcp": m{}},
		"Healthcheck":  m{"Test": list{"NONE"}},
		"HostConfig": m{
			"Annotations":    m{outputAnnotation: a.Name},
			"Runtime":        w.cfg.Runtime,
			"ReadonlyRootfs": true,
			"CapDrop":        list{"ALL"},
			"SecurityOpt":    list{"no-new-privileges"},
			"Memory":         memory,
			"MemorySwap":     memory,
			"NanoCpus":       limits.MilliCPU * 1e6,
			"PidsLimit":      maxPIDs,
			"CgroupParent":   a.slice(),
			"Tmpfs":          m{"/tmp": "size=64m,mode=1777"},
			"Binds":          list{w.dataDir(a.Name) + ":/data", w.cfg.ResolvConf + ":/etc/resolv.conf:ro"},
			"NetworkMode":    name,
			"PortBindings":   m{"8080/tcp": list{m{"HostIp": "127.0.0.1", "HostPort": strconv.Itoa(a.Port)}}},
			"RestartPolicy":  m{"Name": "unless-stopped"},
		},
	}, nil)
	if err != nil {
		return err
	}
	if err := w.docker.Call(ctx, "POST", "/containers/"+name+"/start", nil, nil); err != nil {
		return err
	}
	if e, err := w.entry(a.Name); err == nil {
		w.mu.Lock()
		e.use.Began = time.Now().Unix()
		w.mu.Unlock()
		w.keepHistory(e)
	}
	return nil
}

// waitReady returns when the app answers over HTTP, whatever the answer is.
func (w *Worker) waitReady(ctx context.Context, a App) error {
	begun := time.Now()
	deadline := time.Now().Add(w.cfg.StartTimeout.Duration)
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for {
		req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d/", a.Port), nil)
		if err != nil {
			return err
		}
		req.Host = a.Name + "." + w.cfg.Domain
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
			return nil
		}
		c, err := w.docker.Inspect(ctx, containerName(a.Name))
		if err != nil {
			return err
		}
		if c.State.OOMKilled || w.outOfMemory(a.Name, begun) {
			return fmt.Errorf("the app ran out of memory while starting")
		}
		if c.RestartCount > 0 || !c.State.Running {
			if c.State.Running && !c.State.Restarting {
				// Docker has started it again, and forgot the code.
				return fmt.Errorf("the app exited while starting")
			}
			return fmt.Errorf("the app exited while starting, with code %d", c.State.ExitCode)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the app didn't answer on port 8080 within %s: it must listen on 0.0.0.0:$PORT", w.cfg.StartTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (w *Worker) outOfMemory(app string, since time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	e := w.apps[app]
	return e != nil && e.use.explained.After(since) && strings.HasSuffix(e.use.reason, "memory")
}

// prune drops the oldest versions and copies of the data.
func (w *Worker) prune(ctx context.Context, e *entry) {
	a := w.get(e)
	for _, n := range a.outdated(w.cfg.KeepVersions, w.cfg.AppImages) {
		w.forget(ctx, e, n)
	}
}

// forget drops a version, except one whose undoing is not finished: its copy of
// the data is still needed.
func (w *Worker) forget(ctx context.Context, e *entry, version int) {
	a := w.get(e)
	name := a.Name
	if a.Pending != nil && a.Pending.Version == version {
		return
	}
	if err := w.update(e, func(a *App) { delete(a.Versions, version) }); err != nil {
		w.log.Error("forgetting a version", "app", name, "version", version, "err", err)
		return
	}
	if err := w.docker.RemoveImage(ctx, imageName(name, version)); err != nil {
		w.log.Warn("removing an image", "app", name, "version", version, "err", err)
	}
	if err := os.RemoveAll(w.snapshotDir(name, version)); err != nil {
		w.log.Warn("removing a copy", "app", name, "version", version, "err", err)
	}
}

// locked runs change while nothing else touches the app, and only once nothing
// interrupted is left.
func (w *Worker) locked(ctx context.Context, name string, change func(e *entry, a App) error) error {
	return w.lockedAsItIs(name, func(e *entry, a App) error {
		if a.Pending != nil {
			if err := w.settle(ctx, e); err != nil {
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
	if current, err := w.entry(name); err != nil || current != e {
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
	err := w.lockedAsItIs(name, func(e *entry, a App) error {
		if err := w.update(e, func(a *App) { a.Stopped, a.Crashed = true, false }); err != nil {
			return err
		}
		if err := w.docker.Stop(ctx, containerName(name)); err != nil {
			return err
		}
		return w.docker.Remove(ctx, containerName(name))
	})
	return errors.Join(err, w.route(ctx))
}

func (w *Worker) Start(ctx context.Context, name string) error {
	err := w.locked(ctx, name, func(e *entry, a App) error {
		if a.Current == 0 {
			return refuse(http.StatusConflict, "the app has no version that works")
		}
		if err := w.start(ctx, a, a.Current); err != nil {
			return err
		}
		if err := w.update(e, func(a *App) { a.Stopped, a.Crashed = false, false }); err != nil {
			return err
		}
		w.forgive(e)
		return w.waitReady(ctx, a)
	})
	return errors.Join(err, w.route(ctx))
}

// SetSecret stores a value, or removes it if value is nil, and restarts the app
// so that it sees the change.
func (w *Worker) SetSecret(ctx context.Context, name, key string, value *string) error {
	if sealed.BadName(key) {
		return refuse(http.StatusBadRequest, "bad secret name: capital letters, digits and _, and not PORT")
	}
	if value != nil && (int64(len(*value)) > w.cfg.MaxSecret || strings.ContainsRune(*value, 0) || !utf8.ValidString(*value)) {
		return refuse(http.StatusBadRequest, "bad secret value: at most %d bytes of UTF-8, without NUL", w.cfg.MaxSecret)
	}
	return w.locked(ctx, name, func(e *entry, a App) error {
		// From a publisher that doesn't know of sealed secrets yet.
		if set, err := w.sealed(name); err != nil {
			return err
		} else if set != nil {
			return refuse(http.StatusConflict, "the app's secrets are sealed: try again in a few minutes")
		}
		secrets, err := w.secrets(name)
		if err != nil {
			return err
		}
		if value == nil {
			delete(secrets, key)
		} else {
			if _, known := secrets[key]; !known && len(secrets) >= sealed.Max {
				return refuse(http.StatusConflict, "an app can have %d secrets", sealed.Max)
			}
			secrets[key] = *value
		}
		if err := w.saveSecrets(name, secrets); err != nil {
			return err
		}
		if a.Current == 0 || a.Stopped {
			return nil
		}
		if err := w.renewSecrets(ctx, e, secrets); err != nil {
			return err
		}
		return w.waitReady(ctx, a)
	})
}

// Delete stops an app, removes its secrets and moves its data to the trash. Housekeeping removes the
// copies from before deploys there, which could take a while.
func (w *Worker) Delete(ctx context.Context, name string) error {
	err := w.lockedAsItIs(name, func(e *entry, a App) error {
		if err := w.docker.Remove(ctx, containerName(name)); err != nil {
			return err
		}
		if err := w.docker.RemoveNetwork(ctx, containerName(name)); err != nil {
			return err
		}
		trash := filepath.Join(w.cfg.AppData, "trash", fmt.Sprintf("%s-%d", name, time.Now().Unix()))
		if err := os.Rename(w.appDir(name), trash); err != nil {
			return err
		}
		w.mu.Lock()
		delete(w.apps, name)
		w.mu.Unlock()
		w.dropSlice(ctx, &a)
		if err := dropSecrets(trash); err != nil { // housekeeping tries again
			w.log.Error("removing a deleted app's secrets", "app", name, "err", err)
		}
		for n := range a.Versions {
			if err := w.docker.RemoveImage(ctx, imageName(name, n)); err != nil {
				w.log.Warn("removing an image", "app", name, "version", n, "err", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return w.route(ctx)
}

func (w *Worker) emptyTrash() {
	dir := filepath.Join(w.cfg.AppData, "trash")
	entries, err := os.ReadDir(dir)
	if err != nil {
		w.log.Error("reading the trash", "err", err)
		return
	}
	for _, e := range entries {
		_, stamp, _ := cutLast(e.Name(), "-")
		deleted, err := strconv.ParseInt(stamp, 10, 64)
		if err != nil {
			continue
		}
		if time.Since(time.Unix(deleted, 0)) < w.cfg.TrashFor.Duration {
			if err := dropSecrets(filepath.Join(dir, e.Name())); err != nil {
				w.log.Error("removing a deleted app's secrets", "entry", e.Name(), "err", err)
			}
			if err := dropCopies(filepath.Join(dir, e.Name())); err != nil {
				w.log.Error("removing a deleted app's copies", "entry", e.Name(), "err", err)
			}
			continue
		}
		w.log.Info("emptying the trash", "entry", e.Name())
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			w.log.Error("emptying the trash", "err", err)
		}
	}
}

// dropCopies leaves a deleted app only its data. If an undo never worked, the
// copy that it needed stays too: it may be the only good one.
func dropCopies(app string) error {
	copies, err := os.ReadDir(filepath.Join(app, "snapshots"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var a App
	if err := files.ReadJSON(filepath.Join(app, "app.json"), &a); err != nil {
		return err
	}
	for _, c := range copies {
		if a.Pending != nil && a.Pending.Snapshot && c.Name() == strconv.Itoa(a.Pending.Version) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(app, "snapshots", c.Name())); err != nil {
			return err
		}
	}
	return nil
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// Housekeep runs until ctx ends.
func (w *Worker) Housekeep(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.cfg.SettleEvery.Duration):
			if err := w.route(ctx); err != nil {
				w.log.Error("routing", "err", err)
			}
			w.emptyTrash()
			if number64(filepath.Join(w.allDir(), "memory.max")) == 0 {
				if err := w.divide(ctx); err != nil {
					w.log.Error("dividing the VM's memory", "err", err)
				}
			}
			w.settleAll(ctx)
		}
	}
}

// settleAll tries again where something failed: going back to an old version, or
// starting the one that should run. An app that crashes is Docker's to restart,
// and counts as running meanwhile.
func (w *Worker) settleAll(ctx context.Context) {
	for _, a := range w.appStates() {
		e, err := w.entry(a.Name)
		if err != nil || !e.op.TryLock() { // locked: something is happening to it
			continue
		}
		if current, err := w.entry(a.Name); err == nil && current == e {
			if err := w.settle(ctx, e); err != nil {
				w.log.Error("recovering", "app", a.Name, "err", err)
			} else if e.stale {
				// A missing key is in the list of apps, not here every minute.
				if err := w.recoverSecrets(ctx, e); err != nil && !errors.As(err, new(*userError)) {
					w.log.Error("renewing secrets", "app", a.Name, "err", err)
				}
			}
		}
		e.op.Unlock()
	}
}

// sweepImages removes what a build or a worker that died has left. Call it when
// no build is running.
func (w *Worker) sweepImages(ctx context.Context) error {
	known := map[string]bool{}
	for _, a := range w.appStates() {
		for n := range a.Versions {
			known[imageName(a.Name, n)] = true
		}
	}
	tags, err := w.docker.Tags(ctx, "apps/*", "apps/")
	if err != nil {
		return err
	}
	for _, t := range tags {
		if !known[t] {
			err = errors.Join(err, w.docker.RemoveImage(ctx, t))
		}
	}
	return errors.Join(err, w.docker.PruneNameless(ctx))
}

func imageName(app string, version int) string { return fmt.Sprintf("apps/%s:%d", app, version) }

// Export writes the app's data to out as a tar archive.
func (w *Worker) Export(ctx context.Context, name string, begin func() io.Writer) error {
	tmp, err := os.MkdirTemp(filepath.Join(w.cfg.AppData, "tmp"), name+"-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	err = w.locked(ctx, name, func(e *entry, a App) error {
		// Frozen while it is copied: the copy is then one moment, and the app
		// can't swap a directory for a link to someone else's under cp. The
		// copy takes no time, so nobody notices.
		c, err := w.docker.Inspect(ctx, containerName(name))
		if err != nil && !docker.IsStatus(err, 404) {
			return err
		}
		if err == nil && c.State.Running {
			// Also if the caller has hung up: it must not stay frozen.
			ctx := context.WithoutCancel(ctx)
			path := "/containers/" + containerName(name)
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
	// A file can claim any size without using the quota.
	size, err := files.WriteTar(nil, tmp)
	if err != nil {
		return err
	}
	if max := w.cfg.MaxLimits.DataMB; size > max<<20 {
		return refuse(http.StatusConflict, "the files add up to more than %d MB, holes included", max)
	}
	_, err = files.WriteTar(begin(), tmp)
	return err
}

type lockedTail struct {
	mu sync.Mutex
	docker.Tail
}

func (t *lockedTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Tail.Write(p)
}

func (t *lockedTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Tail.String()
}
