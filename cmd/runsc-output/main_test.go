package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func newLimit(t *testing.T) *limit {
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "count"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// Not closed: a save that was put off may still come.
	return &limit{left: lineBurst, at: time.Now(), count: f}
}

func (l *limit) counted(t *testing.T) string {
	b, err := os.ReadFile(l.count.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWithinBudget(t *testing.T) {
	l := newLimit(t)
	long := strings.Repeat("x", 50000)
	in := "one\n\n" + long + "\ntwo\nno newline"
	var out bytes.Buffer
	l.copy(&out, strings.NewReader(in))
	l.save()
	if out.String() != in {
		t.Errorf("changed: %.100q", out.String())
	}
	if got := l.counted(t); got != "" {
		t.Errorf("counted %q", got)
	}
}

func TestOverBudget(t *testing.T) {
	l := newLimit(t)
	if _, err := l.count.WriteString("1000000\n"); err != nil { // of an earlier container
		t.Fatal(err)
	}
	const n = 20000
	var in strings.Builder
	for i := range n {
		fmt.Fprintf(&in, "line %d\n", i)
	}
	var out bytes.Buffer
	l.copy(&out, strings.NewReader(in.String()))
	l.save()
	passed := strings.Count(out.String(), "\n")
	if passed < lineBurst || passed > lineBurst+10*lineRate {
		t.Errorf("%d lines passed", passed)
	}
	if !strings.HasPrefix(in.String(), out.String()[:10000]) {
		t.Error("not the first lines")
	}
	if got, want := l.counted(t), fmt.Sprintf("%d\n", 1000000+n-passed); got != want {
		t.Errorf("counted %q, want %q", got, want)
	}
}

// A line that is cut must not swallow the newline, or the next would join it.
func TestLongLineOverBudget(t *testing.T) {
	l := newLimit(t)
	l.left = 270 // room for one piece
	var out bytes.Buffer
	l.copy(&out, strings.NewReader(strings.Repeat("x", 3*bufferSize)+"\n"))
	if got := out.String(); got != strings.Repeat("x", bufferSize)+"\n" {
		t.Errorf("%d bytes, %d lines", len(got), strings.Count(got, "\n"))
	}
	if l.lost != 1 {
		t.Errorf("lost %d", l.lost)
	}
	l.left = 10
	l.copy(&out, strings.NewReader("next\n"))
	if !strings.HasSuffix(out.String(), "\nnext\n") {
		t.Error("the next line is not on its own")
	}
}

// Another that keeps the count to itself holds up neither lines nor the end, and
// nothing is lost.
func TestCountInUse(t *testing.T) {
	l := newLimit(t)
	other, err := os.OpenFile(l.count.Name(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	l.left = 0
	l.at = time.Now().Add(time.Hour) // no new budget
	l.copy(io.Discard, strings.NewReader("a\nb\n"))
	if l.save() {
		t.Error("saved, although another has the file")
	}
	syscall.Flock(int(other.Fd()), syscall.LOCK_UN)
	if !l.save() || l.counted(t) != "2\n" {
		t.Errorf("counted %q", l.counted(t))
	}
}

func TestReadsSlowly(t *testing.T) {
	l := newLimit(t)
	begin := time.Now()
	l.copy(&bytes.Buffer{}, bytes.NewReader(make([]byte, readRate/4)))
	if took := time.Since(begin); took < 200*time.Millisecond {
		t.Errorf("took %s", took)
	}
}

// An app that prints a byte at a time must not wake it for each.
type drip struct {
	reads int
	end   time.Time
}

func (d *drip) Read(p []byte) (int, error) {
	if time.Now().After(d.end) {
		return 0, io.EOF
	}
	d.reads++
	return copy(p, "\n"), nil
}

func TestReadsSeldom(t *testing.T) {
	l, d := newLimit(t), &drip{end: time.Now().Add(300 * time.Millisecond)}
	l.copy(io.Discard, d)
	if d.reads < 2 || d.reads > maxReads*3/10+2 {
		t.Errorf("%d reads", d.reads)
	}
}

// What it has goes on before it waits for more.
func TestHoldsNothingBack(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	outR, outW := io.Pipe()
	go newLimit(t).copy(outW, r)
	go io.WriteString(w, "first\nsecond\n")
	got := make(chan string)
	go func() {
		b := make([]byte, 100)
		n, _ := outR.Read(b)
		got <- string(b[:n])
	}()
	select {
	case s := <-got:
		if s != "first\nsecond\n" {
			t.Errorf("%q", s)
		}
	case <-time.After(10 * time.Second):
		t.Error("nothing came")
	}
}

func TestOption(t *testing.T) {
	for _, c := range []struct{ args, bundle, log string }{
		{"--root /r --log /l create --bundle /b --pid-file /p id", "/b", "/l"},
		{"--log=/l --log-format json create --bundle=/b id", "/b", "/l"},
		{"--root /r --bundle /x start id", "", ""},
		{"--root /r delete --force id", "", ""},
		{"--root /r exec --process p id", "", ""},
		{"--log", "", ""},
	} {
		args := strings.Fields(c.args)
		if bundle, log := option(args, "create", "bundle"), option(args, "", "log"); bundle != c.bundle || log != c.log {
			t.Errorf("%s: %q, %q", c.args, bundle, log)
		}
	}
}

func TestCountFile(t *testing.T) {
	for _, bad := range []string{"../x", "a/b", ".", "..", "/"} {
		if f, err := countFile(bad); err == nil {
			f.Close()
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestKeep(t *testing.T) {
	// Nix makes the directory only when it first needs it.
	bundle, roots := t.TempDir(), filepath.Join(t.TempDir(), "auto")
	for _, self := range []string{"/nix/store/old/bin/runsc-output", "/nix/store/new/bin/runsc-output"} {
		keep(self, bundle, roots)
		link, err := os.Readlink(filepath.Join(roots, "container-"+filepath.Base(bundle)))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.Readlink(link); err != nil || got != self || filepath.Dir(link) != bundle {
			t.Errorf("%s leads to %s, %v", link, got, err)
		}
	}
}
