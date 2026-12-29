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
)

const buildContainer = "apps-build"

// build turns an uploaded archive into an image in Docker and returns its ID.
//
// BuildKit itself runs in a gVisor container that lives for one build: friends'
// build steps get the same sandbox, firewall and limits as their apps. It gets
// the archive on stdin and writes the image to stdout, so it shares no file
// with anything, and nothing of one build is left for the next.
func (w *Worker) build(ctx context.Context, archive string, log io.Writer) (string, error) {
	source, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer source.Close()

	// gVisor keeps the sandbox's /work in one file here, at most BuildDisk
	// large, instead of in memory.
	work := filepath.Join(w.cfg.Scratch, "build")
	if err := w.cleanBuild(ctx); err != nil {
		return "", err
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		return "", err
	}
	defer w.cleanBuild(context.WithoutCancel(ctx))
	if err := w.docker.ensureNetwork(ctx, buildContainer); err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, w.cfg.BuildTimeout.Duration)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", w.buildArgs(work)...)
	cmd.Stdin = source
	cmd.Stderr = log
	image, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}

	filter := &imageFilter{max: w.cfg.MaxImage}
	r, pw := io.Pipe()
	loaded := make(chan error, 1)
	go func() {
		err := w.docker.load(ctx, r)
		if err != nil {
			r.CloseWithError(err)
		} else {
			io.Copy(io.Discard, r) // it may stop reading at the archive's end
		}
		loaded <- err
	}()
	filterErr := filter.copy(pw, image)
	if filterErr == nil {
		// Padding after the archive, or a flood.
		if n, _ := io.CopyN(io.Discard, image, 1<<20); n == 1<<20 {
			filterErr = errors.New("data after the image")
		}
	}
	if filterErr != nil {
		cancelled := ctx.Err()
		pw.CloseWithError(filterErr)
		w.docker.remove(context.WithoutCancel(ctx), buildContainer)
		<-loaded
		exit := cmd.Wait()
		switch {
		case errors.Is(cancelled, context.DeadlineExceeded):
			return "", fmt.Errorf("the build took longer than %s", w.cfg.BuildTimeout)
		case exit != nil && filter.id == "":
			return "", errors.New("the build failed")
		}
		return "", filterErr
	}
	pw.Close()
	if err := <-loaded; err != nil {
		cmd.Wait()
		return "", err
	}
	if err := cmd.Wait(); err != nil {
		w.docker.removeImage(context.WithoutCancel(ctx), filter.id)
		return "", errors.New("the build failed")
	}

	info, err := w.docker.image(ctx, filter.id)
	if err != nil {
		return "", err
	}
	// Docker would make a writable, unlimited directory on the disk for each.
	for path := range info.Config.Volumes {
		if filepath.Clean(path) != "/data" {
			w.docker.removeImage(ctx, filter.id)
			return "", fmt.Errorf("the image declares VOLUME %.80q: only /data is kept, so remove that line or use another base image", path)
		}
	}
	return filter.id, nil
}

func (w *Worker) buildArgs(work string) []string {
	args := []string{
		"run", "--rm", "--interactive", "--pull=never",
		"--name", buildContainer, "--network", buildContainer,
		"--runtime", w.cfg.Runtime,
		"--read-only", "--tmpfs", "/tmp:size=64m", "--tmpfs", "/run:size=64m",
		"--memory", fmt.Sprint(w.cfg.BuildMemory), "--memory-swap", fmt.Sprint(w.cfg.BuildMemory),
		"--cpus", fmt.Sprint(w.cfg.BuildCPUs), "--pids-limit", "4096",
		"--log-driver", "none",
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
	return append(args, w.cfg.BuilderImage)
}

func (w *Worker) cleanBuild(ctx context.Context) error {
	if err := w.docker.remove(ctx, buildContainer); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(w.cfg.Scratch, "build"))
}
