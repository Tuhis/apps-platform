package main

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv("TEST_ISOLATE"); dir != "" {
		tryOut(dir)
		return
	}
	os.Exit(m.Run())
}

// tryOut says what works before isolate and after it.
func tryOut(dir string) {
	signal.Ignore(syscall.SIGXFSZ)
	self, _ := os.Executable()
	kept := os.NewFile(3, "kept")
	what := map[string]func() error{
		"open a file": func() error {
			f, err := os.Open(filepath.Join(dir, "file"))
			f.Close()
			return err
		},
		"create a file": func() error { return os.WriteFile(filepath.Join(dir, "new"), nil, 0o600) },
		"connect to a socket": func() error {
			c, err := net.Dial("unix", filepath.Join(dir, "socket"))
			if err == nil {
				c.Close()
			}
			return err
		},
		"start a program": func() error {
			cmd := exec.Command(self, "-test.list", "^$")
			cmd.Env = []string{"GOMAXPROCS=1"} // not to do all this again
			return cmd.Run()
		},
		"write much":     func() error { _, err := kept.WriteAt(make([]byte, 100), 0); return err },
		"write a little": func() error { _, err := kept.WriteAt(make([]byte, 20), 0); return err },
	}
	works := map[string][2]bool{}
	try := func(i int) {
		for name, f := range what {
			w := works[name]
			w[i] = f() == nil
			works[name] = w
		}
	}
	try(0)
	if err := isolate(); err != nil {
		json.NewEncoder(os.Stdout).Encode(err.Error())
		os.Exit(1)
	}
	try(1)
	json.NewEncoder(os.Stdout).Encode(works)
}

// As root of a user namespace, so that the test needs no root. Changing the
// user is tested in network-limits.nix.
func TestIsolate(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "file"), nil, 0o600)
	l, err := net.Listen("unix", filepath.Join(dir, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	kept, err := os.Create(filepath.Join(dir, "kept"))
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{"TEST_ISOLATE=" + dir, "GOMAXPROCS=1"}
	cmd.ExtraFiles = []*os.File{kept}
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: namespaces | syscall.CLONE_NEWUSER,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.Output()
	if len(out) == 0 || strings.Contains(string(out), "making the mounts private: permission denied") {
		t.Skipf("no use of user namespaces here: %v %s", err, out) // as on GitHub's runners
	}
	var works map[string][2]bool
	if json.Unmarshal(out, &works) != nil {
		t.Fatalf("%s", out)
	}
	for name, got := range works {
		if want := [2]bool{true, name == "write a little"}; got != want {
			t.Errorf("%s: worked before and after: %v, want %v", name, got, want)
		}
	}
}

// The mark is on what was started, and not on this process.
func TestStartWithout(t *testing.T) {
	const marked = "grep -q 'NoNewPrivs:.1' /proc/self/status"
	already := exec.Command("sh", "-c", marked).Run() == nil
	cmd := exec.Command("sh", "-c", marked)
	if err := startWithout(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Error("it can gain privileges: ", err)
	}
	if already { // as all is in Nix's sandbox
		return
	}
	for range 20 {
		if exec.Command("sh", "-c", marked).Run() == nil {
			t.Fatal("so is what is started otherwise")
		}
	}
}

func TestUserOf(t *testing.T) {
	seen := map[int]bool{}
	for _, id := range []string{"a", "b", "0123456789abcdef", "1123456789abcdef"} {
		u := userOf(id)
		if u < firstUser || u >= firstUser+users || seen[u] || u != userOf(id) {
			t.Errorf("%s has the user %d", id, u)
		}
		seen[u] = true
	}
}
