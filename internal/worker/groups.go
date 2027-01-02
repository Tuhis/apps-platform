package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
)

// The VM's memory and CPU are shared by the system, the builds and the apps
// (docs/07-resource-limits.md, D1 to D5). A group has a mark below its ceiling.
// Above the mark the kernel slows down whatever takes more memory, and Guard
// chooses an app to end. If the ceiling is reached all the same, the kernel ends
// something inside the group, never outside it.

const (
	buildsSlice = "builds.slice"
	guardEvery  = 100 * time.Millisecond
	// An app that dies this often within an hour stays down.
	maxDeaths = 10
)

// ceiling is what all apps may use together: what a build and the system leave.
func (w *Worker) ceiling() int64 { return w.memory - w.cfg.BuildMemory - w.cfg.SystemMemory }

// mark is where a group with this ceiling is nearly full.
func mark(ceiling int64) int64 { return ceiling - min(512<<20, ceiling/8) }

func totalMemory() (int64, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemTotal:" {
			kib, err := strconv.ParseInt(f[1], 10, 64)
			return kib << 10, err
		}
	}
	return 0, fmt.Errorf("no MemTotal in /proc/meminfo")
}

// divide sets what the groups get.
func (w *Worker) divide(ctx context.Context) error {
	all := w.ceiling()
	if all < 8*w.cfg.Promise {
		// Nothing new is deployed (roomForOne), but what is there must run.
		w.log.Error("the VM has too little memory for apps", "left", all, "promise", w.cfg.Promise)
		all = 8 * w.cfg.Promise
	}
	if err := w.slice(ctx, "system.slice", "CPUWeight=400"); err != nil {
		return err
	}
	if err := w.slice(ctx, allApps, "CPUWeight=100", "IOAccounting=yes",
		fmt.Sprintf("MemoryHigh=%d", mark(all)), fmt.Sprintf("MemoryMax=%d", all), fmt.Sprintf("MemoryLow=%d", mark(all)), "MemorySwapMax=0"); err != nil {
		return err
	}
	return w.slice(ctx, buildsSlice, append(w.speed(w.cfg.BuildSpeed), "CPUWeight=50", "IOAccounting=yes",
		fmt.Sprintf("MemoryHigh=%d", mark(w.cfg.BuildMemory)), fmt.Sprintf("MemoryMax=%d", w.cfg.BuildMemory), "MemorySwapMax=0")...)
}

// roomForOne refuses an app whose promised memory isn't there. Call it with
// w.mu held.
func (w *Worker) roomForOne() error {
	all := w.ceiling()
	if n := int64(len(w.apps) + 1); all < 8*w.cfg.Promise || n*w.cfg.Promise > mark(all) {
		w.log.Error("no memory left to promise to another app", "apps", len(w.apps))
		return refuse(http.StatusInsufficientStorage, "the server is full: it has no room for another app. The operator can make it larger")
	}
	return nil
}

// groupLimits are the properties of a person's slice: the sum of what their apps
// are promised, and the most that they may use together.
func (w *Worker) groupLimits(a *App) (low, high, ceiling int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	low = w.cfg.Promise
	for name, e := range w.apps {
		if name != a.Name && e.app.group() == a.group() {
			low += w.cfg.Promise
		}
	}
	if a.Owner == 0 {
		return low, 0, 0
	}
	high = w.owners[a.Owner].orDefault(w.cfg.DefaultOwner).MemoryMB << 20
	return low, high, high + min(256<<20, high/8)
}

type appMemory struct {
	name, group string
	used        int64
}

// choose returns the app to end when the group, or all apps if it is "", are
// nearly full: of the person whose apps are furthest above their promises
// together, the one furthest above its own.
func choose(apps []appMemory, group string, promise int64) (victim appMemory, found bool) {
	worst := group
	if group == "" {
		over := map[string]int64{}
		for _, a := range apps {
			over[a.group] += a.used - promise
		}
		for g, n := range over {
			if n > 0 && (worst == "" || n > over[worst] || n == over[worst] && g < worst) {
				worst = g
			}
		}
	}
	for _, a := range apps {
		if a.group == worst && a.used > max(promise, victim.used) {
			victim, found = a, true
		}
	}
	return victim, found
}

// Guard ends an app when a group is nearly full, until ctx ends.
func (w *Worker) Guard(ctx context.Context) {
	for {
		w.guard(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(guardEvery):
		}
	}
}

// nearlyFull says whether a group is above its mark with memory that the kernel
// can't take back.
//
// The total is always right, but what it is made of can be missing for up to two
// seconds, and is zero in a new group. Then a file that an app writes looks like
// the app's own memory. So nobody is ended until nearly all is counted, and
// meanwhile the group's ceiling holds.
func nearlyFull(dir string) bool {
	high := number64(filepath.Join(dir, "memory.high"))
	total, used, uncounted := memoryIn(dir)
	return high > 0 && total >= high && used >= high-high/64 && uncounted <= high/8
}

func (w *Worker) guard(ctx context.Context) {
	for _, a := range w.appStates() {
		if dir := w.sliceDir(&a); nearlyFull(dir) {
			w.end(ctx, &a, memoryOf(dir), "memory", a.limits(w.cfg.DefaultLimits).MemoryMB)
		}
	}
	if builds := filepath.Join(w.cfg.Cgroups, buildsSlice); nearlyFull(builds) {
		w.log.Warn("ending a build: it is out of memory")
		w.mu.Lock()
		w.buildFull = true
		w.mu.Unlock()
		w.kill(ctx, builds)
	}
	groups, _ := filepath.Glob(filepath.Join(w.allDir(), "apps-u*.slice"))
	for _, dir := range groups { // a person's first: that may be enough
		if nearlyFull(dir) {
			w.relieve(ctx, strings.TrimSuffix(filepath.Base(dir), ".slice"))
		}
	}
	if nearlyFull(w.allDir()) {
		w.relieve(ctx, "")
	}
}

func (w *Worker) relieve(ctx context.Context, group string) {
	states := map[string]App{}
	var apps []appMemory
	for _, a := range w.appStates() {
		states[a.Name] = a
		apps = append(apps, appMemory{a.Name, a.group(), memoryOf(w.sliceDir(&a))})
	}
	victim, found := choose(apps, group, w.cfg.Promise)
	if !found {
		return // the ceiling is behind it
	}
	a := states[victim.name]
	kind, value := "server_memory", int64(0)
	if group != "" {
		w.mu.Lock()
		kind, value = "owner_memory", w.owners[a.Owner].orDefault(w.cfg.DefaultOwner).MemoryMB
		w.mu.Unlock()
	}
	w.end(ctx, &a, victim.used, kind, value)
}

// end ends an app and notes why. Docker starts it again.
func (w *Worker) end(ctx context.Context, a *App, used int64, kind string, value int64) {
	w.mu.Lock()
	e := w.apps[a.Name]
	if e != nil {
		e.use.ended(time.Now(), kind)
		e.use.add(time.Now(), kind, value)
	}
	w.mu.Unlock()
	w.log.Warn("ending an app: memory is short", "app", a.Name, "used", used, "limit", kind)
	w.kill(ctx, w.sliceDir(a))
	if e != nil {
		w.keepHistory(e)
	}
}

// kill ends what runs in a slice, and returns when its memory is back, or
// something else would be ended for the same shortage. Not through Docker, which
// wouldn't start the app again.
func (w *Worker) kill(ctx context.Context, dir string) {
	ended := map[int]bool{} // what Docker starts meanwhile is left alone
	for _, pid := range processes(dir) {
		ended[pid] = true
	}
	before := memoryOf(dir)
	for range 50 {
		left := 0
		for _, pid := range processes(dir) {
			if ended[pid] {
				syscall.Kill(pid, syscall.SIGKILL)
				left++
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(guardEvery):
		}
		if left == 0 && memoryOf(dir) < before/2 {
			return
		}
	}
}

// processes of a slice, also in the groups below it.
func processes(dir string) (pids []int) {
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Name() == "cgroup.procs" {
			b, _ := os.ReadFile(path)
			for _, s := range strings.Fields(string(b)) {
				if pid, err := strconv.Atoi(s); err == nil && pid > 1 {
					pids = append(pids, pid)
				}
			}
		}
		return nil
	})
	return pids
}

// score tells the kernel which app to end if Guard is too late: it can't see by
// itself which sandbox is the largest.
func (w *Worker) score(a *App, used int64) {
	over := max(0, used-w.cfg.Promise)
	score := min(1000, over*1000/max(1, w.cfg.MaxLimits.MemoryMB<<20))
	for _, pid := range processes(w.sliceDir(a)) {
		os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid), []byte(strconv.FormatInt(score, 10)), 0)
	}
}

// keepHistory saves an app's events.
func (w *Worker) keepHistory(e *entry) {
	w.mu.Lock()
	name := e.app.Name
	b, _ := json.Marshal(e.use.history)
	w.mu.Unlock()
	if err := files.WriteFile(w.historyFile(name), b, 0o600); err != nil && !os.IsNotExist(err) {
		w.log.Warn("keeping an app's events", "app", name, "err", err)
	}
}

// giveUp stops an app that keeps dying, until its author deploys, rolls back or
// starts it. What it printed last is kept: it says why.
func (w *Worker) giveUp(ctx context.Context, e *entry) {
	if !e.op.TryLock() { // something is happening to it: at the next look
		return
	}
	defer e.op.Unlock()
	a := w.get(e)
	if current, err := w.entry(a.Name); err != nil || current != e || a.Pending != nil || a.Stopped {
		return
	}
	last, _ := w.docker.Logs(ctx, containerName(a.Name), 5000, w.cfg.MaxLog)
	if err := files.WriteFile(w.lastLog(a.Name), []byte(last), 0o600); err != nil {
		w.log.Warn("keeping the last output", "app", a.Name, "err", err)
	}
	if err := w.update(e, func(a *App) { a.Stopped, a.Crashed = true, true }); err != nil {
		w.log.Error("stopping an app that keeps crashing", "app", a.Name, "err", err)
		return
	}
	w.mu.Lock()
	e.use.add(time.Now(), "crashes", int64(len(e.use.Deaths)))
	w.mu.Unlock()
	w.keepHistory(e)
	w.log.Warn("stopped an app that keeps crashing", "app", a.Name)
	if err := w.docker.Remove(ctx, containerName(a.Name)); err != nil {
		w.log.Error("stopping an app that keeps crashing", "app", a.Name, "err", err) // housekeeping tries again
	}
	if err := w.route(ctx); err != nil {
		w.log.Error("routing", "err", err)
	}
}

func (w *Worker) lastLog(app string) string { return filepath.Join(w.appDir(app), "last.log") }

// forgive begins a new count of deaths, when someone starts the app.
func (w *Worker) forgive(e *entry) {
	w.mu.Lock()
	e.use.Deaths = nil
	w.mu.Unlock()
	w.keepHistory(e)
}
