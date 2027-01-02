package release

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/homeworker"
)

// What makes systemd start them with the computer, as `systemctl enable` would.
var wanted = map[string]string{
	"apps-home.service":      "multi-user.target.wants",
	"apps-home-update.timer": "timers.target.wants",
}

// Install puts the newest version on a computer that has none. verifier came with this
// program.
func (u *Updater) Install(ctx context.Context, verifier string) error {
	for _, c := range [][2]string{{"systemctl", "systemd runs this program, and isn't here"},
		{"docker", "Docker is missing: see https://docs.docker.com/engine/install/"},
		{"nft", "nftables is missing. On Debian, Ubuntu and Raspberry Pi OS: apt install nftables"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			return errors.New(c[1])
		}
	}
	release, err := u.alone()
	if err != nil {
		return err
	}
	defer release()
	if u.proven() != "" {
		return errors.New("it is installed already. `sudo apps-home update` installs the newest version")
	}
	version, err := u.newest(ctx)
	if err != nil {
		return err
	}
	u.Say("Downloading version " + version + ".")
	if err := u.fetch(ctx, version, verifier); err != nil {
		return err
	}
	// Only if there is none: it is its owner's.
	if err := os.MkdirAll(filepath.Dir(u.Config), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(u.Config); errors.Is(err, fs.ErrNotExist) {
		if err := files.WriteFile(u.Config, []byte(homeworker.Example), 0o644); err != nil {
			return err
		}
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(u.Bin), 0o755), os.RemoveAll(u.Bin), os.Symlink(filepath.Join(u.Lib, current, "apps-home"), u.Bin)); err != nil {
		return err
	}
	if err := u.start(ctx, version); err != nil {
		return err
	}
	if err := u.answers(ctx, version, false); err != nil {
		return fmt.Errorf("it doesn't start. `journalctl -u apps-home` says more, and `sudo apps-home uninstall` removes it (%w)", err)
	}
	for unit, in := range wanted {
		dir := filepath.Join(u.Units, in)
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.RemoveAll(filepath.Join(dir, unit)), os.Symlink(filepath.Join(u.Units, unit), filepath.Join(dir, unit))); err != nil {
			return err
		}
	}
	if err := errors.Join(u.point(proven, version), u.systemctl(ctx, "daemon-reload"), u.systemctl(ctx, "start", "apps-home-update.timer")); err != nil {
		return err
	}
	u.Say("Version " + version + " is installed, and updates itself. " + u.Config + " says what apps may use, and turns updates off.\nNext, connect this computer with the command that the console shows.")
	return nil
}

// Uninstall removes all that was installed, and what it made in Docker. Apps' data stays
// unless data is true. clean removes what is in Docker.
func (u *Updater) Uninstall(ctx context.Context, data bool, clean func(context.Context) error) error {
	release, err := u.alone()
	if err != nil {
		return err
	}
	defer release()
	if _, err := os.Stat(filepath.Join(u.Dir, "joined.json")); err == nil {
		if _, err := u.about(ctx); err == nil {
			return errors.New("this computer is connected. Run `sudo apps-home disconnect` first, which removes its apps")
		}
	}
	// A unit that isn't there is no reason to stop.
	for unit := range wanted {
		u.systemctl(ctx, "stop", unit)
	}
	if err := clean(ctx); err != nil {
		return err
	}
	for unit, in := range wanted {
		dir := filepath.Join(u.Units, in)
		err = errors.Join(err, os.RemoveAll(filepath.Join(dir, unit)))
	}
	for _, name := range contents {
		if strings.Contains(name, ".") {
			err = errors.Join(err, os.RemoveAll(filepath.Join(u.Units, name)))
		}
	}
	// Without that link it counts as not installed. If this is cut off without the command,
	// it can be installed again.
	err = errors.Join(err, u.systemctl(ctx, "daemon-reload"), os.RemoveAll(filepath.Join(u.Lib, proven)), os.RemoveAll(u.Bin))
	// It would go on listing one that failed.
	u.systemctl(ctx, "reset-failed", "apps-home.service", "apps-home-update.service")
	if b, _ := os.ReadFile(u.Config); string(b) == homeworker.Example || data {
		err = errors.Join(err, os.RemoveAll(u.Config))
		os.Remove(filepath.Dir(u.Config)) // if it is empty
	} else if len(b) > 0 {
		u.Say("What you changed in " + u.Config + " is still there.")
	}
	left := ""
	for _, name := range []string{"apps", "trash"} {
		if in, _ := os.ReadDir(filepath.Join(u.Dir, name)); len(in) > 0 {
			left = u.Dir
		}
	}
	if left == "" || data {
		err = errors.Join(err, os.RemoveAll(u.Dir))
	} else {
		u.Say("The data of apps is still in " + left + ". Delete it when you don't need it any more.")
	}
	if err = errors.Join(err, os.RemoveAll(u.Lib)); err == nil {
		u.Say("apps-home is removed.")
	}
	return err
}
