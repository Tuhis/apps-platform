package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
)

// What apps use, and which limits they hit. The numbers come from the VM's
// kernel, by the app's slice, and from Docker. Only an exit code is the app's
// word: an image can have a label that Docker shows instead.

const (
	keptEvents = 20
	mergeFor   = 10 * time.Minute
)

// Event is a limit that an app hit, or its death.
type Event struct {
	At    int64  `json:"at"`
	Kind  string `json:"kind"`
	Value int64  `json:"value"`
}

// history is what outlives the worker, in a file beside the app's state.
type history struct {
	Events []Event        `json:"events"`
	Deaths []int64        `json:"deaths"` // of the last hour
	Counts map[string]int `json:"counts"` // events by kind, for the metrics
	Slice  string         `json:"slice"`  // whose counters these are
	Seen   counters       `json:"seen"`
	Full   bool           `json:"full"`  // the data limit was reached and told
	Began  int64          `json:"began"` // when the worker last started the app
}

// counters of a slice only grow while it exists.
type counters struct {
	OOM  int64 `json:"oom"`  // its own limit was reached with nothing to free
	Kill int64 `json:"kill"` // something in it was ended for memory, whoever's limit it was
	PIDs int64 `json:"pids"`
}

type look struct {
	memory   int64
	held, io float64 // seconds
}

type watched struct {
	history
	at               time.Time // of the last look
	cpu, held, io    float64   // counters in seconds
	looks            []look    // the last hour
	memory, milliCPU int64
	data             int64
	explained        time.Time // of the last look that saw the kernel end the app
	reason           string    // the limit that it was ended for
}

func (w *Worker) historyFile(app string) string {
	return filepath.Join(w.appDir(app), "events.json")
}

// Watch looks at all apps until ctx ends.
func (w *Worker) Watch(ctx context.Context) {
	for {
		if err := w.look(ctx); err != nil && ctx.Err() == nil {
			w.log.Warn("looking at what apps use", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.cfg.LookEvery.Duration):
		}
	}
}

// look is called by one goroutine at a time.
func (w *Worker) look(ctx context.Context) error {
	now := time.Now()
	w.mu.Lock()
	since := w.looked
	w.mu.Unlock()
	if since.IsZero() {
		since = now
	}
	exits, err := exits(ctx, w.docker, since, now)
	if err != nil {
		return err
	}
	used, err := quotaUse(ctx, w.cfg.AppData)
	if err != nil {
		return err
	}
	apps, ooms := w.appStates(), map[string]int64{}
	for _, a := range apps {
		ooms[a.group()] = w.ooms(&a)
	}
	w.mu.Lock()
	if w.oomSeen == nil { // what happened before the worker started
		w.oomSeen = ooms
	}
	w.mu.Unlock()
	refused := w.refusals(ctx)
	for _, a := range apps {
		e, err := w.entry(a.Name)
		if err != nil {
			continue
		}
		w.score(&a, w.lookAt(e, &a, used, exits[containerName(a.Name)], refused, now))
		if w.crashing(e) {
			w.giveUp(ctx, e)
		}
	}
	w.mu.Lock()
	w.looked, w.oomSeen, w.used, w.trash = now, ooms, used, w.trashUse(used)
	w.mu.Unlock()
	return nil
}

func (w *Worker) lookAt(e *entry, a *App, used map[int]int64, exits []exit, refused map[string]map[string]uint64, now time.Time) (memory int64) {
	dir := w.sliceDir(a)
	limits := a.limits(w.cfg.DefaultLimits)
	fresh := counters{
		OOM:  field(filepath.Join(dir, "memory.events"), "oom"),
		Kill: field(filepath.Join(dir, "memory.events"), "oom_kill"),
		PIDs: field(filepath.Join(dir, "pids.events"), "max"),
	}
	groupOOMs := w.ooms(a) // after the app's own counters, or a kill between them is the server's
	memory = memoryOf(dir)
	cpu := float64(field(filepath.Join(dir, "cpu.stat"), "usage_usec")) / 1e6
	held := stalled(filepath.Join(dir, "cpu.pressure"), "full")
	waited := stalled(filepath.Join(dir, "io.pressure"), "some")

	w.mu.Lock()
	u := &e.use
	before, _ := json.Marshal(u.history)
	seen := u.Seen
	if u.Slice != a.slice() || fresh.OOM < seen.OOM || fresh.Kill < seen.Kill || fresh.PIDs < seen.PIDs {
		seen = counters{} // a new slice, or the VM has restarted
	}
	u.Slice, u.Seen = a.slice(), fresh
	kill, own, pids := fresh.Kill > seen.Kill, fresh.OOM > seen.OOM, fresh.PIDs > seen.PIDs
	if pids {
		u.add(now, "pids", maxPIDs)
	}
	switch {
	case kill && own:
		u.add(now, "memory", limits.MemoryMB)
		memory = limits.MemoryMB << 20 // nobody looked at that moment
	case kill && a.Owner != 0 && groupOOMs > w.oomSeen[a.group()]:
		u.add(now, "owner_memory", w.owners[a.Owner].orDefault(w.cfg.DefaultOwner).MemoryMB)
	case kill:
		u.add(now, "server_memory", 0)
	}
	if pids {
		u.ended(now, "pids")
	}
	if kill {
		u.ended(now, u.Events[max(0, len(u.Events)-1)].Kind)
	}
	for _, x := range exits {
		if x.version != strconv.Itoa(a.Current) {
			continue // it never got to run: its deployment says why
		}
		// Docker may tell of the end only by the next look.
		known := now.Sub(u.explained) <= 2*w.cfg.LookEvery.Duration
		if !known {
			u.add(now, "exited", x.code)
		}
		// That the server was full isn't the app's mistake.
		if !known || u.reason != "server_memory" {
			u.Deaths = append(u.Deaths, now.Unix())
		}
	}
	for len(u.Deaths) > 0 && u.Deaths[0] <= now.Add(-time.Hour).Unix() {
		u.Deaths = u.Deaths[1:]
	}
	u.data = used[a.Project]
	if limit := limits.DataMB << 20; full(u.data, limits) && !u.Full {
		u.Full = true
		u.add(now, "data", limits.DataMB)
	} else if u.data < limit-limit/20 {
		u.Full = false
	}

	for _, kind := range []string{"connections", "requests", "output"} {
		if n := int64(refused[kind][a.Name]); n > 0 {
			u.refused(now, kind, n)
		}
	}

	if s := now.Sub(u.at).Seconds(); !u.at.IsZero() && s > 0 {
		u.milliCPU = int64(max(0, cpu-u.cpu) / s * 1000)
		u.looks = append(u.looks, look{memory, min(s, max(0, held-u.held)), min(s, max(0, waited-u.io))})
		if len(u.looks) > int(time.Hour/w.cfg.LookEvery.Duration) {
			u.looks = u.looks[1:]
		}
	}
	u.at, u.memory, u.cpu, u.held, u.io = now, memory, cpu, held, waited
	after, _ := json.Marshal(u.history)
	w.mu.Unlock()

	if string(before) != string(after) {
		if err := files.WriteFile(w.historyFile(a.Name), after, 0o600); err != nil && !os.IsNotExist(err) {
			w.log.Warn("keeping an app's events", "app", a.Name, "err", err)
		}
	}
	return memory
}

// ooms counts how often each person's apps reached their own ceiling.
func (w *Worker) ooms(a *App) int64 {
	return field(filepath.Join(w.groupDir(a), "memory.events.local"), "oom")
}

func (w *Worker) crashing(e *entry) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(e.use.Deaths) >= maxDeaths && !e.app.Stopped
}

// ended notes that the kernel or the worker ended the app, and for which limit.
// Its exit, which Docker tells of later, is then explained.
func (u *watched) ended(now time.Time, reason string) { u.explained, u.reason = now, reason }

// refused notes that a limit turned n things away. An app at such a limit is
// often there at every look, so what follows within mergeFor belongs to the same
// event, or it would push the others out. Not across a start of the app: whoever
// has just deployed wants to know whether it still happens.
func (u *watched) refused(now time.Time, kind string, n int64) {
	for i := len(u.Events) - 1; i >= 0; i-- {
		e := &u.Events[i]
		if e.Kind != kind {
			continue
		}
		if now.Sub(time.Unix(e.At, 0)) >= mergeFor || e.At <= u.Began {
			break
		}
		if kind != "connections" { // its value is the limit
			e.Value += n
		}
		return
	}
	if kind == "connections" {
		n = maxConnections
	}
	u.add(now, kind, n)
}

func (u *watched) add(now time.Time, kind string, value int64) {
	u.Events = append(u.Events, Event{now.Unix(), kind, value})
	if len(u.Events) > keptEvents {
		u.Events = u.Events[len(u.Events)-keptEvents:]
	}
	if u.Counts == nil {
		u.Counts = map[string]int{}
	}
	u.Counts[kind]++
}

type appUse struct {
	Name       string  `json:"name"`
	Owner      int     `json:"owner"`
	Limits     Limits  `json:"limits"`
	Set        Limits  `json:"set"`
	Memory     int64   `json:"memory"`
	MemoryPeak int64   `json:"memory_peak"`
	MilliCPU   int64   `json:"milli_cpu"`
	HeldBack   float64 `json:"held_back"`
	IOWait     float64 `json:"io_wait"`
	Data       int64   `json:"data"`
	Disk       int64   `json:"disk"`
	Crashed    bool    `json:"crashed"`
	Events     []Event `json:"events"`
}

type ownerUse struct {
	Owner  int         `json:"owner"`
	Limits OwnerLimits `json:"limits"`
	Set    OwnerLimits `json:"set"`
	Memory int64       `json:"memory"`
	Disk   int64       `json:"disk"`
}

type report struct {
	At       int64      `json:"at"`
	Enforced []string   `json:"enforced"`
	Apps     []appUse   `json:"apps"`
	Owners   []ownerUse `json:"owners"`
	Group    m          `json:"group"`
}

// enforced are the limits that hold today.
var enforced = []string{"memory", "cpu", "pids", "data", "owner_memory", "server_memory", "crashes", "disk", "disk_speed",
	"network", "connections", "requests", "output"}

func (w *Worker) report() (*report, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.looked.IsZero() {
		return nil, refuse(http.StatusServiceUnavailable, "the worker hasn't looked yet")
	}
	r := &report{At: w.looked.Unix(), Enforced: enforced, Apps: w.usage(), Owners: []ownerUse{}, Group: m{
		"memory": memoryOf(w.allDir()),
		"high":   number64(filepath.Join(w.allDir(), "memory.high")),
		"max":    number64(filepath.Join(w.allDir(), "memory.max")),
	}}
	all := map[int]*ownerUse{}
	for _, a := range r.Apps {
		if a.Owner == 0 {
			continue
		}
		o := all[a.Owner]
		if o == nil {
			set := w.owners[a.Owner]
			o = &ownerUse{Owner: a.Owner, Limits: set.orDefault(w.cfg.DefaultOwner), Set: set}
			all[a.Owner] = o
		}
		o.Memory += a.Memory
		o.Disk += a.Disk
	}
	for _, o := range all {
		o.Disk += w.trash[(&App{Owner: o.Owner}).group()]
		r.Owners = append(r.Owners, *o)
	}
	sort.Slice(r.Owners, func(i, j int) bool { return r.Owners[i].Owner < r.Owners[j].Owner })
	return r, nil
}

// useMetrics writes a fixed number of series for each app: thirteen, whatever it
// does, and three more once it has been live. Call it with w.mu held.
func (w *Worker) useMetrics(out io.Writer) {
	gauge := func(name, kind, help string, value func(*entry) float64) {
		fmt.Fprintf(out, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
		for app, e := range w.apps {
			fmt.Fprintf(out, "%s{app=%q} %g\n", name, app, value(e))
		}
	}
	gauge("apps_app_memory_bytes", "gauge", "Memory that an app uses.", func(e *entry) float64 { return float64(e.use.memory) })
	gauge("apps_app_cpu_seconds_total", "counter", "CPU time that an app has used since the VM started.", func(e *entry) float64 { return e.use.cpu })
	gauge("apps_app_cpu_held_back_seconds_total", "counter", "Time in which all of an app waited for the CPU.", func(e *entry) float64 { return e.use.held })
	gauge("apps_app_io_waiting_seconds_total", "counter", "Time in which some of an app waited for the disk.", func(e *entry) float64 { return e.use.io })
	gauge("apps_app_data_bytes", "gauge", "Size of an app's data.", func(e *entry) float64 { return float64(e.use.data) })
	gauge("apps_app_disk_bytes", "gauge", "Data, copies and images of an app.", func(e *entry) float64 { return float64(e.app.disk(w.used)) })
	fmt.Fprintln(out, "# HELP apps_app_limit_events_total Limits that an app hit, and its deaths.\n# TYPE apps_app_limit_events_total counter")
	for app, e := range w.apps {
		reasons := map[string]int{"memory": 0, "pids": 0, "exited": 0, "other": 0}
		for kind, n := range e.use.Counts {
			switch kind {
			case "memory", "owner_memory", "server_memory":
				reasons["memory"] += n
			case "pids", "exited":
				reasons[kind] += n
			default:
				reasons["other"] += n
			}
		}
		for _, reason := range slices.Sorted(maps.Keys(reasons)) {
			fmt.Fprintf(out, "apps_app_limit_events_total{app=%q,reason=%q} %d\n", app, reason, reasons[reason])
		}
	}
	gauge("apps_app_build_seconds_total", "counter", "Time that an app's good builds took together, without waiting for others.", func(e *entry) float64 { return e.app.Builds.Seconds })
	fmt.Fprintln(out, "# HELP apps_app_builds_total Builds of an app.\n# TYPE apps_app_builds_total counter")
	for app, e := range w.apps {
		fmt.Fprintf(out, "apps_app_builds_total{app=%q,result=\"good\"} %d\napps_app_builds_total{app=%q,result=\"failed\"} %d\n", app, e.app.Builds.Good, app, e.app.Builds.Failed)
	}
	fmt.Fprintln(out, "# HELP apps_app_last_deployment_seconds Parts of the last deployment that went live: waiting for other builds, the build, and the start.\n# TYPE apps_app_last_deployment_seconds gauge")
	for app, e := range w.apps {
		if t := e.app.Builds.Last; t != nil {
			for _, p := range []struct {
				name    string
				seconds float64
			}{{"wait", t.Wait}, {"build", t.Build}, {"start", t.Start}} {
				fmt.Fprintf(out, "apps_app_last_deployment_seconds{app=%q,phase=%q} %g\n", app, p.name, p.seconds)
			}
		}
	}
	fmt.Fprintf(out, "# HELP apps_memory_bytes Memory that all apps use together.\n# TYPE apps_memory_bytes gauge\napps_memory_bytes %d\n", memoryOf(w.allDir()))
	fmt.Fprintf(out, "# HELP apps_memory_max_bytes Their ceiling, 0 for none.\n# TYPE apps_memory_max_bytes gauge\napps_memory_max_bytes %d\n",
		number64(filepath.Join(w.allDir(), "memory.max")))
}

// usage of each app, by name. Call it with w.mu held.
func (w *Worker) usage() []appUse {
	all := []appUse{}
	for _, e := range w.apps {
		a, u := &e.app, &e.use
		s := appUse{Name: a.Name, Owner: a.Owner, Limits: a.limits(w.cfg.DefaultLimits), Memory: u.memory, MemoryPeak: u.memory,
			MilliCPU: u.milliCPU, Data: u.data, Disk: a.disk(w.used), Crashed: a.Crashed, Events: append([]Event{}, u.Events...)}
		if a.Set != nil {
			s.Set = *a.Set
		}
		var held, waited float64
		for _, l := range u.looks {
			s.MemoryPeak = max(s.MemoryPeak, l.memory)
			held += l.held
			waited += l.io
		}
		s.HeldBack, s.IOWait = share(held), share(waited)
		all = append(all, s)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all
}

func share(seconds float64) float64 {
	return math.Round(min(1, seconds/time.Hour.Seconds())*1000) / 1000
}

// disk is what the app takes on the disks: its data, the copies of it, and its
// images, each counted whole although they may share layers.
func (a *App) disk(used map[int]int64) int64 {
	n := used[a.Project] + used[copiesTop+a.Project]
	for _, v := range a.Versions {
		n += v.Size
	}
	return n
}

// field is a number from a file of "name number" lines, or 0.
func field(file, name string) int64 {
	b, _ := os.ReadFile(file)
	return fieldIn(string(b), name)
}

func fieldIn(text, name string) int64 {
	for line := range strings.Lines(text) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok && k == name {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

// memoryOf is what a group uses, without the files that the kernel keeps in
// memory only for as long as there is room.
func memoryOf(dir string) int64 {
	_, used, _ := memoryIn(dir)
	return used
}

// memoryIn also tells all that a group has, and how much of it the kernel can't
// say yet what it is. All of it is from one reading.
func memoryIn(dir string) (total, used, uncounted int64) {
	total = number64(filepath.Join(dir, "memory.current"))
	b, _ := os.ReadFile(filepath.Join(dir, "memory.stat"))
	stat := string(b)
	used = max(0, total-fieldIn(stat, "active_file")-fieldIn(stat, "inactive_file")-fieldIn(stat, "slab_reclaimable"))
	uncounted = max(0, total-fieldIn(stat, "anon")-fieldIn(stat, "file")-fieldIn(stat, "kernel")-fieldIn(stat, "sock"))
	return total, used, uncounted
}

// number64 is 0 for "max" and for a file that isn't there.
func number64(file string) int64 {
	b, _ := os.ReadFile(file)
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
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

func full(data int64, l Limits) bool { return data >= l.DataMB<<20-l.DataMB<<20/200 }

// quotaUse maps projects to the bytes they use.
func quotaUse(ctx context.Context, disk string) (map[int]int64, error) {
	out, err := exec.CommandContext(ctx, "xfs_quota", "-x", "-c", "report -p -n -N -b", disk).Output()
	if err != nil {
		return nil, fmt.Errorf("xfs_quota: %w", err)
	}
	used := map[int]int64{}
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		project, err := strconv.Atoi(strings.TrimPrefix(f[0], "#"))
		kib, err2 := strconv.ParseInt(f[1], 10, 64)
		if err == nil && err2 == nil {
			used[project] = kib << 10
		}
	}
	return used, nil
}

type exit struct {
	code    int64
	version string
}

// exits returns the ends of containers that ended by themselves or were
// ended by the kernel, by name. Docker tells of the signals it sends: what ends
// after one of them, the worker stopped.
func exits(ctx context.Context, d *docker.Client, since, until time.Time) (map[string][]exit, error) {
	early := since.Add(-time.Minute) // a stop may take 10 s
	q := url.Values{"since": {stamp(early)}, "until": {stamp(until)}, "filters": {`{"type":["container"],"event":["die","kill"]}`}}
	res, err := d.Do(ctx, http.MethodGet, "/events?"+q.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	exits, stopped := map[string][]exit{}, map[string]bool{}
	dec := json.NewDecoder(res.Body)
	for {
		var e struct {
			Action   string
			TimeNano int64 `json:"timeNano"`
			Actor    struct {
				ID         string
				Attributes map[string]string
			}
		}
		if err := dec.Decode(&e); err == io.EOF {
			return exits, nil
		} else if err != nil {
			return nil, err
		}
		name := e.Actor.Attributes["name"]
		switch {
		case e.Action == "kill":
			stopped[e.Actor.ID] = true
		case !stopped[e.Actor.ID] && e.TimeNano > since.UnixNano() && e.TimeNano <= until.UnixNano():
			code, _ := strconv.ParseInt(e.Actor.Attributes["exitCode"], 10, 64)
			exits[name] = append(exits[name], exit{code, e.Actor.Attributes["apps.version"]})
		}
	}
}

func stamp(t time.Time) string { return fmt.Sprintf("%d.%09d", t.Unix(), t.Nanosecond()) }
