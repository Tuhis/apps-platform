package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The kernel tells the journal which programs start in the VM, and which
// processes it kills for a system call that their filter forbids (see
// nixos/modules/audit.nix). An app's programs aren't among them: they run on
// gVisor's kernel. So a few simple rules tell what has no business here, and the
// publisher hears of it at once, on a stream that it holds open.
//
// Nothing is kept here. The publisher says where in the journal it got to, and
// the rules are applied to what came after. So a crash of either loses nothing.

// Kinds of alarm.
const (
	alarmProgram = "program" // one started that has no business here
	alarmKilled  = "killed"  // a process made a forbidden system call
	alarmLost    = "lost"    // the kernel dropped records, so the others may be missing
)

// alarmLine is one line of the stream: an alarm, or without a kind a sign of
// life. Cursor is what to ask for next time.
type alarmLine struct {
	Kind    string `json:"kind,omitempty"`
	Time    int64  `json:"time,omitempty"` // Unix, in nanoseconds
	Program string `json:"program,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
}

// auditEntry has the fields of a journal entry that the rules look at. Whoever
// writes to the journal can't set those that begin with an underscore.
type auditEntry struct {
	Cursor    string          `json:"__CURSOR"`
	Time      string          `json:"__REALTIME_TIMESTAMP"`
	Transport string          `json:"_TRANSPORT"`
	Type      string          `json:"_AUDIT_TYPE"`
	Message   json.RawMessage `json:"MESSAGE"`
}

const (
	auditSyscall = "1300"
	auditSeccomp = "1326"

	// The rule's key, in nixos/modules/audit.nix. Records of other system calls
	// come too, beside those about a changed firewall for example.
	auditKey = "apps-exec"

	// So that a line stays under the 4 KB that the publisher takes.
	maxAlarmProgram = 512
	maxAlarmDetail  = 1000
)

// judge applies the rules. It remembers which processes are gVisor's, because a
// parent can be gone by the time that its child is looked at.
type judge struct {
	proc   procs
	gvisor map[string]string // when each was started, by its number
}

// procs is what the kernel knows of a process now. All of it is empty for one
// that is gone.
type procs interface {
	program(pid string) string
	cgroup(pid string) string
	born(pid string) string
	all() []string
}

type liveProcs struct{}

func (liveProcs) program(pid string) string {
	exe, _ := os.Readlink("/proc/" + pid + "/exe")
	return exe
}

func (liveProcs) cgroup(pid string) string {
	b, _ := os.ReadFile("/proc/" + pid + "/cgroup")
	return string(b)
}

func (liveProcs) born(pid string) string {
	b, _ := os.ReadFile("/proc/" + pid + "/stat")
	// The name is in parentheses, and can have anything in it.
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(f) < 20 {
		return ""
	}
	return f[19]
}

func (liveProcs) all() []string {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for i, d := range dirs {
		dirs[i] = filepath.Base(d)
	}
	return dirs
}

func newJudge(proc procs) *judge {
	j := &judge{proc: proc, gvisor: map[string]string{}}
	for _, pid := range proc.all() {
		if exe := proc.program(pid); isGVisor(exe) {
			j.remember(pid, exe)
		}
	}
	return j
}

func (j *judge) remember(pid, exe string) {
	if program(exe) == outputLimiter {
		return // it turns into the script that starts gVisor
	}
	if len(j.gvisor) > 1000 {
		maps.DeleteFunc(j.gvisor, func(pid, _ string) bool { return j.proc.born(pid) == "" })
	}
	j.gvisor[pid] = j.proc.born(pid)
}

// Nix builds the worker here, tests and all, as these users. What they run is
// in the build's own directory.
var nixBuilder = regexp.MustCompile(`^30(0(0[1-9]|[1-9]\d)|1\d\d)$`)

// look returns an alarm, or nil if the entry is nothing unusual.
func (j *judge) look(e *auditEntry) *alarmLine {
	text := message(e.Message)
	if e.Transport == "kernel" {
		// The kernel says one of these, or both, whatever the reason.
		if strings.HasPrefix(text, "audit: audit_lost=") || strings.HasPrefix(text, "audit: audit_backlog=") {
			return &alarmLine{Kind: alarmLost, Detail: text}
		}
		return nil
	}
	f := auditFields(text)
	switch {
	case e.Type == auditSeccomp && f["sig"] == "31":
		return &alarmLine{Kind: alarmKilled, Program: f["exe"], Detail: text}
	case e.Type != auditSyscall || f["key"] != auditKey:
		return nil
	}
	exe, pid := f["exe"], f["pid"]
	parent := j.proc.program(f["ppid"])
	if _, ok := j.gvisor[f["ppid"]]; ok && parent == "" {
		parent = "runsc"
	}
	if isGVisor(exe) && inStore(exe) {
		j.remember(pid, exe)
		return nil
	}
	born := j.proc.born(pid) // the numbers are used again
	was := born != "" && j.gvisor[pid] == born
	contained := containerRE.MatchString(j.proc.cgroup(pid))
	shim := strings.HasPrefix(program(parent), "containerd-shim")
	// It starts gVisor by a script, which is what bash runs then. Docker copies it
	// under a name with random letters at the end.
	script := shim && inStore(exe) && program(exe) == "bash" && scriptRE.MatchString(f["comm"])
	// The script turns into gVisor, and then moves to the container. That can
	// happen before the script's record gets here. So this comes after the two
	// above. One that has ended has no program any more, but can have a cgroup.
	if now := j.proc.program(pid); isGVisor(now) || script && now == "" {
		was, contained = false, false
	} else {
		delete(j.gvisor, pid)
	}
	builder := nixBuilder.MatchString(f["uid"])
	switch {
	// If the process is gone too, only the others are left.
	case contained, was, isGVisor(parent):
	case !inStore(exe) && !builder:
	case parent != "" && !inStore(parent) && !builder:
	case shim && !script && !strings.HasPrefix(program(exe), "containerd-shim"):
	default:
		return nil
	}
	return &alarmLine{Kind: alarmProgram, Program: exe, Detail: fmt.Sprintf("parent=%q %s", parent, text)}
}

func inStore(exe string) bool {
	return strings.HasPrefix(exe, "/nix/store/") || strings.HasPrefix(exe, "/run/wrappers/")
}

// program is a program's name without what Nix does to it.
func program(exe string) string {
	name := strings.TrimSuffix(filepath.Base(exe), " (deleted)")
	return strings.TrimSuffix(strings.TrimPrefix(name, "."), "-wrapped")
}

const outputLimiter = "runsc-output"

// isGVisor is true for runsc, for what it brings along, and for what Docker
// starts in its place (cmd/runsc-output). The program that runs an app is one of
// those, and none of them starts anything else.
func isGVisor(exe string) bool {
	name := program(exe)
	return name == "runsc" || name == outputLimiter || filepath.Base(filepath.Dir(exe)) == "gvisor-bin"
}

// Everything in a container's cgroup is gVisor, seen from here.
var containerRE = regexp.MustCompile(`/docker-[0-9a-f]{64}\.scope`)

var scriptRE = regexp.MustCompile(`^runsc(\.[0-9A-Za-z]+)?$`)

// auditFields reads "a=1 comm=\"x\" exe=2F62696E". The kernel writes what a
// process chose either in quotes or, if it has a quote, a space or a control
// character in it, as hexadecimal digits. So nobody can add a field.
func auditFields(text string) map[string]string {
	f := map[string]string{}
	for _, part := range strings.Fields(text) {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		if len(v) >= 2 && v[0] == '"' {
			v = strings.Trim(v, `"`)
		} else if k == "exe" || k == "comm" || k == "key" {
			var b []byte
			if _, err := fmt.Sscanf(v, "%x", &b); err == nil && len(b)*2 == len(v) {
				v = string(b)
			}
		}
		if _, ok := f[k]; !ok {
			f[k] = v
		}
	}
	return f
}

func short(s string, max int) string {
	if len(s) > max {
		s = s[:max]
	}
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f { // six bytes each in JSON
			return '?'
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
}

var cursorRE = regexp.MustCompile(`^[a-z0-9=;]{1,300}$`)

// A publisher that is new here hears of the last minutes.
const alarmsBack = "-10min"

const (
	aliveEvery = 5 * time.Second
	alarmWrite = 20 * time.Second // or the publisher has gone away
	drillFor   = 10 * time.Second
)

// alarms sends what is unusual in the journal after a cursor, and then what
// comes, until either end hangs up.
func (w *Worker) alarms(rw http.ResponseWriter, r *http.Request) {
	from := "--since=" + alarmsBack
	if after := r.URL.Query().Get("after"); after != "" {
		if !cursorRE.MatchString(after) {
			w.fail(rw, r, refuse(http.StatusBadRequest, "bad cursor"))
			return
		}
		from = "--after-cursor=" + after
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", from, "--follow", "--no-tail", "-o", "json", "--all", "--no-pager", "-q",
		"--output-fields=_TRANSPORT,_AUDIT_TYPE,MESSAGE",
		"_AUDIT_TYPE="+auditSyscall, "_AUDIT_TYPE="+auditSeccomp, "+", "_TRANSPORT=kernel")
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		w.fail(rw, r, err)
		return
	}
	defer cmd.Wait()
	defer cancel() // first, or Wait would wait for ever

	rw.Header().Set("Content-Type", "application/x-ndjson")
	var mu sync.Mutex // of what follows
	cursor := ""
	send := func(l alarmLine) error {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(l); err != nil {
			return err
		}
		c := http.NewResponseController(rw)
		if err := c.SetWriteDeadline(time.Now().Add(alarmWrite)); err != nil {
			return err
		}
		if _, err := rw.Write(b.Bytes()); err != nil {
			return err
		}
		return c.Flush()
	}
	alive := func() error {
		mu.Lock()
		defer mu.Unlock()
		return send(alarmLine{Cursor: cursor})
	}
	// The first sign of life comes later, when journalctl has had time to fail.
	if http.NewResponseController(rw).Flush() != nil {
		return
	}
	var beat sync.WaitGroup
	defer beat.Wait() // rw is gone afterwards
	defer cancel()
	beat.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(aliveEvery):
			}
			if alive() != nil {
				cancel()
				return
			}
		}
	})

	j := newJudge(liveProcs{})
	dec := json.NewDecoder(out)
	for {
		var e auditEntry
		if err := dec.Decode(&e); err != nil {
			if ctx.Err() == nil {
				if err != io.EOF {
					w.log.Error("reading the journal for alarms", "err", err)
				} else {
					w.log.Error("journalctl ended while looking for alarms")
				}
			}
			return // the publisher comes back
		}
		l := j.look(&e)
		mu.Lock()
		cursor = e.Cursor
		if l != nil {
			var micros int64
			fmt.Sscan(e.Time, &micros)
			l.Time, l.Cursor = micros*1000, e.Cursor
			l.Program, l.Detail = short(l.Program, maxAlarmProgram), short(l.Detail, maxAlarmDetail)
			err = send(*l)
		}
		mu.Unlock()
		if err != nil {
			return
		}
	}
}

var drillRE = regexp.MustCompile(`^[a-z0-9]{8,64}$`)

// drill starts a harmless program that must raise an alarm: one that isn't from
// the store. The publisher chose the name, and so knows its own drill.
func (w *Worker) drill(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	if !drillRE.MatchString(id) {
		return nil, refuse(http.StatusBadRequest, "bad name")
	}
	path, err := exec.LookPath("true")
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	copied := filepath.Join(dir, "drill-"+id)
	// Whatever starts while the file is open for writing would have it open too,
	// and the kernel wouldn't run it.
	syscall.ForkLock.RLock()
	err = os.WriteFile(copied, b, 0o700)
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(detached(r), drillFor)
	defer cancel()
	cmd := exec.CommandContext(ctx, copied)
	cmd.Args = []string{"true"} // coreutils is one program that goes by this
	return m{"ok": true}, cmd.Run()
}
