package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
	"time"
)

var (
	// Also a DNS label, a directory name and part of a container name.
	appRE    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`)
	secretRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

// App is what the worker knows about one app. It lives on the appdata disk
// beside the data, so it survives a reset of everything else.
type App struct {
	Name     string           `json:"name"`
	Port     int              `json:"port"`    // on the VM's loopback
	Project  int              `json:"project"` // XFS project ID of its data
	Current  int              `json:"current"` // the version that runs, 0 for none
	Stopped  bool             `json:"stopped"`
	Last     int              `json:"last"` // the highest version ever deployed
	Versions map[int]*Version `json:"versions"`
	Pending  *Pending         `json:"pending,omitempty"`
	Owner    int              `json:"owner,omitempty"`   // the publisher's number for a person, 0 if it hasn't told
	Crashed  bool             `json:"crashed,omitempty"` // stopped because it kept dying
	Set      *Limits          `json:"set,omitempty"`     // as told, 0 for a default; nil before the publisher sent any
	Builds   Builds           `json:"builds,omitzero"`
}

// Builds is how long an app's builds took. It is kept with the app, as the worker
// restarts with each update and an app may be built once in a month.
type Builds struct {
	Good    int     `json:"good"`
	Failed  int     `json:"failed"`
	Seconds float64 `json:"seconds"` // of the good ones together
	Last    *Took   `json:"last,omitempty"`
}

// Took is the parts of the last deployment that went live, in seconds.
type Took struct {
	Wait  float64 `json:"wait"`  // for other builds
	Build float64 `json:"build"` // until Docker has the image
	Start float64 `json:"start"` // until it answers
}

type Version struct {
	Image  string    `json:"image"` // the digest: names are never trusted
	Built  time.Time `json:"built"`
	Limits Limits    `json:"limits"`        // in full
	Set    *Limits   `json:"set,omitempty"` // as told with the deploy, the app's once this is live
	Size   int64     `json:"size,omitempty"`
	Live   bool      `json:"live"` // it has run and answered
}

// Pending is set while the running version is being replaced. If it is there
// when nothing is replacing it, the worker died halfway or couldn't go back.
// Then nothing else happens to the app before that is undone (settle), and the
// copy of the data must stay: it may be the only one.
type Pending struct {
	Version  int  `json:"version"`
	Snapshot bool `json:"snapshot"` // the copy of the data is complete
}

// limits of the version that should run.
func (a *App) limits(d Limits) Limits { return a.limitsWith(a.Current, d) }

// limitsWith are the app's limits while it runs this version. They are the
// app's, whatever version it goes back to. Only those that come with a new
// version wait for it to answer. An app that got its last version before the
// publisher sent limits for apps still has those of the version.
func (a *App) limitsWith(version int, d Limits) Limits {
	v := a.Versions[version]
	switch {
	case v != nil && !v.Live:
		return v.Limits
	case a.Set != nil:
		return a.Set.orDefault(d)
	case v != nil:
		return v.Limits
	}
	return d
}

func (w *Worker) appDir(name string) string { return filepath.Join(w.cfg.AppData, "apps", name) }
func (w *Worker) dataDir(name string) string {
	return filepath.Join(w.appDir(name), "data")
}
func (w *Worker) snapshotDir(name string, version int) string {
	return filepath.Join(w.appDir(name), "snapshots", strconv.Itoa(version))
}

func (w *Worker) save(a *App) error {
	return writeJSON(filepath.Join(w.appDir(a.Name), "app.json"), a)
}

func (w *Worker) loadApps() (map[string]*App, error) {
	files, err := filepath.Glob(filepath.Join(w.cfg.AppData, "apps", "*", "app.json"))
	if err != nil {
		return nil, err
	}
	apps := map[string]*App{}
	for _, f := range files {
		a := &App{}
		if err := readJSON(f, a); err != nil {
			return nil, err
		}
		if a.Name != filepath.Base(filepath.Dir(f)) || !appRE.MatchString(a.Name) {
			return nil, fmt.Errorf("%s: wrong name %q", f, a.Name)
		}
		apps[a.Name] = a
	}
	return apps, nil
}

// create makes the directories of a new app, with its quota.
func (w *Worker) create(ctx context.Context, a *App, limits Limits) error {
	if err := os.MkdirAll(w.appDir(a.Name), 0o700); err != nil {
		return err
	}
	data := w.dataDir(a.Name)
	if err := os.Mkdir(data, 0o777); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	// Whatever user the image runs as must be able to write. Only root gets as
	// far as this directory from outside.
	if err := os.Chmod(data, 0o777); err != nil {
		return err
	}
	if err := w.assign(ctx, data, a.Project); err != nil {
		return err
	}
	return w.applyQuota(ctx, a, limits)
}

func (w *Worker) applyQuota(ctx context.Context, a *App, l Limits) error {
	// Files are limited too: empty ones take no blocks.
	return w.quota(ctx, fmt.Sprintf("limit -p bhard=%dm ihard=%d %d", l.DataMB, 10000+100*l.DataMB, a.Project))
}

// needRoom is about the whole disks. Copies and the trash are in no app's quota,
// and on a full disk not even the apps' state could be saved. On the other one a
// build needs its own space, and the image is there packed and unpacked.
func (w *Worker) needRoom() error {
	full := refuse(http.StatusInsufficientStorage, "the server's disks are almost full")
	var fs syscall.Statfs_t
	if err := syscall.Statfs(w.cfg.AppData, &fs); err != nil {
		return err
	}
	if fs.Bavail < fs.Blocks/10 {
		return full
	}
	if err := syscall.Statfs(w.cfg.Scratch, &fs); err != nil {
		return err
	}
	// Small files take a whole block each, hence the 2 GB. The number of files
	// is fixed on ext4. Where it isn't, both of its numbers may be zero.
	if int64(fs.Bavail)*int64(fs.Bsize) < w.cfg.BuildDisk+2*w.cfg.MaxImage+2<<30 || (fs.Files > 0 && fs.Ffree < maxFiles) {
		return full
	}
	return nil
}

func (w *Worker) quota(ctx context.Context, command string) error {
	return run(ctx, "xfs_quota", "-x", "-c", command, w.cfg.AppData)
}

// nextProject returns an ID that was never used: files in the trash still count
// towards theirs.
func (w *Worker) nextProject() (int, error) {
	file := filepath.Join(w.cfg.AppData, "last-project")
	last := 1000
	if b, err := os.ReadFile(file); err == nil {
		if last, err = strconv.Atoi(string(b)); err != nil {
			return 0, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	return last + 1, writeFile(file, []byte(strconv.Itoa(last+1)), 0o600)
}

// clone copies a directory's contents. Reflinks make it take no time or space.
// The app must not be running: cp can be led astray by a tree that changes.
func clone(ctx context.Context, from, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	return run(ctx, "cp", "-a", "--reflink=always", from+"/.", to)
}

func (w *Worker) snapshot(ctx context.Context, a *App, version int) error {
	dir := w.snapshotDir(a.Name, version)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	// Counted, but not limited: a copy that can't be made would stop a deploy.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := w.assign(ctx, dir, copiesTop+a.Project); err != nil {
		return err
	}
	return clone(ctx, w.dataDir(a.Name), dir)
}

// restore can be repeated until it succeeds: the copy stays.
func (w *Worker) restore(ctx context.Context, a *App, version int) error {
	copied := w.snapshotDir(a.Name, version)
	if _, err := os.Stat(copied); err != nil {
		return err // before anything is removed
	}
	// The old data may be more than the limit allows, if that was lowered.
	if err := w.quota(ctx, fmt.Sprintf("limit -p bhard=0 ihard=0 %d", a.Project)); err != nil {
		return err
	}
	// The directory itself stays: its project ID is what enforces the quota.
	data := w.dataDir(a.Name)
	entries, err := os.ReadDir(data)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(data, e.Name())); err != nil {
			return err
		}
	}
	if err := clone(ctx, copied, data); err != nil {
		return err
	}
	return w.applyQuota(ctx, a, a.limits(w.cfg.DefaultLimits))
}

// secrets are those that no publisher has sealed yet, in plaintext.
func (w *Worker) secrets(app string) (map[string]string, error) {
	s := map[string]string{}
	err := readJSON(w.plainFile(app), &s)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	} else if err != nil && !errors.As(err, new(*fs.PathError)) {
		w.log.Error("reading secrets", "app", app, "err", err)
		return nil, refuse(http.StatusConflict, "the app has secrets that can't be read and may be nowhere else: the operator has to remove the file")
	}
	return s, err
}

func (w *Worker) saveSecrets(app string, s map[string]string) error {
	return writeJSON(w.plainFile(app), s)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(b, '\n'), 0o600)
}

// writeFile replaces a file in one step, so a crash leaves the old one or the
// new one.
func writeFile(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path)) // or the new name could be lost in a power cut
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, bytes.TrimSpace(out))
	}
	return nil
}
