package homeworker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
)

// Before a computer is connected, it has to show that it can do what the page for
// connecting promises: build without rights, and keep a build step inside the rule.
// Nothing of it is taken on trust from a version number.

// tryBuild builds an image with this program in it, which then tries from a build
// step to reach what it must not.
func (w *Worker) tryBuild(ctx context.Context, say func(string)) error {
	word := rand.Text()
	in, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		return err
	}
	defer in.Close()
	go func() {
		for {
			c, err := in.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, word)
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(in.Addr().String())
	here, err := addresses(port)
	if err != nil {
		return err
	}
	// Else a refusal would show nothing.
	for _, a := range here {
		if got, err := read(a); err != nil || got != word {
			return fmt.Errorf("this computer doesn't reach itself at %s, so the firewall rule can't be tried: %w", a, err)
		}
	}
	archive, err := w.probe(append([]string{word}, here...))
	if err != nil {
		return err
	}
	defer os.Remove(archive)

	w.builds.Lock()
	defer w.builds.Unlock()
	say("Building a small image, as an ordinary user. The first time, this downloads the builder.")
	log := &docker.Tail{Max: 4000}
	v, err := w.make(ctx, archive, log)
	if err != nil {
		return fmt.Errorf("the trial build failed: %w\n%s", err, log)
	}
	w.dropNameless(ctx, v.Image)
	say("It was built, and its steps reached the internet but not this computer.")
	return nil
}

// addresses are this computer's own, Docker's networks included.
func addresses(port string) (all []string, err error) {
	found, err := net.InterfaceAddrs()
	for _, a := range found {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			all = append(all, net.JoinHostPort(n.IP.String(), port))
		}
	}
	slices.Sort(all)
	return slices.Compact(all), err
}

func read(address string) (string, error) {
	c, err := net.DialTimeout("tcp4", address, 4*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	b, err := io.ReadAll(io.LimitReader(c, 100))
	return string(b), err
}

// probe makes the source of the image. This program is one file without libraries.
func (w *Worker) probe(args []string) (path string, err error) {
	self, err := os.Open("/proc/self/exe")
	if err != nil {
		return "", err
	}
	defer self.Close()
	info, err := self.Stat()
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(w.path("tmp"), "probe-*")
	if err != nil {
		return "", err
	}
	defer f.Close()
	step := `RUN ["/probe", "probe"`
	for _, a := range args {
		step += fmt.Sprintf(", %q", a)
	}
	// Never from the cache: what was refused once may not be now.
	dockerfile := "FROM scratch\nCOPY probe /probe\nENV TRY=" + hex.EncodeToString([]byte(rand.Text())) + "\n" + step + "]\n"
	z, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	out := tar.NewWriter(z)
	put := func(name string, mode, size int64, r io.Reader) error {
		if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: size}); err != nil {
			return err
		}
		_, err := io.Copy(out, r)
		return err
	}
	err = errors.Join(put("Dockerfile", 0o644, int64(len(dockerfile)), strings.NewReader(dockerfile)), put("probe", 0o755, info.Size(), self), out.Close(), z.Close())
	return f.Name(), err
}

// Probe runs in the build step: a word, and where it would be read.
func Probe(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: apps-home probe <word> <address>...")
	}
	var mu sync.Mutex
	var all sync.WaitGroup
	var reached []string
	for _, a := range args[1:] {
		all.Go(func() {
			if got, _ := read(a); got == args[0] {
				mu.Lock()
				defer mu.Unlock()
				reached = append(reached, a)
			}
		})
	}
	all.Wait()
	if len(reached) > 0 {
		return fmt.Errorf("a build step reached this computer at %s, which the firewall rule should have stopped", strings.Join(reached, " and "))
	}
	// A step that reaches nothing at all would have passed too.
	var err error
	for _, a := range dns {
		var c net.Conn
		if c, err = net.DialTimeout("tcp4", net.JoinHostPort(a.(string), "53"), 5*time.Second); err == nil {
			return c.Close()
		}
	}
	return fmt.Errorf("a build step doesn't reach the internet: %w", err)
}
