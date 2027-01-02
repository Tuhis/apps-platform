package homeworker

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/image"
)

// Builder is BuildKit's image for an ordinary user, as it is published. Renovate
// raises it.
const Builder = "moby/buildkit:v0.35.2-rootless@sha256:0d706fe3ed5604c894881c3c2b15a15f786f90520c3e40d3954b93c03db52585"

const (
	buildContainer = "apps-home_build" // with _, which no app has in its name
	lookContainer  = "apps-home_look"
	cacheVolume    = "apps-home-cache"
	buildWithin    = 10 * time.Minute
	leastFree      = 1 << 30 // bytes. A build ends before it takes them
	maxCache       = 10 << 30
	notStarted     = 97 // as in build.sh
	profileName    = "apps-home-builder"
)

//go:embed build.sh
var buildScript string

// Docker's own filter, and what it takes to start a container in a container
// (docs/20-home-apps.md, "The builder, measured").
//
//go:embed seccomp.json
var seccomp string

// Ubuntu keeps programs without a profile from making user namespaces. This one is
// for the builder's container alone.
const profile = `abi <abi/4.0>,
include <tunables/global>
profile ` + profileName + ` flags=(unconfined) {
  userns,
}
`

var errBuilder = errors.New("the builder can't start on this computer")

// build makes an image of an archive. It has no name yet.
func (w *Worker) build(ctx context.Context, archive string, log io.Writer) (*Version, error) {
	v, err := w.buildOnce(ctx, archive, log)
	if errors.Is(err, errBuilder) {
		// Its state can be broken, or from a later version of BuildKit.
		fmt.Fprintln(log, "Trying once more without the cache of earlier builds.")
		w.log.Warn("the builder didn't start: emptying its cache")
		if err := w.emptyCache(ctx); err != nil {
			return nil, err
		}
		v, err = w.buildOnce(ctx, archive, log)
	}
	w.measureCache(ctx)
	return v, err
}

func (w *Worker) buildOnce(ctx context.Context, archive string, log io.Writer) (_ *Version, err error) {
	source, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	clean := context.WithoutCancel(ctx)
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	w.mu.Lock()
	w.stop, w.building = stop, false
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.stop = nil
		w.mu.Unlock()
		// Why it was ended is the interesting reason.
		if why := context.Cause(ctx); err != nil && why != nil {
			err = why
		}
	}()
	defer w.docker.Remove(clean, buildContainer)
	if err := w.readyBuild(ctx); err != nil {
		return nil, err
	}
	late := time.AfterFunc(buildWithin, func() { stop(fmt.Errorf("the build took longer than %s", buildWithin)) })
	defer late.Stop()
	w.mu.Lock()
	w.building = true
	w.mu.Unlock()
	go w.watchDisk(ctx, stop)

	at, err := w.docker.Attach(ctx, buildContainer)
	if err != nil {
		return nil, err
	}
	defer at.Close()
	defer context.AfterFunc(ctx, func() { at.Close() })()
	// As late as possible.
	if err := w.guard(ctx); err != nil {
		return nil, err
	}
	if err := w.docker.Call(ctx, "POST", "/containers/"+buildContainer+"/start", nil, nil); err != nil {
		return nil, err
	}
	go at.Send(source)
	made, out := io.Pipe()
	defer made.Close()
	go func() { out.CloseWithError(at.Receive(out, log)) }()

	filter := &image.Filter{Max: maxImage, MaxFiles: image.MaxFiles}
	r, pw := io.Pipe()
	loaded := make(chan error, 1)
	go func() {
		err := w.docker.Load(ctx, r)
		if err != nil {
			r.CloseWithError(err)
		} else {
			io.Copy(io.Discard, r) // it may stop reading at the archive's end
		}
		loaded <- err
	}()
	err = filter.Copy(pw, made)
	// Docker gets the end of the archive only after a build that succeeded.
	if err == nil || errors.Is(err, image.ErrNone) || errors.Is(err, io.ErrUnexpectedEOF) {
		if why := w.buildEnded(ctx); why != nil {
			err = why
		}
	}
	if err == nil {
		err = filter.Finish()
	}
	pw.CloseWithError(err) // io.EOF if nil
	// If Docker stopped reading, its reason is the interesting one.
	if loadErr := <-loaded; err == nil || (loadErr != nil && errors.Is(err, io.ErrClosedPipe)) {
		err = loadErr
	}
	if err != nil {
		return nil, err
	}
	i, err := w.image(ctx, filter.ID)
	if docker.IsStatus(err, http.StatusNotFound) {
		i, err = w.image(ctx, filter.Config) // where Docker keeps images in its older way
	}
	if err != nil {
		return nil, err
	}
	v := &Version{Image: i.ID, Built: time.Now(), Size: i.Size}
	if v.User, err = w.check(ctx, i); err != nil {
		w.dropNameless(clean, i.ID)
		return nil, err
	}
	return v, nil
}

// endBuild ends the one that runs, and waits for its end. Those that wait for their
// turn look first whether their app is still there.
func (w *Worker) endBuild(ctx context.Context, why error) {
	for range 300 {
		if w.builds.TryLock() {
			w.builds.Unlock()
			return
		}
		w.mu.Lock()
		stop := w.stop
		w.mu.Unlock()
		if stop != nil {
			stop(why)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// check refuses an image that would get more places to write than /data, and says
// as whom it runs.
func (w *Worker) check(ctx context.Context, i *imageInfo) (user string, err error) {
	for path := range i.Config.Volumes {
		if filepath.Clean(path) != "/data" {
			return "", fmt.Errorf("the image declares VOLUME %.80q: only /data is kept, so remove that line or use another base image", path)
		}
	}
	return w.userOf(ctx, i)
}

// buildEnded waits for the container, and says what went wrong in it.
func (w *Worker) buildEnded(ctx context.Context) error {
	var end struct{ StatusCode int }
	if err := w.docker.Call(ctx, "POST", "/containers/"+buildContainer+"/wait", nil, &end); err != nil {
		return err
	}
	c, err := w.docker.Inspect(ctx, buildContainer)
	switch {
	case err != nil:
		return err
	case end.StatusCode == 0:
		return nil
	case c.State.OOMKilled:
		memory, _ := w.limits(w.owners())
		return fmt.Errorf("the build ran out of memory: all apps and builds on this computer share %d MB", memory>>20)
	case end.StatusCode == notStarted:
		return errBuilder
	}
	return errors.New("the build failed")
}

// readyBuild makes the builder's container. It has two capabilities, no port, no
// directory of the computer but what is prepared, and runs as an ordinary user.
func (w *Worker) readyBuild(ctx context.Context) error {
	if err := w.docker.Remove(ctx, buildContainer); err != nil {
		return err
	}
	if err := errors.Join(w.ready(ctx), w.guard(ctx), w.confineAll(ctx), w.network(ctx, buildContainer, buildBridge), w.pull(ctx)); err != nil {
		return err
	}
	security := list{"seccomp=" + seccomp}
	i, err := w.info(ctx)
	if err != nil {
		return err
	}
	if i.has("apparmor") {
		if err := loadProfile(ctx); err != nil {
			return err
		}
		security = append(security, "apparmor="+profileName)
	}
	memory, _ := w.limits(w.owners())
	return w.docker.Call(ctx, "POST", "/containers/create?name="+buildContainer, m{
		"Image":       w.set.Builder,
		"Entrypoint":  list{"sh", "-c", buildScript},
		"Env":         list{fmt.Sprintf("CACHE_MB=%d", w.cacheLimit()>>20)},
		"Labels":      m{labelApp: ""},
		"OpenStdin":   true,
		"StdinOnce":   true,
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
		"Healthcheck": m{"Test": list{"NONE"}},
		"HostConfig": m{
			"CapDrop":       list{"ALL"},
			"CapAdd":        list{"SETUID", "SETGID"},
			"SecurityOpt":   security,
			"Memory":        memory,
			"MemorySwap":    memory,
			"PidsLimit":     4096,
			"OomScoreAdj":   1000, // before any app
			"CgroupParent":  slice,
			"Dns":           dns,
			"NetworkMode":   buildContainer,
			"RestartPolicy": m{"Name": "no"},
			"LogConfig":     m{"Type": "none"},
			"Mounts": list{
				m{"Type": "volume", "Source": cacheVolume, "Target": "/home/user/.local/share/buildkit"},
				m{"Type": "bind", "Source": w.path("prepared"), "Target": "/prepared", "ReadOnly": true},
			},
		},
	}, nil)
}

func loadProfile(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "apparmor_parser", "--replace", "--skip-cache")
	cmd.Stdin = strings.NewReader(profile)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("loading the builder's AppArmor profile: %w: %.300s", err, bytes.TrimSpace(out))
	}
	return nil
}

// pull gets BuildKit's image, if it isn't there.
func (w *Worker) pull(ctx context.Context) error {
	if _, err := w.image(ctx, w.set.Builder); !docker.IsStatus(err, http.StatusNotFound) {
		return err
	}
	w.log.Info("downloading the builder", "image", w.set.Builder)
	res, err := w.docker.Do(ctx, "POST", "/images/create?"+url.Values{"fromImage": {w.set.Builder}}.Encode(), nil, "")
	if err != nil {
		return fmt.Errorf("downloading the builder: %w", err)
	}
	defer res.Body.Close()
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		return fmt.Errorf("downloading the builder: %w", err)
	}
	if _, err := w.image(ctx, w.set.Builder); err != nil { // Docker tells of a failure only in the text
		return fmt.Errorf("downloading the builder: %w", err)
	}
	return nil
}

// watchDisk ends the build that runs before it fills the disk.
func (w *Worker) watchDisk(ctx context.Context, stop func(error)) {
	for {
		if free, err := w.free(); err == nil && free < leastFree {
			stop(errors.New("the build was ended, as it almost filled the computer's disk"))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// ClearCache removes all that earlier builds left.
func (w *Worker) ClearCache(ctx context.Context) error {
	w.builds.Lock()
	defer w.builds.Unlock()
	err := w.emptyCache(ctx)
	w.measureCache(ctx)
	return err
}

// emptyCache needs w.builds.
func (w *Worker) emptyCache(ctx context.Context) error {
	if err := w.docker.Remove(ctx, buildContainer); err != nil {
		return err
	}
	return docker.Ignore(w.docker.Call(ctx, "DELETE", "/volumes/"+cacheVolume, nil, nil), http.StatusNotFound)
}

func (w *Worker) measureCache(ctx context.Context) {
	var v struct{ Mountpoint string }
	size := int64(0)
	err := w.docker.Call(ctx, "GET", "/volumes/"+cacheVolume, nil, &v)
	if err == nil {
		size, _, err = measure(v.Mountpoint, 1<<62, 1<<62)
	}
	if err = docker.Ignore(err, http.StatusNotFound); err != nil {
		w.log.Warn("measuring the cache", "err", err)
		return
	}
	w.mu.Lock()
	w.cache = size
	w.mu.Unlock()
}

// cacheLimit is 10 GB, or less on a small disk.
func (w *Worker) cacheLimit() int64 {
	return min(maxCache, diskSize(w.dockerDir())/10, w.diskLimit()/2)
}

// The disk. Images and the cache are where Docker has them, and apps' data is in
// our own directory. Both are mostly on the same disk.

func (w *Worker) dockerDir() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.disk == "" {
		return w.set.Dir
	}
	return w.disk
}

func freeOn(dir string) (int64, error) {
	var s syscall.Statfs_t
	err := syscall.Statfs(dir, &s)
	return int64(s.Bavail) * int64(s.Bsize), err
}

func diskSize(dir string) int64 {
	var s syscall.Statfs_t
	syscall.Statfs(dir, &s)
	return int64(s.Blocks) * int64(s.Bsize)
}

// free is the lesser, if they are two.
func (w *Worker) free() (int64, error) {
	a, err := freeOn(w.set.Dir)
	if err != nil {
		return 0, err
	}
	b, err := freeOn(w.dockerDir())
	return min(a, b), err
}

func (w *Worker) diskLimit() int64 {
	if mb := w.owners().DiskMB; mb > 0 {
		return mb << 20
	}
	return diskSize(w.set.Dir) / 4
}

// used is all that apps and builds take, each image counted whole.
func (w *Worker) used(ctx context.Context) int64 {
	w.mu.Lock()
	unknown := w.cache < 0
	w.mu.Unlock()
	if unknown {
		w.measureCache(ctx)
	}
	trash, _, _ := measure(w.path("trash"), 1<<62, 1<<62)
	w.mu.Lock()
	defer w.mu.Unlock()
	n := trash + max(0, w.cache)
	for _, e := range w.apps {
		n += e.use.data + e.app.images()
	}
	return n
}

func (a *App) images() (n int64) {
	for _, v := range a.Versions {
		n += v.Size
	}
	return n
}

func (w *Worker) needRoom(ctx context.Context) error {
	free, err := w.free()
	if err != nil {
		return err
	}
	if free < spare {
		return refuse(http.StatusInsufficientStorage, "the computer's disk is almost full: it has %s free, and a deployment needs %s", gigabytes(free), gigabytes(spare))
	}
	if used, limit := w.used(ctx), w.diskLimit(); used > limit {
		return refuse(http.StatusInsufficientStorage, "apps on this computer use %s of the %s that its owner allows them. Delete an app, or have its owner raise disk_gb", gigabytes(used), gigabytes(limit))
	}
	return nil
}

// makeRoom empties the cache of builds if there is no room otherwise. A build that
// was ended, maybe because it filled the disk, hasn't tidied up after itself. It
// needs w.builds.
func (w *Worker) makeRoom(ctx context.Context) error {
	err := w.needRoom(ctx)
	if err == nil {
		return nil
	}
	w.mu.Lock()
	empty := w.cache == 0 // or not measured yet
	w.mu.Unlock()
	if empty {
		return err
	}
	w.log.Warn("emptying the cache of builds, to make room", "why", err)
	if err := w.emptyCache(ctx); err != nil {
		return err
	}
	w.measureCache(ctx)
	return w.needRoom(ctx)
}

func gigabytes(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

// measure adds up what a directory takes on the disk, and stops when that is more than
// it may be. It never leaves the directory, whatever an app puts in there meanwhile.
func measure(dir string, maxBytes, maxFiles int64) (size, files int64, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	var walk func(path string, depth int) (more bool)
	walk = func(path string, depth int) bool {
		if depth > 500 {
			files = maxFiles + 1 // nobody needs that, and it could hide something
			return false
		}
		f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return true // gone meanwhile
		}
		defer f.Close()
		for {
			all, err := f.Readdir(1000)
			for _, x := range all {
				files++
				if s, ok := x.Sys().(*syscall.Stat_t); ok {
					size += s.Blocks * 512
				}
				if size > maxBytes || files > maxFiles {
					return false
				}
				if x.IsDir() && !walk(filepath.Join(path, x.Name()), depth+1) {
					return false
				}
			}
			if err != nil {
				return true
			}
		}
	}
	walk(".", 0)
	return size, files, nil
}
