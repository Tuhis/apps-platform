// Package release installs releases of the home worker, and takes back one that doesn't
// work (docs/20-home-apps.md, "Signed releases"). It is not in the home worker that
// runs, which can't write to where programs are.
//
// Each version has a directory with all that belongs to it: the programs, systemd's units
// and Go's image. The link `current` says which one runs, and `proven` which one has shown
// that it works. They differ only while a new one is on trial, and then the proven one
// judges it: also after the power was cut in the middle.
package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/homeworker"
)

type Updater struct {
	Lib    string // has the versions
	Bin    string // the command
	Units  string // systemd's directory
	Dir    string // of the home worker
	Config string // the owner's file
	Socket string // the home worker's
	Tags   string // the address of GitHub's list of versions
	Files  string // what a version's files are below, up to the version
	Arch   string
	Within time.Duration // a new version answers, and is connected if the one before was
	Say    func(string)

	// The tests have others.
	systemctl func(ctx context.Context, args ...string) error
	command   func(ctx context.Context, name string, out io.Writer) error
	wait      time.Duration // between two looks
	idle      time.Duration // it waits for builds to end
	program   string        // this one's file
	become    func(program string) error
}

// For those that the program has as they are.
const (
	repo         = "Tuhis/apps-platform"
	DefaultTags  = "https://api.github.com/repos/" + repo + "/git/matching-refs/tags/home-worker/v"
	DefaultFiles = "https://github.com/" + repo + "/releases/download/home-worker/v"

	current = "current"
	proven  = "proven"

	againAfter = 24 * time.Hour   // a version that failed is tried
	checkTakes = 15 * time.Minute // at most
)

func New(u Updater) *Updater {
	u.wait, u.idle = 2*time.Second, time.Hour
	u.program = "/proc/self/exe"
	u.become = func(program string) error { return syscall.Exec(program, os.Args, os.Environ()) }
	u.systemctl = func(ctx context.Context, args ...string) error {
		if out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %w: %.500s", strings.Join(args, " "), err, out)
		}
		return nil
	}
	u.command = func(ctx context.Context, name string, out io.Writer) error {
		return homeworker.Command(ctx, u.Socket, name, nil, out)
	}
	return &u
}

// kept is what is remembered from one look for updates to the next. The home worker reads
// what its owner should know of it.
type kept struct {
	homeworker.Update
	Failed string     `json:"failed,omitempty"` // a version that was taken back
	At     time.Time  `json:"at,omitzero"`      // then
	Trial  *abilities `json:"trial,omitempty"`  // what the one that runs must do as well as the one before
}

// abilities are what a home worker shows that it can do.
type abilities struct {
	Connected bool `json:"connected"`
	Builds    bool `json:"builds"`
}

func (u *Updater) file() string { return filepath.Join(u.Dir, homeworker.UpdateFile) }

func (u *Updater) link(name string) string {
	to, _ := os.Readlink(filepath.Join(u.Lib, name))
	return to
}
func (u *Updater) proven() string { return u.link(proven) }

// point changes a link in one step.
func (u *Updater) point(name, version string) error {
	tmp := filepath.Join(u.Lib, ".link")
	return errors.Join(os.RemoveAll(tmp), os.Symlink(version, tmp), os.Rename(tmp, filepath.Join(u.Lib, name)), files.SyncDir(u.Lib))
}

// alone lets one command at a time change what is installed.
func (u *Updater) alone() (release func(), err error) {
	if err := os.MkdirAll(u.Lib, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(u.Lib, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("an update or a removal is going on already")
	}
	return func() { f.Close() }, nil
}

// Update installs the newest version, if it is higher than the one here. automatic is
// what the timer says: then the owner's file is asked first.
func (u *Updater) Update(ctx context.Context, automatic bool) error {
	release, err := u.alone()
	if err != nil {
		return err
	}
	defer release()
	own := u.proven()
	if own == "" {
		return errors.New("this home worker wasn't installed from a release, so it can't be updated")
	}
	k := &kept{}
	if err := files.ReadJSON(u.file(), k); err != nil && !errors.Is(err, os.ErrNotExist) {
		u.Say("Forgetting what is damaged: " + err.Error())
		k = &kept{}
	}
	if on := u.link(current); on != own {
		// The command of that name is then the one on trial, which doesn't judge itself.
		judge := filepath.Join(u.Lib, own, "apps-home")
		this, err := os.Stat(u.program)
		if err != nil {
			return err
		}
		if its, err := os.Stat(judge); err != nil {
			return err
		} else if !os.SameFile(this, its) {
			return u.become(judge)
		}
		u.Say("Version " + on + " was on trial when this computer was stopped. It goes on.")
		// It may have worked for hours by now.
		if err := u.untilIdle(ctx); err != nil {
			return err
		}
		return u.trial(ctx, k, on)
	}
	// If the power was cut while a version was taken back, it may still run.
	if a, err := u.about(ctx); err == nil && a.Version != own {
		if err := u.start(ctx, own); err != nil {
			return err
		}
	}
	version, err := u.newest(ctx)
	if err != nil {
		return err
	}
	k.Waiting = ""
	if !higher(version, own) {
		k.Update, k.Failed = homeworker.Update{}, ""
		u.Say("Version " + own + " is the newest.")
		return files.WriteJSON(u.file(), k)
	}
	if automatic {
		c, err := homeworker.ReadConfig(u.Config)
		if err != nil {
			return err // a mistake in it could hide that updates are off
		}
		if !c.Updates {
			k.Waiting = version
			u.Say("Version " + version + " waits, as updates are turned off in " + u.Config + ".")
			return files.WriteJSON(u.file(), k)
		}
		if since := time.Since(k.At); k.Failed == version && since >= 0 && since < againAfter {
			u.Say("Version " + version + " failed less than a day ago.")
			return nil
		}
	}
	u.Say("Downloading version " + version + ".")
	if err := u.fetch(ctx, version, filepath.Join(u.Lib, own, "apps-home-verify")); err != nil {
		if ctx.Err() == nil {
			k.Problem = fmt.Sprintf("%s wasn't installed: %.300v", version, err)
			err = errors.Join(err, files.WriteJSON(u.file(), k))
		}
		return err
	}
	// It has to do what this one does now, and no more: one that can't connect because the
	// platform is away isn't worse, and one that is broken here may be mended by it.
	k.Trial = u.abilities(ctx)
	if err := u.untilIdle(ctx); err != nil {
		return errors.Join(err, u.tidy())
	}
	if err := files.WriteJSON(u.file(), k); err != nil {
		return err
	}
	u.Say("Starting version " + version + ". Apps go on meanwhile.")
	return u.trial(ctx, k, version)
}

// trial starts a version, and decides which one stays.
func (u *Updater) trial(ctx context.Context, k *kept, version string) error {
	own := u.proven()
	needs := k.Trial
	if needs == nil {
		needs = &abilities{}
	}
	err := u.start(ctx, version)
	if err == nil {
		err = u.works(ctx, version, needs)
	}
	if ctx.Err() != nil {
		return ctx.Err() // this computer stops. The trial goes on after that
	}
	k.Trial = nil
	if err != nil {
		u.Say("Version " + version + " doesn't work here, so " + own + " comes back: " + err.Error())
		if back := u.start(ctx, own); back != nil {
			return errors.Join(err, back)
		}
		k.Failed, k.At, k.Problem = version, time.Now(), fmt.Sprintf("%s was taken back: %.300v", version, err)
		return errors.Join(fmt.Errorf("version %s was taken back: %w", version, err), files.WriteJSON(u.file(), k), u.tidy())
	}
	if err := u.point(proven, version); err != nil {
		return err
	}
	*k = kept{}
	u.Say("Version " + version + " is installed.")
	return errors.Join(files.WriteJSON(u.file(), k), u.tidy())
}

// start runs a version, with its own units.
func (u *Updater) start(ctx context.Context, version string) error {
	for _, name := range contents {
		if !strings.Contains(name, ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(u.Lib, version, name))
		if err != nil {
			return err
		}
		if err := files.WriteFile(filepath.Join(u.Units, name), b, 0o644); err != nil {
			return err
		}
	}
	return errors.Join(u.point(current, version), u.systemctl(ctx, "daemon-reload"), u.systemctl(ctx, "restart", "apps-home.service"))
}

func (u *Updater) about(ctx context.Context) (*homeworker.About, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := u.command(ctx, "about", &out); err != nil {
		return nil, err
	}
	a := &homeworker.About{}
	return a, json.Unmarshal(out.Bytes(), a)
}

// check has the home worker build a small image.
func (u *Updater) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkTakes)
	defer cancel()
	return u.command(ctx, "check", io.Discard)
}

func (u *Updater) abilities(ctx context.Context) *abilities {
	a, err := u.about(ctx)
	if err != nil {
		return &abilities{}
	}
	return &abilities{Connected: a.Connected, Builds: u.check(ctx) == nil}
}

// works waits until the version that was started does what it has to.
func (u *Updater) works(ctx context.Context, version string, needs *abilities) error {
	if err := u.answers(ctx, version, needs.Connected); err != nil {
		return err
	}
	if !needs.Builds {
		return nil
	}
	err := u.check(ctx)
	if err != nil && ctx.Err() == nil { // a download may have failed by chance
		u.sleep(ctx, 15*u.wait)
		err = u.check(ctx)
	}
	if err != nil {
		return fmt.Errorf("it can't build: %w", err)
	}
	// It may have ended meanwhile.
	return u.answers(ctx, version, needs.Connected)
}

func (u *Updater) answers(ctx context.Context, version string, connected bool) error {
	end := time.Now().Add(u.Within)
	for {
		a, err := u.about(ctx)
		switch {
		case err != nil:
		case a.Version != version:
			err = fmt.Errorf("version %s runs, and not %s", a.Version, version)
		case connected && !a.Connected:
			err = errors.New("it doesn't connect to the platform")
		default:
			return nil
		}
		if time.Now().After(end) {
			return err
		}
		if u.sleep(ctx, u.wait); ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (u *Updater) untilIdle(ctx context.Context) error {
	for end := time.Now().Add(u.idle); ; {
		if a, err := u.about(ctx); err != nil || !a.Busy {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("apps were being built all the time. It is tried again later")
		}
		if u.sleep(ctx, u.wait); ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (u *Updater) sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// tidy removes the versions that nothing points to.
func (u *Updater) tidy() error {
	all, err := os.ReadDir(u.Lib)
	for _, d := range all {
		if versionRE.MatchString(d.Name()) && d.Name() != u.proven() && d.Name() != u.link(current) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(u.Lib, d.Name())))
		}
	}
	return err
}
