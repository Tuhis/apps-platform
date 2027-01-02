package homeworker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
)

const (
	lookEvery  = time.Minute // at what apps use
	maxDeaths  = 10          // in an hour. Then an app stays stopped
	maxFiles   = 500_000     // in an app's data: they take room that no size shows
	keptEvents = 20
)

var errStarting = errors.New("the home worker is still starting, or this computer can't run apps as it is: see its log")

// Event is a limit that an app hit, or its death. The publisher knows the kinds.
type Event struct {
	At    int64  `json:"at"`
	Kind  string `json:"kind"`
	Value int64  `json:"value"`
}

// use is what is known about a running app. It is forgotten with the program.
type use struct {
	at               time.Time // of the last look
	container        string    // whose counters these are
	cpu, held, io    float64   // in seconds
	pids, kills      int64
	looks            []look // the last hour
	memory, milliCPU int64
	data             int64
	deaths           []time.Time // of the last hour
	dead             string      // the container whose end has been counted
	next             time.Time   // no start before this
	problem          string      // that has been logged
}

type look struct {
	memory   int64
	held, io float64 // seconds
}

// Watch keeps the rule and the apps as they should be, until ctx ends.
func (w *Worker) Watch(ctx context.Context) {
	var looked time.Time
	said, swept := "", false
	for {
		w.tidy(ctx)
		if err := w.ready(ctx); err != nil {
			if err.Error() != said && ctx.Err() == nil {
				said = err.Error()
				w.log.Error("no app can run", "err", err)
			}
			// Apps that an earlier process started go on, but not without the rule, nor
			// with what they opened while it was away.
			closed := w.guard(ctx) != nil
			w.tendAll(func(e *entry) {
				w.mu.Lock()
				end := closed || e.app.Stale
				w.mu.Unlock()
				if end && ctx.Err() == nil {
					w.say(e, w.kill(ctx, e))
				}
			})
		} else {
			if said != "" {
				w.log.Info("apps can run again")
				said = ""
			}
			w.tend(ctx)
			if !swept && w.tidied { // beside this, as it can take long
				swept = true
				go func() {
					if err := w.sweepImages(ctx); err != nil {
						w.log.Warn("removing images that no app has", "err", err)
					}
				}()
			}
			if time.Since(looked) >= min(lookEvery, 12*w.set.Every) {
				looked = time.Now()
				w.look(ctx)
				w.emptyTrash()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.set.Every):
		}
	}
}

// ready sees that this computer can confine apps. Once it could, it isn't asked again.
func (w *Worker) ready(ctx context.Context) error {
	w.mu.Lock()
	fit := w.fit
	w.mu.Unlock()
	if fit {
		return nil
	}
	err := w.checkComputer(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fit = err == nil
	return err
}

// info is what Docker says about itself.
type info struct {
	OSType, CgroupDriver, CgroupVersion, DockerRootDir, ServerVersion, OperatingSystem, Architecture string
	MemoryLimit, PidsLimit, CPUCfsQuota                                                              bool
	SecurityOptions                                                                                  []string
}

func (i *info) has(option string) bool {
	return slices.ContainsFunc(i.SecurityOptions, func(s string) bool { return strings.Split(s, ",")[0] == "name="+option })
}

func (w *Worker) info(ctx context.Context) (*info, error) {
	i := &info{}
	err := w.docker.Call(ctx, "GET", "/info", nil, i)
	return i, err
}

// checkComputer says what is missing for apps to be confined here. A limit that
// Docker would leave out with a mere warning is one of these.
func (w *Worker) checkComputer(ctx context.Context) error {
	i, err := w.info(ctx)
	if docker.IsStatus(err, http.StatusBadRequest) {
		return fmt.Errorf("Docker is too old: at least version 25 is needed (%w)", err)
	} else if err != nil {
		return fmt.Errorf("Docker doesn't answer: %w", err)
	}
	switch {
	case i.OSType != "linux":
		return fmt.Errorf("Docker runs %s containers here, not Linux ones", i.OSType)
	case i.has("rootless") || i.has("userns"):
		return errors.New("Docker runs as an ordinary user here, or gives containers other users. Only its usual way works")
	case i.CgroupVersion != "2" || i.CgroupDriver != "systemd":
		return fmt.Errorf("limits need cgroup version 2, kept by systemd. Docker has version %s, kept by %s", i.CgroupVersion, i.CgroupDriver)
	case !i.MemoryLimit:
		return errors.New("the kernel doesn't limit memory. On a Raspberry Pi, add `cgroup_enable=memory` to the line in /boot/firmware/cmdline.txt and restart it")
	case !i.PidsLimit || !i.CPUCfsQuota:
		return errors.New("the kernel doesn't limit processes or processor time")
	case !i.has("seccomp"):
		return errors.New("Docker doesn't filter system calls here")
	}
	w.mu.Lock()
	w.disk = i.DockerRootDir
	w.mu.Unlock()
	return errors.Join(w.confineAll(ctx), w.guard(ctx))
}

// tend looks at the rule, then at each app.
func (w *Worker) tend(ctx context.Context) {
	closed := w.guard(ctx) != nil
	w.tendAll(func(e *entry) {
		if closed {
			// Not waiting for who has the app: each start looks at the rule itself.
			w.say(e, w.kill(ctx, e))
			return
		}
		if e.op.TryLock() {
			defer e.op.Unlock()
			w.say(e, w.tendApp(ctx, e))
		}
	})
}

// tendAll does it for all apps at once.
func (w *Worker) tendAll(do func(e *entry)) {
	w.mu.Lock()
	all := slices.Collect(maps.Values(w.apps))
	w.mu.Unlock()
	var each sync.WaitGroup
	for _, e := range all {
		each.Go(func() { do(e) })
	}
	each.Wait()
}

// say logs a problem once.
func (w *Worker) say(e *entry, err error) {
	text := ""
	if err != nil {
		text = err.Error()
	}
	w.mu.Lock()
	said := e.use.problem
	e.use.problem = text
	w.mu.Unlock()
	if text != "" && text != said {
		w.log.Error("looking after an app", "app", e.name, "err", err)
	}
}

// kill doesn't wait for the app to finish.
func (w *Worker) kill(ctx context.Context, e *entry) error {
	w.mu.Lock()
	e.addr = ""
	w.mu.Unlock()
	return w.docker.Remove(ctx, containerName(e.name))
}

// tendApp needs e.op.
func (w *Worker) tendApp(ctx context.Context, e *entry) error {
	if now, err := w.entry(e.name); err != nil || now != e {
		return nil // deleted meanwhile
	}
	if w.get(e).Pending != nil { // nobody has the app, so this program ended halfway
		if err := w.undo(ctx, e); err != nil {
			return fmt.Errorf("undoing an interrupted deployment: %w", err)
		}
	}
	a := w.get(e)
	c, err := w.docker.Inspect(ctx, containerName(e.name))
	there := err == nil
	if err = docker.Ignore(err, http.StatusNotFound); err != nil {
		return err
	}
	if a.Current == 0 || a.Stopped {
		if there {
			return w.halt(ctx, e)
		}
		return nil
	}
	w.mu.Lock()
	stale, addr, next := e.app.Stale, e.addr, e.use.next
	w.mu.Unlock()
	digest := ""
	set, unread := w.sealedSet(e.name)
	if set != nil {
		digest = set.Digest()
	}
	if there && c.State.Paused { // this program ended while it copied the data
		if err := w.docker.Call(ctx, "POST", "/containers/"+containerName(e.name)+"/unpause", nil, nil); err != nil {
			return err
		}
	}
	if there && c.State.Running {
		switch {
		case stale:
			w.log.Info("starting an app again, as the rule changed or was away", "app", e.name)
		case c.Config.Labels[labelVersion] != strconv.Itoa(a.Current):
		case unread != nil || c.Config.Labels[labelSecrets] != digest: // this program ended while it set them
			if addr == "" { // it stays if the new ones can't be opened
				if err := w.findAddress(ctx, e); err != nil {
					return err
				}
			}
		case addr == "": // since this program started
			return w.findAddress(ctx, e)
		default:
			return nil
		}
	} else {
		if there && w.died(e, c) {
			return w.giveUp(ctx, e, "crashes", maxDeaths)
		}
		if time.Now().Before(next) {
			return nil
		}
	}
	w.mu.Lock()
	wait := time.Second << min(6, len(e.use.deaths))
	e.use.next = time.Now().Add(wait)
	w.mu.Unlock()
	secrets, err := w.secrets(e.name)
	if err != nil && stale {
		return errors.Join(err, w.kill(ctx, e))
	} else if err != nil {
		return err
	}
	return w.start(ctx, e, a.Current, secrets)
}

// died notes an app's end, once, and says whether there were too many.
func (w *Worker) died(e *entry, c *docker.Container) (enough bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	u, now := &e.use, time.Now()
	e.addr = ""
	if u.dead == c.ID {
		return len(u.deaths) >= maxDeaths
	}
	u.dead = c.ID
	if started, err := time.Parse(time.RFC3339Nano, c.State.StartedAt); err != nil || started.Before(w.began) {
		return false // with the computer, or Docker: it isn't known who ended it
	}
	kind, value := "exited", int64(c.State.ExitCode)
	if c.State.OOMKilled {
		kind, value = "memory", c.HostConfig.Memory>>20
	}
	w.note(e, kind, value)
	u.deaths = append(slices.DeleteFunc(u.deaths, func(t time.Time) bool { return now.Sub(t) > time.Hour }), now)
	u.next = now.Add(time.Second << min(6, len(u.deaths)-1))
	return len(u.deaths) >= maxDeaths
}

// note needs w.mu.
func (w *Worker) note(e *entry, kind string, value int64) {
	if err := w.updateLocked(e, func(a *App) {
		a.Events = append(a.Events, Event{time.Now().Unix(), kind, value})
		a.Events = a.Events[max(0, len(a.Events)-keptEvents):]
	}); err != nil {
		w.log.Warn("keeping an app's events", "app", e.name, "err", err)
	}
}

// giveUp stops an app until somebody deploys, rolls back or starts it. What it
// printed last is kept: it says why.
func (w *Worker) giveUp(ctx context.Context, e *entry, kind string, value int64) error {
	last, _ := w.docker.Logs(ctx, containerName(e.name), 5000, maxLog)
	if err := files.WriteFile(w.lastLog(e.name), []byte(last), 0o600); err != nil {
		w.log.Warn("keeping the last output", "app", e.name, "err", err)
	}
	w.mu.Lock()
	w.note(e, kind, value)
	err := w.updateLocked(e, func(a *App) { a.Stopped, a.Crashed = true, true })
	w.mu.Unlock()
	if err != nil {
		return err
	}
	w.log.Warn("stopped an app", "app", e.name, "because of", kind)
	return w.kill(ctx, e)
}

func (w *Worker) lastLog(app string) string { return filepath.Join(w.appDir(app), "last.log") }

// forgive begins a new count of deaths, when somebody starts the app.
func (w *Worker) forgive(e *entry) {
	w.mu.Lock()
	defer w.mu.Unlock()
	e.use.deaths, e.use.next = nil, time.Time{}
}

// look measures what each app uses, and stops those whose data is too large. In the
// VM the disk has a quota for that.
func (w *Worker) look(ctx context.Context) {
	now := time.Now()
	for _, a := range w.all() {
		e, err := w.entry(a.Name)
		if err != nil {
			continue
		}
		most := int64(1) << 62
		if mb := w.owners().AppDataMB; mb > 0 {
			most = mb << 20
		}
		data, n, err := measure(w.dataDir(a.Name), most, maxFiles)
		if err != nil {
			w.log.Warn("measuring an app's data", "app", a.Name, "err", err)
			continue
		}
		w.count(ctx, e, data, now)
		if (data > most || n > maxFiles) && e.op.TryLock() {
			if now := w.get(e); now.Current != 0 && !now.Stopped && now.Pending == nil {
				err = w.giveUp(ctx, e, "data", max(1, min(most, data)>>20))
			}
			e.op.Unlock()
			if err != nil {
				w.log.Error("stopping an app whose data is too large", "app", a.Name, "err", err)
			}
		}
	}
	w.mu.Lock()
	w.looked = now
	w.mu.Unlock()
}

// count reads the kernel's counters of an app's container.
func (w *Worker) count(ctx context.Context, e *entry, data int64, now time.Time) {
	c, err := w.docker.Inspect(ctx, containerName(e.name))
	running := err == nil && c.State.Running
	w.mu.Lock()
	defer w.mu.Unlock()
	u := &e.use
	u.data = data
	if !running {
		u.memory, u.milliCPU, u.container = 0, 0, ""
		return
	}
	dir := filepath.Join(w.set.Cgroups, slice, "docker-"+c.ID+".scope")
	memory := memoryOf(dir)
	cpu := float64(field(filepath.Join(dir, "cpu.stat"), "usage_usec")) / 1e6
	held, io := stalled(filepath.Join(dir, "cpu.pressure"), "full"), stalled(filepath.Join(dir, "io.pressure"), "some")
	pids, kills := field(filepath.Join(dir, "pids.events"), "max"), field(filepath.Join(dir, "memory.events"), "oom_kill")
	if u.container != c.ID {
		u.container, u.at, u.pids, u.kills = c.ID, time.Time{}, 0, 0
	}
	if pids > u.pids {
		w.note(e, "pids", 256)
	}
	// One of its processes, and the app goes on. If it ends, see died.
	if kills > u.kills {
		w.note(e, "memory", c.HostConfig.Memory>>20)
	}
	if s := now.Sub(u.at).Seconds(); !u.at.IsZero() && s > 0 {
		u.milliCPU = int64(max(0, cpu-u.cpu) / s * 1000)
		u.looks = append(u.looks, look{memory, min(s, max(0, held-u.held)), min(s, max(0, io-u.io))})
		u.looks = u.looks[max(0, len(u.looks)-60):]
	}
	u.at, u.memory, u.cpu, u.held, u.io, u.pids, u.kills = now, memory, cpu, held, io, pids, kills
}

// field is a number from a file of "name number" lines, or 0.
func field(file, name string) int64 {
	b, _ := os.ReadFile(file)
	for line := range strings.Lines(string(b)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok && k == name {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

// memoryOf leaves out the files that the kernel keeps in memory only for as long as
// there is room.
func memoryOf(dir string) int64 {
	b, _ := os.ReadFile(filepath.Join(dir, "memory.current"))
	total, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	stat := filepath.Join(dir, "memory.stat")
	return max(0, total-field(stat, "active_file")-field(stat, "inactive_file")-field(stat, "slab_reclaimable"))
}

// stalled is the total of one line of a pressure file, in seconds.
func stalled(file, line string) float64 {
	b, _ := os.ReadFile(file)
	for l := range strings.Lines(string(b)) {
		if rest, ok := strings.CutPrefix(l, line+" "); ok {
			_, total, _ := strings.Cut(rest, "total=")
			n, _ := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
			return float64(n) / 1e6
		}
	}
	return 0
}

func share(seconds float64) float64 {
	return math.Round(min(1, seconds/time.Hour.Seconds())*1000) / 1000
}

// Reload reads the owner's file again. With a mistake in it, nothing changes.
func (w *Worker) Reload(ctx context.Context) error {
	c, err := ReadConfig(w.set.File)
	if err != nil {
		return fmt.Errorf("%w. Nothing has changed", err)
	}
	w.mu.Lock()
	before, allowedBefore := w.config, w.allowed(w.config)
	// Who takes an exception out of the file can put it back in, for a new app.
	ended := slices.DeleteFunc(slices.Clone(w.ended), func(a Allow) bool { return !slices.Contains(c.Allow, a) })
	if err := files.WriteJSON(w.path("ended.json"), ended); err != nil {
		w.mu.Unlock()
		return err
	}
	w.config, w.ended = c, ended
	allowed := w.allowed(c)
	for _, e := range w.apps {
		if lost(e.name, before, c, allowedBefore, allowed) || before.AppMemoryMB != c.AppMemoryMB {
			w.mark(e, true)
		}
	}
	w.mu.Unlock()
	w.log.Info("read the owner's file", "firewall", c.Firewall, "exceptions", len(allowed))
	err = errors.Join(w.guard(ctx), w.confineAll(ctx))
	w.tend(ctx)
	return err
}

// endExceptions makes the owner's exceptions for an app that is deleted count for
// nothing: a later app of that name is another one.
func (w *Worker) endExceptions(ctx context.Context, name string) error {
	w.mu.Lock()
	ended := slices.Clone(w.ended)
	for _, a := range w.allowed(w.config) {
		if a.App == name {
			ended = append(ended, a)
		}
	}
	if len(ended) == len(w.ended) {
		w.mu.Unlock()
		return nil
	}
	err := files.WriteJSON(w.path("ended.json"), ended)
	if err == nil {
		w.ended = ended
	}
	w.mu.Unlock()
	if err != nil {
		return err
	}
	return w.guard(ctx)
}
