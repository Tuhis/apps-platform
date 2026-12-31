package worker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnlyFilesOfItsOwnBecomeALayer(t *testing.T) {
	for name, c := range map[string]struct {
		header tar.Header
		want   string
	}{
		"a file":                {tar.Header{Name: "ready/a", Typeflag: tar.TypeReg, Size: 3}, ""},
		"a link":                {tar.Header{Name: "ready/a", Typeflag: tar.TypeSymlink, Linkname: "/anywhere"}, ""},
		"too large":             {tar.Header{Name: "ready/a", Typeflag: tar.TypeReg, Size: 11}, "too large"},
		"a device":              {tar.Header{Name: "ready/a", Typeflag: tar.TypeChar, Devmajor: 10}, "not a file"},
		"elsewhere":             {tar.Header{Name: "bin/apps-build", Typeflag: tar.TypeReg}, "not in ready"},
		"back out":              {tar.Header{Name: "ready/../bin/sh", Typeflag: tar.TypeReg}, "not in ready"},
		"a name that begins so": {tar.Header{Name: "ready2/a", Typeflag: tar.TypeReg}, "not in ready"},
		"a hard link out":       {tar.Header{Name: "ready/a", Typeflag: tar.TypeLink, Linkname: "bin/sh"}, "links to outside"},
	} {
		t.Run(name, func(t *testing.T) {
			var in, out bytes.Buffer
			tw := tar.NewWriter(&in)
			if err := tw.WriteHeader(&c.header); err != nil {
				t.Fatal(err)
			}
			tw.Write(make([]byte, c.header.Size))
			tw.Close()
			err := onlyFiles(&out, &in, "ready", 10)
			if c.want == "" {
				if h, readErr := tar.NewReader(&out).Next(); err != nil || readErr != nil || h.Name != c.header.Name {
					t.Errorf("got %v, %v, %v", err, readErr, h)
				}
			} else if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// A builder that failed at its end has sent a whole archive.
func TestHalfPreparedIsNoLayer(t *testing.T) {
	var in bytes.Buffer
	tar.NewWriter(&in).Close()
	broken := errors.New("exit status 1")
	r, w := io.Pipe()
	go func() { w.Write(in.Bytes()); w.CloseWithError(broken) }()
	if err := onlyFiles(io.Discard, r, "ready", 10); !errors.Is(err, broken) {
		t.Errorf("got %v", err)
	}
}

// Whoever deploys doesn't wait until the builder is prepared.
func TestPreparingMakesWay(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	dir := t.TempDir()
	source, started := filepath.Join(dir, "source"), filepath.Join(dir, "started")
	os.WriteFile(source, nil, 0o600)
	os.WriteFile(filepath.Join(os.Getenv("PATH"), "docker"), []byte("#!/bin/sh\n: > "+started+"\nwhile :; do :; done\n"), 0o755)
	w.cfg.Toolchain = Toolchain{Name: "golang", Source: source}
	w.cfg.BuildTimeout.Duration = time.Minute

	prepared := make(chan error, 1)
	go func() { prepared <- w.prepare(context.Background()) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("it didn't begin")
		}
	}
	turn := make(chan struct{})
	go func() { w.takeTurn(); close(turn) }()
	select {
	case <-turn:
	case <-time.After(20 * time.Second):
		t.Fatal("the deployment waits")
	}
	if err := <-prepared; !errors.Is(err, errMadeWay) {
		t.Errorf("got %v", err)
	}

	// Nor does it begin while someone waits.
	w.mu.Lock()
	w.waiting = 1
	w.mu.Unlock()
	w.builds.Unlock()
	if err := w.prepare(t.Context()); !errors.Is(err, errMadeWay) {
		t.Errorf("got %v", err)
	}
}
