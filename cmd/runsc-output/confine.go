package main

import (
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

const (
	// Users that nothing else has: systemd leaves this range alone
	// (systemd.io/UIDS-GIDS).
	firstUser = 0x70000000
	users     = 1 << 27

	prSetNoNewPrivs = 38
	rlimitNproc     = 6
)

// userOf gives each container's limiter a user of its own, by the container's
// ID, so that they can't reach each other.
func userOf(container string) int {
	h := fnv.New32a()
	h.Write([]byte(container))
	return firstUser + int(h.Sum32()%users)
}

// namespaces are the limiter's own, so there is no network, no process and no
// mount of the VM in them once confine is done.
const namespaces = syscall.CLONE_NEWNET | syscall.CLONE_NEWPID | syscall.CLONE_NEWNS | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS

// startWithout starts cmd so that it can never gain privileges. That is a mark on
// a thread, which its children get. This process becomes runsc, so the mark goes
// on a thread that is used for nothing else.
func startWithout(cmd *exec.Cmd) error {
	started := make(chan error)
	go func() {
		runtime.LockOSThread() // for good: the thread ends with this
		if _, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
			started <- fmt.Errorf("giving up new privileges: %w", errno)
			return
		}
		started <- cmd.Start()
	}()
	return <-started
}

// confine gives up all that passing on lines doesn't need. What is read comes
// from the app, so it is done before the first byte. The files that are open
// stay open.
func confine(user int) error {
	if err := isolate(); err != nil {
		return err
	}
	// Go does this for all threads. The last user of 0 takes the capabilities
	// with it.
	if err := syscall.Setgroups(nil); err != nil {
		return fmt.Errorf("leaving the groups: %w", err)
	}
	if err := syscall.Setresgid(user, user, user); err != nil {
		return fmt.Errorf("changing the group: %w", err)
	}
	if err := syscall.Setresuid(user, user, user); err != nil {
		return fmt.Errorf("changing the user: %w", err)
	}
	return nil
}

func isolate() error {
	// An empty directory for a root, which can't be written to. It is mounted
	// over one that always exists, and only this process sees that.
	const over = "/proc"
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("making the mounts private: %w", err)
	}
	const flags = syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC
	if err := syscall.Mount("empty", over, "tmpfs", flags, "size=4k,mode=555"); err != nil {
		return fmt.Errorf("mounting an empty root: %w", err)
	}
	if err := os.Chdir(over); err != nil {
		return err
	}
	if err := syscall.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("changing the root: %w", err)
	}
	if err := syscall.Unmount(".", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("leaving the old root: %w", err)
	}
	if err := os.Chdir("/"); err != nil {
		return err
	}
	for what, most := range map[int]uint64{
		syscall.RLIMIT_FSIZE:  64, // the count
		syscall.RLIMIT_NOFILE: 32,
		syscall.RLIMIT_CORE:   0,
		rlimitNproc:           32, // threads, of this user: Go has about 6 here
	} {
		if err := syscall.Setrlimit(what, &syscall.Rlimit{Cur: most, Max: most}); err != nil {
			return fmt.Errorf("limit %d: %w", what, err)
		}
	}
	return nil
}
