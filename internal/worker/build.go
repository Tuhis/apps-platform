package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Tuhis/apps-platform/internal/image"
)

const buildContainer = "apps-build"

// build turns an uploaded archive into an image in Docker and returns its ID.
// The image has no name yet. Without one, sweepImages removes it.
//
// BuildKit itself runs in a gVisor container that lives for one build: friends'
// build steps get the same sandbox, firewall and limits as their apps. It gets
// the archive on stdin and writes the image to stdout, so it shares no file
// with anything, and nothing of one build is left for the next. What toolchain.go
// prepares is part of the container's image, which no build can change.
func (w *Worker) build(ctx context.Context, archive string, log io.Writer) (string, error) {
	source, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer source.Close()

	builder := w.builder(ctx)
	if err := w.readyBuild(ctx); err != nil {
		return "", err
	}
	defer w.cleanBuild(context.WithoutCancel(ctx))

	ctx, cancel := context.WithTimeout(ctx, w.cfg.BuildTimeout.Duration)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", w.buildArgs(builder)...)
	cmd.Stdin = source
	cmd.Stderr = log
	made, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	w.buildEnded(true)
	if err := cmd.Start(); err != nil {
		return "", err
	}

	filter := &image.Filter{Max: w.cfg.MaxImage, MaxFiles: image.MaxFiles}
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
	timeout := errors.Is(ctx.Err(), context.DeadlineExceeded)
	if err != nil {
		// Docker waits for somebody to read the rest before it removes it.
		go io.Copy(io.Discard, made)
		w.docker.Remove(context.WithoutCancel(ctx), buildContainer)
	}
	// Docker gets the end of the archive only after a build that succeeded.
	if exit := cmd.Wait(); exit != nil && (err == nil || errors.Is(err, image.ErrNone) || errors.Is(err, io.ErrUnexpectedEOF)) {
		err = errors.New("the build failed")
	}
	if err != nil && w.buildEnded(false) {
		err = fmt.Errorf("the build ran out of memory (%d MB)", w.cfg.BuildMemory>>20)
	}
	if timeout || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("the build took longer than %s", w.cfg.BuildTimeout)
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
		return "", err
	}

	info, err := w.docker.Image(ctx, filter.ID)
	if err != nil {
		return "", err
	}
	// Docker would make a writable, unlimited directory on the disk for each.
	for path := range info.Config.Volumes {
		if filepath.Clean(path) != "/data" {
			return "", fmt.Errorf("the image declares VOLUME %.80q: only /data is kept, so remove that line or use another base image", path)
		}
	}
	return filter.ID, nil
}

// buildEnded says whether the build that runs was ended for memory, by Guard or
// by the kernel. A new build begins afresh.
func (w *Worker) buildEnded(begin bool) bool {
	kills := field(filepath.Join(w.cfg.Cgroups, buildsSlice, "memory.events"), "oom_kill")
	w.mu.Lock()
	defer w.mu.Unlock()
	if begin {
		w.buildFull, w.buildKills = false, kills
	}
	return w.buildFull || kills > w.buildKills
}

// buildDir is where gVisor keeps the sandbox's /work, in one file that is at most
// BuildDisk large, instead of in memory.
func (w *Worker) buildDir() string { return filepath.Join(w.cfg.Scratch, "build") }

// readyBuild makes what the container needs. End it with cleanBuild.
func (w *Worker) readyBuild(ctx context.Context) error {
	if err := w.cleanBuild(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(w.buildDir(), 0o700); err != nil {
		return err
	}
	return w.docker.EnsureNetwork(ctx, buildContainer)
}

func (w *Worker) buildArgs(image string, command ...string) []string {
	work := w.buildDir()
	args := []string{
		"run", "--rm", "--interactive", "--pull=never",
		"--name", buildContainer, "--network", buildContainer,
		"--runtime", w.cfg.Runtime,
		"--read-only", "--tmpfs", "/tmp:size=64m", "--tmpfs", "/run:size=64m",
		"--cgroup-parent", buildsSlice, "--memory", fmt.Sprint(w.cfg.BuildMemory), "--memory-swap", fmt.Sprint(w.cfg.BuildMemory),
		"--cpus", fmt.Sprint(w.cfg.BuildCPUs), "--pids-limit", "4096",
		// It writes the image to stdout. BuildKit limits what the steps print.
		"--log-driver", "none", "--annotation", "apps.output.whole=true",
		"--volume", w.cfg.ResolvConf + ":/etc/resolv.conf:ro",
		"--volume", work + ":/work",
		"--annotation", "dev.gvisor.spec.mount.work.source=" + work,
		"--annotation", "dev.gvisor.spec.mount.work.type=tmpfs",
		"--annotation", "dev.gvisor.spec.mount.work.share=container",
		"--annotation", fmt.Sprintf("dev.gvisor.spec.mount.work.options=rw,size=%d", w.cfg.BuildDisk),
		// Root inside gVisor, which BuildKit needs to start its own containers.
		// These are powers over gVisor's kernel, not over the VM's.
		"--security-opt", "seccomp=unconfined", "--security-opt", "no-new-privileges=false",
		"--cap-drop", "ALL",
	}
	for _, c := range strings.Fields("AUDIT_WRITE CHOWN DAC_OVERRIDE FOWNER FSETID KILL MKNOD " +
		"NET_BIND_SERVICE SETFCAP SETGID SETPCAP SETUID SYS_ADMIN SYS_CHROOT SYS_PTRACE") {
		args = append(args, "--cap-add", c)
	}
	return append(append(args, image), command...)
}

func (w *Worker) cleanBuild(ctx context.Context) error {
	if err := w.docker.Remove(ctx, buildContainer); err != nil {
		return err
	}
	return os.RemoveAll(w.buildDir())
}
