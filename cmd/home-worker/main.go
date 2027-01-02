// apps-home runs as root on a creator's own computer, and builds and runs their apps
// there (docs/20-home-apps.md). The same program is its command line.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/internal/homeworker"
	"github.com/Tuhis/apps-platform/internal/homeworker/release"
)

// version is set when it is built.
var version = "dev"

const usage = `apps-home runs your apps of the platform on this computer.

  apps-home connect <console> <code> [--name <name>]   the console shows this command
  apps-home status
  apps-home reload          after a change of /etc/apps-home/config.toml
  apps-home cache clear     removes what builds keep for the next ones
  apps-home check           tries what connecting tries
  apps-home disconnect      removes all apps. Their data is kept for two weeks
  apps-home update          installs the newest version
  apps-home uninstall [--data]   removes all of this, and with --data what apps kept too
  apps-home version
`

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command(args []string) error {
	// The tests have them elsewhere.
	settings := homeworker.Settings{
		Dir: env("DIR", "/var/lib/apps-home"), File: env("CONFIG", "/etc/apps-home/config.toml"), Socket: env("DOCKER", "/run/docker.sock"),
		Builder: env("BUILDER", homeworker.Builder), Cgroups: "/sys/fs/cgroup", Version: version, Every: 5 * time.Second,
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	// The path that it was started with may be a link.
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	settings.Prepared = filepath.Join(filepath.Dir(self), "prepared")
	socket := env("SOCKET", "/run/apps-home/control.sock")
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	tell := func(name string, args map[string]string) error {
		return homeworker.Command(ctx, socket, name, args, os.Stdout)
	}
	installed := func() (*release.Updater, error) {
		if os.Geteuid() != 0 {
			return nil, errors.New("only root can do this: use sudo")
		}
		syscall.Umask(0o022) // others read what is installed
		within, err := time.ParseDuration(env("WITHIN", "5m"))
		if err != nil {
			return nil, err
		}
		return release.New(release.Updater{
			Lib: env("LIB", "/usr/local/lib/apps-home"), Bin: env("BIN", "/usr/local/bin/apps-home"), Units: env("UNITS", "/etc/systemd/system"),
			Dir: settings.Dir, Config: settings.File, Socket: socket, Tags: env("TAGS", release.DefaultTags), Files: env("FILES", release.DefaultFiles),
			Arch: runtime.GOARCH, Within: within, Say: func(s string) { fmt.Println(s) },
		}), nil
	}
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	switch name := args[0]; {
	case name == "run" && len(args) == 1:
		return run(ctx, settings, socket)
	case name == "probe":
		return homeworker.Probe(args[1:])
	case name == "version" && len(args) == 1:
		fmt.Println(version)
		return nil
	case name == "connect":
		return connect(args[1:], tell)
	case name == "cache" && len(args) == 2 && args[1] == "clear":
		return tell("cache-clear", nil)
	case (name == "status" || name == "reload" || name == "check" || name == "disconnect") && len(args) == 1:
		return tell(name, nil)
	// What cmd/home-worker/install.sh runs, from where it downloaded this program.
	case name == "install" && len(args) == 1:
		u, err := installed()
		if err != nil {
			return err
		}
		return u.Install(ctx, filepath.Join(filepath.Dir(self), "apps-home-verify"))
	case name == "update" && (len(args) == 1 || len(args) == 2 && args[1] == "--automatic"):
		u, err := installed()
		if err != nil {
			return err
		}
		return u.Update(ctx, len(args) == 2)
	case name == "uninstall" && (len(args) == 1 || len(args) == 2 && args[1] == "--data"):
		u, err := installed()
		if err != nil {
			return err
		}
		return u.Uninstall(ctx, len(args) == 2, func(ctx context.Context) error { return homeworker.Remove(ctx, settings) })
	}
	return errors.New(usage)
}

func env(name, otherwise string) string {
	if s := os.Getenv("APPS_HOME_" + name); s != "" {
		return s
	}
	return otherwise
}

func connect(args []string, tell func(string, map[string]string) error) error {
	set := flag.NewFlagSet("connect", flag.ContinueOnError)
	name := set.String("name", "", "what the console calls this computer")
	var words []string
	for len(args) > 0 { // the name may be anywhere
		if err := set.Parse(args); err != nil {
			return err
		}
		if args = set.Args(); len(args) > 0 {
			words, args = append(words, args[0]), args[1:]
		}
	}
	if len(words) != 2 {
		return errors.New("usage: apps-home connect <console> <code> [--name <name>]")
	}
	return tell("connect", map[string]string{"console": words[0], "code": words[1], "name": *name})
}

func run(ctx context.Context, settings homeworker.Settings, socket string) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey { // the journal has it
			return slog.Attr{}
		}
		return a
	}}))
	if os.Geteuid() != 0 {
		return errors.New("only root can confine containers")
	}
	w, err := homeworker.New(settings, log)
	if err != nil {
		return err
	}
	m := homeworker.NewMember(w)
	if err := m.Open(ctx); err != nil {
		return err
	}
	log.Info("started", "version", version)
	failed := make(chan error, 1)
	go func() { failed <- m.Serve(ctx, socket) }()
	watched := make(chan struct{})
	go func() { defer close(watched); w.Watch(ctx) }()
	select {
	case err = <-failed:
		return err
	case <-ctx.Done():
	}
	// Apps are Docker's, and go on. What is cut off here is undone at the next start.
	<-watched
	return nil
}
