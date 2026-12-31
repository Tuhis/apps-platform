package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const store = "/nix/store/abc-x/bin/"

func started(pid, ppid, uid, comm, exe string) *auditEntry {
	text := fmt.Sprintf(`SYSCALL arch=c000003e syscall=59 success=yes exit=0 items=2 ppid=%s pid=%s auid=4294967295 uid=%s gid=0 tty=(none) comm=%s exe=%s subj=unconfined key="apps-exec"`, ppid, pid, uid, comm, exe)
	b, _ := json.Marshal(text)
	return &auditEntry{Transport: "audit", Type: auditSyscall, Message: b}
}

func said(transport, kind, text string) *auditEntry {
	b, _ := json.Marshal(text)
	return &auditEntry{Transport: transport, Type: kind, Message: b}
}

// fakeProcs has the program of each process, and whose numbers begin with 5 is
// in a container.
type fakeProcs map[string]string

func (p fakeProcs) program(pid string) string { return p[pid] }
func (p fakeProcs) all() []string             { return slices.Collect(maps.Keys(p)) }
func (p fakeProcs) born(pid string) string {
	if p[pid] == "" {
		return ""
	}
	return "1" + pid
}
func (p fakeProcs) cgroup(pid string) string {
	if strings.HasPrefix(pid, "5") {
		return "0::/apps.slice/docker-" + strings.Repeat("a1", 32) + ".scope\n"
	}
	return "0::/system.slice/docker.service\n"
}

func TestAlarmRules(t *testing.T) {
	parents := fakeProcs{"1": store + "systemd", "2": store + ".runsc-wrapped", "3": store + "containerd-shim-runc-v2", "4": store + "bash", "5": store + "gvisor-bin/gvisor_sentry", "6": "/run/evil", "7": store + "runsc-output", "52": store + ".runsc-wrapped", "54": store + "bash"}
	for name, c := range map[string]struct {
		e    *auditEntry
		want string // the kind and the program
	}{
		"a service":                             {started("9", "1", "0", `"sshd"`, `"`+store+`sshd"`), ""},
		"a wrapper":                             {started("9", "4", "0", `"sudo"`, `"/run/wrappers/wrappers.x/sudo"`), ""},
		"not from the store":                    {started("9", "4", "0", `"evil"`, `"/run/evil"`), "program /run/evil"},
		"from memory":                           {started("9", "4", "0", `"3"`, "2F6D656D66643A78202864656C6574656429"), "program /memfd:x (deleted)"},
		"a name that pretends":                  {started("9", "4", "0", "7D", "2F746D702F6122206B65793D226E6F6E65"), `program /tmp/a" key="none`},
		"like the store, but isn't":             {started("9", "4", "0", `"x"`, `"/nix/stores/x"`), "program /nix/stores/x"},
		"a build by Nix":                        {started("9", "4", "30001", `"worker.test"`, `"/build/worker.test"`), ""},
		"the same below gVisor":                 {started("9", "2", "30001", `"x"`, `"/build/worker.test"`), "program /build/worker.test"},
		"an ordinary user":                      {started("9", "4", "1000", `"x"`, `"/home/x"`), "program /home/x"},
		"gVisor's script":                       {started("9", "3", "0", `"runsc"`, `"`+store+`bash"`), ""},
		"gVisor's script, as a copy":            {started("9", "3", "0", `"runsc.370XKJX28"`, `"`+store+`bash"`), ""},
		"what gVisor brings along":              {started("9", "2", "0", `"gvisor_sentry"`, `"`+store+`gvisor-bin/gvisor_sentry"`), ""},
		"a shell below its sandbox":             {started("9", "5", "0", `"sh"`, `"`+store+`bash"`), "program " + store + "bash"},
		"the same from elsewhere":               {started("9", "5", "0", `"x"`, `"/tmp/gvisor-bin/x"`), "program /tmp/gvisor-bin/x"},
		"what Docker starts as its runtime":     {started("9", "3", "0", `"runsc-output"`, `"`+store+`runsc-output"`), ""},
		"what limits an app's output":           {started("9", "7", "0", `"runsc-output"`, `"`+store+`runsc-output"`), ""},
		"the same, when gVisor runs":            {started("9", "2", "0", `"runsc-output"`, `"`+store+`runsc-output"`), ""},
		"its next step, gVisor's script":        {started("10", "3", "0", `"runsc"`, `"`+store+`bash"`), ""},
		"the same, from before the worker":      {started("11", "3", "0", `"runsc"`, `"`+store+`bash"`), ""},
		"it turns into a shell":                 {started("10", "3", "0", `"sh"`, `"`+store+`bash"`), "program " + store + "bash"},
		"a shell below that":                    {started("9", "7", "0", `"sh"`, `"`+store+`bash"`), "program " + store + "bash"},
		"the same from outside the store":       {started("9", "3", "0", `"runsc-output"`, `"/tmp/runsc-output"`), "program /tmp/runsc-output"},
		"gVisor":                                {started("9", "4", "0", `"runsc"`, `"`+store+`.runsc-wrapped"`), ""},
		"gVisor by itself":                      {started("9", "2", "0", `"exe"`, `"`+store+`.runsc-wrapped"`), ""},
		"the shim by itself":                    {started("9", "3", "0", `"containerd-shim"`, `"`+store+`containerd-shim-runc-v2"`), ""},
		"a shell below gVisor":                  {started("9", "2", "0", `"runsc"`, `"`+store+`bash"`), "program " + store + "bash"},
		"a shell below the shim":                {started("9", "3", "0", `"bash"`, `"`+store+`bash"`), "program " + store + "bash"},
		"a gVisor from elsewhere":               {started("9", "4", "0", `"runsc"`, `"/tmp/runsc"`), "program /tmp/runsc"},
		"below a gVisor that is gone":           {started("9", "77", "0", `"id"`, `"`+store+`id"`), "program " + store + "id"},
		"below one that was there before":       {started("9", "88", "0", `"id"`, `"`+store+`id"`), "program " + store + "id"},
		"in a container, below nothing":         {started("51", "78", "0", `"id"`, `"`+store+`id"`), "program " + store + "id"},
		"the same as a build by Nix":            {started("51", "78", "30001", `"x"`, `"/build/x"`), "program /build/x"},
		"the same under gVisor's name":          {started("54", "3", "0", `"runsc"`, `"`+store+`bash"`), "program " + store + "bash"},
		"the script of a gVisor that has ended": {started("51", "3", "0", `"runsc"`, `"`+store+`bash"`), ""},
		"a shell that has ended":                {started("51", "3", "0", `"sh"`, `"`+store+`bash"`), "program " + store + "bash"},
		"the same, not below the shim":          {started("51", "4", "0", `"runsc"`, `"`+store+`bash"`), "program " + store + "bash"},
		"the script of what is gVisor by now":   {started("52", "4", "0", `"runsc"`, `"`+store+`bash"`), ""},
		"gVisor in a container":                 {started("51", "3", "0", `"exe"`, `"`+store+`gvisor-bin/gvisor_sentry"`), ""},
		"below one from elsewhere":              {started("9", "6", "0", `"sh"`, `"`+store+`bash"`), "program " + store + "bash"},
		"gVisor turns into another":             {started("8", "1", "0", `"sh"`, `"`+store+`bash"`), "program " + store + "bash"},
		"below something else that's gone":      {started("9", "78", "0", `"id"`, `"`+store+`id"`), ""},
		"another call":                          {said("audit", auditSyscall, `SYSCALL syscall=44 ppid=1 pid=9 uid=0 comm="x" exe="/run/x" key=(null)`), ""},
		"killed":                                {said("audit", auditSeccomp, `SECCOMP auid=1 uid=0 pid=9 comm="exe" exe="`+store+`.runsc-wrapped" sig=31 arch=c000003e syscall=163 code=0x80000000`), "killed " + store + ".runsc-wrapped"},
		"only logged":                           {said("audit", auditSeccomp, `SECCOMP uid=0 pid=9 comm="x" exe="/x" sig=0 syscall=163`), ""},
		"records lost":                          {said("kernel", "", "audit: audit_lost=3 audit_rate_limit=0 audit_backlog_limit=8192"), "lost "},
		"the kernel says something else":        {said("kernel", "", "Memory cgroup out of memory"), ""},
	} {
		parents["8"] = store + ".runsc-wrapped"
		parents["88"] = store + "gvisor-bin/gvisor_sentry"
		parents["11"] = store + "runsc-output"
		j := newJudge(parents)
		delete(parents, "88")
		parents["10"], parents["11"] = store+"bash", store+"bash"
		j.look(started("10", "3", "0", `"runsc-output"`, `"`+store+`runsc-output"`))
		parents["8"] = store + "bash"
		j.look(started("77", "3", "0", `"runsc"`, `"`+store+`.runsc-wrapped"`))
		got := ""
		if l := j.look(c.e); l != nil {
			got = l.Kind + " " + l.Program
		}
		if got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestAlarmStream(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	w, _, _ := testWorker(t, nil)
	bin := os.Getenv("PATH")
	entry := func(cursor string, e *auditEntry) string {
		e.Cursor, e.Time = cursor, "1700000000000001"
		b, _ := json.Marshal(e)
		return "echo '" + string(b) + "'\n"
	}
	script := "#!/bin/sh\necho \"$@\" >> " + bin + "/args\n" +
		entry("s=1;i=1", started("9", "1", "0", `"id"`, `"`+store+`id"`)) +
		entry("s=1;i=2", started("9", "1", "0", `"evil"`, strings.Repeat("0122", 1500))) +
		"exec " + sleep + " 100\n" // as journalctl waits
	if err := os.WriteFile(filepath.Join(bin, "journalctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(w.Handler())
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	get := func(after string) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, "GET", s.URL+"/v1/alarms?after="+url.QueryEscape(after), nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := get("s=1;i=0")
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	next := func() (l alarmLine) {
		if !lines.Scan() || len(lines.Bytes()) > 4<<10 || json.Unmarshal(lines.Bytes(), &l) != nil {
			t.Fatalf("%q %v", lines.Text(), lines.Err())
		}
		return l
	}
	if l := next(); l.Kind != alarmProgram || l.Cursor != "s=1;i=2" || l.Time != 1700000000000001000 || len(l.Program) != maxAlarmProgram {
		t.Errorf("%+v", l)
	}
	if l := next(); l != (alarmLine{Cursor: "s=1;i=2"}) {
		t.Errorf("not a sign of life: %+v", l)
	}
	if args, _ := os.ReadFile(bin + "/args"); !strings.Contains(string(args), "--after-cursor=s=1;i=0 --follow") {
		t.Errorf("%s", args)
	}
	// One that doesn't work gives no sign of life.
	os.WriteFile(filepath.Join(bin, "journalctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	if b, err := io.ReadAll(get("").Body); err != nil || len(b) > 0 {
		t.Errorf("%q %v", b, err)
	}
	for _, bad := range []string{"--file=/etc/shadow", "s=1 --file", strings.Repeat("1", 400)} {
		if res := get(bad); res.StatusCode != 400 {
			t.Errorf("%s: %s", bad, res.Status)
		}
	}
}

// What the worker starts at the same moment gets a copy of every file that is
// open, until it runs. A program that somebody has open for writing can't start.
func TestDrillWhileOtherProgramsStart(t *testing.T) {
	w := &Worker{}
	var others sync.WaitGroup
	defer others.Wait()
	done := make(chan struct{})
	defer close(done)
	for range 4 {
		others.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					exec.Command("true").Run()
				}
			}
		})
	}
	for i := range 100 {
		r := httptest.NewRequest("POST", "/", nil)
		r.SetPathValue("id", fmt.Sprintf("%016d", i))
		if _, err := w.drill(nil, r); err != nil {
			t.Fatalf("drill %d: %v", i, err)
		}
	}
}
