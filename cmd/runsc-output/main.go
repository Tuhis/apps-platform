// runsc-output is what Docker starts as its runtime: gVisor's runsc, with a
// budget for what the container prints.
//
// Docker reads all that a container prints, whatever it does with it afterwards,
// and Docker is shared. So the budget has to be kept before Docker. For each new
// container this puts a process of its own between the sandbox and Docker, which
// reads at a limited speed, passes on what the budget has room for, and counts
// the rest. It belongs to the container: neither a restart of Docker nor one of
// the worker touches it.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Set when it is built (nixos/packages.nix).
var runsc = "runsc"

const (
	// Where the worker finds how many lines were left out, in a file for each app.
	countDir = "/run/apps-output"

	// Annotations are set by whoever starts the container, never by its image.
	// A container without them has the budget, and no count.
	appAnnotation   = "apps.output.app"
	wholeAnnotation = "apps.output.whole"

	// Links here that lead to a link into the store keep that from Nix's garbage
	// collection. Nix removes them once they lead nowhere.
	storeRoots = "/nix/var/nix/gcroots/auto"

	limiter = "limit-output"
	ready   = "ready"
)

func main() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == limiter {
		limitOutput(args[1])
		return
	}
	if bundle := option(args, "create", "bundle"); bundle != "" {
		if err := interpose(bundle); err != nil {
			fail(args, err)
		}
	}
	// systrap is the platform gVisor recommends inside a VM, and needs no nested
	// virtualisation. It isn't among Docker's runtimeArgs, because for those
	// Docker writes a script that is gone when Docker starts with another one,
	// and the containers that run then still need it.
	fail(args, syscall.Exec(runsc, append([]string{"runsc", "--platform=systrap"}, args...), os.Environ()))
}

// fail ends this. Docker shows the last error in the log that it named, as it
// does with runsc's.
func fail(args []string, err error) {
	fmt.Fprintln(os.Stderr, "runsc-output:", err)
	if log := option(args, "", "log"); log != "" {
		if f, openErr := os.OpenFile(log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644); openErr == nil {
			json.NewEncoder(f).Encode(map[string]string{"level": "error", "msg": "runsc-output: " + err.Error()})
			f.Close()
		}
	}
	os.Exit(1)
}

// option returns the value of --name, which comes after command if there is one.
func option(args []string, command, name string) string {
	seen := command == ""
	for i, a := range args {
		if a == command {
			seen = true
		}
		if value, ok := strings.CutPrefix(a, "--"+name+"="); seen && ok {
			return value
		}
		if seen && a == "--"+name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// interpose starts the limiter and makes stdout and stderr lead to it.
func interpose(bundle string) error {
	b, err := os.ReadFile(filepath.Join(bundle, "config.json"))
	if err != nil {
		return err
	}
	var spec struct {
		Process     struct{ Terminal bool }
		Annotations map[string]string
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		return err
	}
	if spec.Process.Terminal || spec.Annotations[wholeAnnotation] != "" {
		return nil
	}
	count, err := countFile(spec.Annotations[appAnnotation])
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	keep(self, bundle, storeRoots)
	outR, outW, err := os.Pipe()
	if err != nil {
		return err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		return err
	}
	stateR, stateW, err := os.Pipe()
	if err != nil {
		return err
	}
	// The bundle's name is the container's ID.
	cmd := exec.Command(self, limiter, strconv.Itoa(userOf(filepath.Base(bundle))))
	cmd.Dir = "/"
	cmd.Env = []string{"GOMAXPROCS=1"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = outR, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{errR, count, stateW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Cloneflags: namespaces}
	if err := startWithout(cmd); err != nil {
		return err
	}
	stateW.Close()
	if state, err := io.ReadAll(stateR); err != nil || string(state) != ready {
		cmd.Process.Kill()
		return fmt.Errorf("the output limiter didn't start: %s", state)
	}
	if err := syscall.Dup3(int(outW.Fd()), 1, 0); err != nil {
		return err
	}
	return syscall.Dup3(int(errW.Fd()), 2, 0)
}

// keep has Nix keep this program, and with it the gVisor that it starts, for as
// long as the container is there: Docker controls it with both. The bundle goes
// with the container. A container is worth more than this, so it starts anyway if
// this fails.
func keep(self, bundle, roots string) {
	link := filepath.Join(bundle, "runtime-in-store")
	root := filepath.Join(roots, "container-"+filepath.Base(bundle))
	os.MkdirAll(roots, 0o755)
	for path, target := range map[string]string{link: self, root: link} {
		os.Remove(path)
		os.Symlink(target, path)
	}
}

func countFile(app string) (*os.File, error) {
	if app == "" {
		return os.OpenFile(os.DevNull, os.O_RDWR, 0)
	}
	if app != filepath.Base(app) || app[0] == '.' {
		return nil, fmt.Errorf("bad app name %q", app)
	}
	if err := os.MkdirAll(countDir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(countDir, app), os.O_RDWR|os.O_CREATE, 0o600)
}
