package worker

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
)

// Builds keep nothing for each other, so each would download its base image,
// unpack it and compile the same libraries again. Instead the worker prepares the
// images that the templates begin with, from a source of ours, and adds them to
// the builder's own image as one more layer (docs/17-faster-builds.md). A
// Dockerfile that names one gets it without waiting.
//
// It is made in the same sandbox as any build, and friends' builds can't change
// it: each runs in a new container of that image. Without it, or before it is
// ready, builds do the same work themselves.

const (
	readyRepo      = "apps-builder-ready"
	readyContainer = "apps-builder-ready"
	prepareAgain   = 15 * time.Minute // after a failure
	prepareTimeout = 30 * time.Minute // nobody waits for it
)

var errMadeWay = errors.New("a deployment came first")

// readyImage is another name for another builder or source.
func (w *Worker) readyImage() string {
	sum := sha256.Sum256([]byte(w.cfg.BuilderImage + "\n" + w.cfg.Toolchain.Source))
	return fmt.Sprintf("%s:%x", readyRepo, sum[:16])
}

// builder is the image to build with.
func (w *Worker) builder(ctx context.Context) string {
	if w.cfg.Toolchain.Source != "" {
		if _, err := w.docker.Image(ctx, w.readyImage()); err == nil {
			return w.readyImage()
		} else if !docker.IsStatus(err, 404) {
			w.log.Warn("looking for the prepared builder", "err", err)
		}
	}
	return w.cfg.BuilderImage
}

// takeTurn waits until a deployment may build. What Prepare is doing can wait.
func (w *Worker) takeTurn() {
	w.mu.Lock()
	w.waiting++
	if w.stopReady != nil {
		w.stopReady()
	}
	w.mu.Unlock()
	w.builds.Lock()
	w.mu.Lock()
	w.waiting--
	w.mu.Unlock()
}

// Prepare keeps the prepared builder there and up to date, until ctx ends.
func (w *Worker) Prepare(ctx context.Context) {
	if w.cfg.Toolchain.Source == "" {
		return
	}
	for {
		wait := w.cfg.SettleEvery.Duration
		if i, err := w.docker.Image(ctx, w.readyImage()); err != nil || time.Since(i.Created) > w.cfg.Toolchain.Refresh.Duration {
			begin := time.Now()
			err := w.prepare(ctx)
			switch {
			case ctx.Err() != nil:
				return
			case err == nil:
				w.log.Info("prepared the builder", "took", time.Since(begin).Round(time.Second))
			case !errors.Is(err, errMadeWay):
				w.log.Error("preparing the builder. Builds work without, but take longer", "err", err)
				wait = prepareAgain
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (w *Worker) prepare(ctx context.Context) error {
	w.builds.Lock()
	defer w.builds.Unlock()
	ctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	madeWay := false // guarded by w.mu
	w.mu.Lock()
	if w.waiting > 0 {
		w.mu.Unlock()
		return errMadeWay
	}
	w.stopReady = func() { madeWay = true; cancel() }
	w.mu.Unlock()

	err := w.makeReady(ctx)

	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopReady = nil
	if err != nil && madeWay {
		return errMadeWay
	}
	return err
}

func (w *Worker) makeReady(ctx context.Context) error {
	if err := w.needRoom(); err != nil {
		return err
	}
	clean := context.WithoutCancel(ctx)
	defer w.cleanBuild(clean)
	// Also of a worker that died, and the image that this one replaces.
	defer w.docker.PruneNameless(clean)
	if err := w.docker.Remove(ctx, readyContainer); err != nil {
		return err
	}

	r, pw := io.Pipe()
	made := make(chan error, 1)
	go func() {
		// Docker gets the end of the archive only if all went well.
		err := w.runBuilder(ctx, w.cfg.BuilderImage, pw, "prepare")
		pw.CloseWithError(err)
		made <- err
	}()
	files, fw := io.Pipe()
	go func() {
		err := onlyFiles(fw, r, "ready", w.cfg.BuildDisk)
		fw.CloseWithError(err)
		r.CloseWithError(err)
	}()
	id, err := w.docker.AddLayer(ctx, w.cfg.BuilderImage, readyContainer, files)
	files.CloseWithError(errors.New("docker stopped reading"))
	if madeErr := <-made; madeErr != nil && !errors.Is(madeErr, io.ErrClosedPipe) {
		err = madeErr // the reason for Docker's
	}
	if err != nil {
		return err
	}

	// BuildKit has to accept a state that it didn't leave there itself. If it
	// doesn't, no deployment may find out.
	if err := w.runBuilder(ctx, id, io.Discard, "check"); err != nil {
		return fmt.Errorf("trying it: %w", err)
	}
	repo, tag, _ := strings.Cut(w.readyImage(), ":")
	if err := w.docker.Tag(ctx, id, repo, tag); err != nil {
		return err
	}
	old, err := w.docker.Tags(ctx, readyRepo, readyRepo+":")
	for _, t := range old {
		if t != w.readyImage() {
			err = errors.Join(err, w.docker.RemoveImage(ctx, t))
		}
	}
	if err != nil {
		w.log.Warn("removing old prepared builders", "err", err)
	}
	return nil
}

// runBuilder runs a builder on the toolchain's source, with the walls that every
// build has.
func (w *Worker) runBuilder(ctx context.Context, image string, out io.Writer, command ...string) error {
	source, err := os.Open(w.cfg.Toolchain.Source)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := w.readyBuild(ctx); err != nil {
		return err
	}
	log := &docker.Tail{Max: 2000}
	cmd := exec.CommandContext(ctx, "docker", w.buildArgs(image, command...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = source, out, log
	err = cmd.Run()
	// Ending the command doesn't end the container.
	if removeErr := w.docker.Remove(context.WithoutCancel(ctx), buildContainer); err == nil {
		err = removeErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%w: %s", err, log)
	}
	return nil
}

// onlyFiles copies a tar archive, and refuses what isn't a file, a directory or
// a link below dir, or more than max bytes. Docker unpacks it on the VM's disk.
func onlyFiles(w io.Writer, r io.Reader, dir string, max int64) error {
	in, out := tar.NewReader(r), tar.NewWriter(w)
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		inside := func(name string) bool {
			name = path.Clean(name)
			return name == dir || strings.HasPrefix(name, dir+"/")
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
		case tar.TypeLink:
			if !inside(h.Linkname) {
				return fmt.Errorf("%.100q links to outside", h.Name)
			}
		default:
			return fmt.Errorf("%.100q is not a file, directory or link", h.Name)
		}
		if !inside(h.Name) {
			return fmt.Errorf("%.100q is not in %s", h.Name, dir)
		}
		if max -= h.Size; max < 0 {
			return errors.New("it is too large")
		}
		if err := out.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			return err
		}
	}
	// The padding after the end, or its writer would wait.
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	return out.Close()
}
