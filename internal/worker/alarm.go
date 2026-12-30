package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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
	parent func(pid string) string // its program, or "" if it is gone
	gvisor map[string]bool
}

func newJudge() *judge {
	return &judge{gvisor: map[string]bool{}, parent: func(pid string) string {
		exe, _ := os.Readlink("/proc/" + pid + "/exe")
		return exe
	}}
}

// Nix builds the worker here, tests and all, as these users. What they run is
// in the build's own directory.
var nixBuilder = regexp.MustCompile(`^30(0(0[1-9]|[1-9]\d)|1\d\d)$`)

// look returns an alarm, or nil if the entry is nothing unusual.
func (j *judge) look(e *auditEntry) *alarmLine {
	text := message(e.Message)
	if e.Transport == "kernel" {
		if strings.HasPrefix(text, "audit: backlog limit exceeded") || strings.HasPrefix(text, "audit: audit_backlog=") {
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
	parent := j.parent(f["ppid"])
	if parent == "" && j.gvisor[f["ppid"]] {
		parent = "runsc"
	}
	if isGVisor(exe) {
		if len(j.gvisor) > 10000 {
			clear(j.gvisor)
		}
		j.gvisor[pid] = true
		if inStore(exe) {
			return nil
		}
	} else {
		delete(j.gvisor, pid)
	}
	fromGVisor, fromShim := isGVisor(parent), strings.HasPrefix(program(parent), "containerd-shim")
	switch {
	case !inStore(exe) && (fromGVisor || fromShim || !nixBuilder.MatchString(f["uid"])):
	case fromGVisor:
	// It starts gVisor by a script, which is what bash runs then. Docker copies it
	// under a name with random letters at the end.
	case fromShim && !(program(exe) == "bash" && scriptRE.MatchString(f["comm"])) && !strings.HasPrefix(program(exe), "containerd-shim"):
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

// isGVisor is true for runsc and for what it brings along. The program that
// runs an app is one of those.
func isGVisor(exe string) bool {
	return program(exe) == "runsc" || filepath.Base(filepath.Dir(exe)) == "gvisor-bin"
}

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
		if _, err := rw.Write(b.Bytes()); err != nil {
			return err
		}
		return http.NewResponseController(rw).Flush()
	}
	alive := func() error {
		mu.Lock()
		defer mu.Unlock()
		return send(alarmLine{Cursor: cursor})
	}
	if alive() != nil {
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

	j := newJudge()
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
	if err := os.WriteFile(copied, b, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(detached(r), drillFor)
	defer cancel()
	cmd := exec.CommandContext(ctx, copied)
	cmd.Args = []string{"true"} // coreutils is one program that goes by this
	return m{"ok": true}, cmd.Run()
}
