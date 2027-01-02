package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/homeworker"
)

// A computer with GitHub beside it. What a version does when it runs is in does. The
// program that checks signatures is a script here: it wants the word "signed by us". The
// real one has tests of its own, in cmd/home-worker/verify, and real systemd and Docker are in
// nixos/tests/home.nix.
type computer struct {
	*Updater
	t      *testing.T
	github map[string][]byte // by path
	tags   []string
	asked  []string
	does   map[string]homeworker.About // without the version
	broken map[string]bool             // can't build
	runs   string
	starts []string
	said   []string
	onCall func(name string)
}

const script = "#!/bin/sh\n[ \"$(cat \"$2\")\" = 'signed by us' ] || { echo nobody signed this; exit 1; }\n"

func setup(t *testing.T) *computer {
	c := &computer{t: t, github: map[string][]byte{}, does: map[string]homeworker.About{}, broken: map[string]bool{}}
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c.asked = append(c.asked, r.URL.Path)
		if r.URL.Path == "/tags" {
			all := []map[string]string{}
			for _, tag := range c.tags {
				all = append(all, map[string]string{"ref": "refs/tags/home-worker/v" + tag})
			}
			json.NewEncoder(rw).Encode(all)
		} else if b, ok := c.github[r.URL.Path]; ok {
			rw.Write(b)
		} else {
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(s.Close)
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	for _, d := range []string{"units", "state", "etc", "path"} {
		os.Mkdir(in(d), 0o755)
	}
	for _, name := range []string{"systemctl", "docker", "nft"} {
		os.WriteFile(filepath.Join(in("path"), name), nil, 0o755)
	}
	os.WriteFile(in("verify"), []byte(script), 0o755)
	t.Setenv("PATH", in("path")+":"+os.Getenv("PATH"))
	c.Updater = New(Updater{Lib: in("lib"), Bin: in("bin/apps-home"), Units: in("units"), Dir: in("state"), Config: in("etc/config.toml"),
		Tags: s.URL + "/tags", Files: s.URL + "/v", Arch: "amd64", Say: func(s string) { c.said = append(c.said, s) }})
	c.wait, c.Within, c.idle = time.Millisecond, 50*time.Millisecond, 50*time.Millisecond
	// As the timer does it.
	c.program = filepath.Join(c.Lib, proven, "apps-home")
	c.become = func(program string) error { return errors.New("it would become " + program) }
	c.systemctl = func(ctx context.Context, args ...string) error {
		if args[0] == "restart" {
			unit, err := os.ReadFile(filepath.Join(c.Units, "apps-home.service"))
			if err != nil {
				t.Error(err)
			}
			if c.runs = c.link(current); string(unit) != "unit of "+c.runs {
				t.Errorf("%s runs with the %s", c.runs, unit)
			}
			c.starts = append(c.starts, c.runs)
		}
		return ctx.Err()
	}
	c.command = func(ctx context.Context, name string, out io.Writer) error {
		if c.onCall != nil {
			c.onCall(name)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a, ok := c.does[c.runs]
		if !ok {
			return errors.New("it isn't running")
		}
		if name == "check" {
			if c.broken[c.runs] {
				return errors.New("the trial build failed")
			}
			return nil
		}
		a.Version = c.runs
		return json.NewEncoder(out).Encode(a)
	}
	return c
}

func packed(files map[string]string) []byte {
	var b bytes.Buffer
	out := tar.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		s := files[name]
		out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(s)), Mode: 0o600})
		io.WriteString(out, s)
	}
	out.Close()
	return b.Bytes()
}

func zipped(b []byte) []byte {
	var z bytes.Buffer
	out := gzip.NewWriter(&z)
	out.Write(b)
	out.Close()
	return z.Bytes()
}

// image is Go's, with a layer that says which one it is.
func image(layer string) []byte {
	all := map[string]string{"name": "golang:1.27-alpine", "oci-layout": "{}"}
	blob := func(s string) string {
		d := fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
		all["blobs/sha256/"+d] = s
		return "sha256:" + d
	}
	all["index.json"] = fmt.Sprintf(`{"manifests":[{"digest":%q}]}`, blob(fmt.Sprintf(`{"config":{"digest":%q},"layers":[{"digest":%q}]}`, blob("{}"), blob(layer))))
	return packed(all)
}

func programs(version string) map[string]string {
	return map[string]string{"apps-home": "program " + version, "apps-home-verify": script, "apps-home.service": "unit of " + version, "apps-home-update.service": "s", "apps-home-update.timer": "t"}
}

// publish puts a version on GitHub, which works.
func (c *computer) publish(version string, image []byte) {
	c.release(version, zipped(packed(programs(version))), image)
	c.tags = append(c.tags, version)
	c.does[version] = homeworker.About{Connected: true}
}

func (c *computer) release(version string, programs, image []byte) {
	at := "/v" + version + "/"
	l := list{Version: version, Files: map[string]file{}}
	for name, b := range map[string][]byte{"apps-home-amd64.tar.gz": programs, "go-amd64.tar": image} {
		c.github[at+name] = b
		l.Files[name] = file{fmt.Sprintf("%x", sha256.Sum256(b)), int64(len(b))}
	}
	c.github[at+listName], _ = json.Marshal(l)
	c.github[at+signatureName] = []byte("signed by us")
}

func (c *computer) installed(version string, image []byte) {
	c.t.Helper()
	c.publish(version, image)
	if err := c.Install(c.t.Context(), filepath.Join(filepath.Dir(c.Dir), "verify")); err != nil {
		c.t.Fatal(err)
	}
}

func (c *computer) wantRuns(version string) {
	c.t.Helper()
	if c.runs != version || c.link(current) != version || c.proven() != version {
		c.t.Errorf("%s runs, the links say %s and %s, and it should be %s", c.runs, c.link(current), c.proven(), version)
	}
	for _, name := range contents {
		if _, err := os.Stat(filepath.Join(c.Lib, version, name)); err != nil {
			c.t.Error(err)
		}
	}
	if all, _ := filepath.Glob(filepath.Join(c.Lib, "*.*.*")); len(all) != 1 {
		c.t.Errorf("there should be one version: %q", all)
	}
}

func (c *computer) kept() *kept {
	k := &kept{}
	files.ReadJSON(c.file(), k)
	return k
}

func (c *computer) goImage() string {
	all, _ := filepath.Glob(filepath.Join(c.Lib, current, "prepared", "*", "layout", "blobs", "sha256", "*"))
	var text string
	for _, f := range all {
		if b, _ := os.ReadFile(f); strings.HasPrefix(string(b), "go ") {
			text += string(b)
		}
	}
	return text
}

func TestInstallAndUpdate(t *testing.T) {
	c := setup(t)
	c.installed("1.9.0", image("go 1"))
	c.wantRuns("1.9.0")
	if b, _ := os.ReadFile(c.Bin); string(b) != "program 1.9.0" {
		t.Errorf("the command is %q", b)
	}
	if b, _ := os.ReadFile(c.Config); string(b) != homeworker.Example {
		t.Errorf("the file is %q", b)
	}
	if _, err := os.Stat(filepath.Join(c.Units, "timers.target.wants", "apps-home-update.timer")); err != nil {
		t.Error("nothing looks for updates: ", err)
	}
	if err := c.Install(t.Context(), "x"); err == nil || !strings.Contains(err.Error(), "already") {
		t.Error(err)
	}
	// Nothing new, and then a number that isn't higher as a text.
	if err := c.Update(t.Context(), true); err != nil || len(c.starts) != 1 {
		t.Error(err, c.starts)
	}
	c.asked = nil
	c.publish("1.10.0", image("go 1"))
	if err := c.Update(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	c.wantRuns("1.10.0")
	if slices.Contains(c.asked, "/v1.10.0/go-amd64.tar") || c.goImage() != "go 1" {
		t.Errorf("Go's image is %q, and %q were downloaded", c.goImage(), c.asked)
	}
	c.publish("2.0.0", image("go 2"))
	if err := c.Update(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	c.wantRuns("2.0.0")
	if c.goImage() != "go 2" {
		t.Errorf("Go's image is %q", c.goImage())
	}
}

// Each of these is refused, and the same rightly signed is installed.
func TestRefused(t *testing.T) {
	for what, change := range map[string]func(c *computer, at string){
		"no signature":        func(c *computer, at string) { delete(c.github, at+signatureName) },
		"another's signature": func(c *computer, at string) { c.github[at+signatureName] = []byte("signed by them") },
		"changed programs": func(c *computer, at string) {
			c.github[at+"apps-home-amd64.tar.gz"] = zipped(packed(programs("9.9.9")))
		},
		"a longer program": func(c *computer, at string) {
			c.github[at+"apps-home-amd64.tar.gz"] = append(c.github[at+"apps-home-amd64.tar.gz"], 0)
		},
		"a changed image": func(c *computer, at string) { c.github[at+"go-amd64.tar"] = image("go 9") },
		"half an image":   func(c *computer, at string) { c.github[at+"go-amd64.tar"] = c.github[at+"go-amd64.tar"][:2000] },
		"an older one's files": func(c *computer, at string) {
			c.release("1.0.0", zipped(packed(programs("1.0.0"))), image("go 1"))
			for _, n := range []string{listName, signatureName, "apps-home-amd64.tar.gz", "go-amd64.tar"} {
				c.github[at+n] = c.github["/v1.0.0/"+n]
			}
		},
		"nothing for this one": func(c *computer, at string) { c.Arch = "riscv64" },
		"a program more": func(c *computer, at string) {
			p := programs("1.2.0")
			p["../../x"] = ""
			c.release("1.2.0", zipped(packed(p)), image("go 2"))
		},
		"a program that lacks": func(c *computer, at string) {
			p := programs("1.2.0")
			delete(p, "apps-home-verify")
			c.release("1.2.0", zipped(packed(p)), image("go 2"))
		},
	} {
		t.Run(what, func(t *testing.T) {
			c := setup(t)
			c.installed("1.1.0", image("go 1"))
			c.publish("1.2.0", image("go 2"))
			change(c, "/v1.2.0/")
			err := c.Update(t.Context(), true)
			if err == nil || len(c.starts) != 1 {
				t.Errorf("it was taken: %v, %q were started", err, c.starts)
			}
			t.Log(err)
			c.wantRuns("1.1.0")
			if c.goImage() != "go 1" || !strings.Contains(c.kept().Problem, "1.2.0 wasn't installed") {
				t.Errorf("Go's image is %q, and the owner is told %q", c.goImage(), c.kept().Problem)
			}
			c.Arch = "amd64"
			c.release("1.2.0", zipped(packed(programs("1.2.0"))), image("go 2"))
			if err := c.Update(t.Context(), true); err != nil {
				t.Fatal("the same, rightly signed:", err)
			}
			c.wantRuns("1.2.0")
			if c.goImage() != "go 2" || c.kept().Problem != "" {
				t.Errorf("Go's image is %q, and the owner is told %q", c.goImage(), c.kept().Problem)
			}
		})
	}
}

func TestOlderIsNotInstalled(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.0.9", image("go 0"))
	c.tags = []string{"1.0.9", "1.1", "x", "9.9.9-beta", "01.9.9"}
	if err := c.Update(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	c.wantRuns("1.1.0")
	if slices.ContainsFunc(c.asked, func(p string) bool { return strings.HasPrefix(p, "/v1.0.9") }) {
		t.Errorf("%q", c.asked)
	}
}

func TestTakenBack(t *testing.T) {
	for what, change := range map[string]func(c *computer){
		"it doesn't connect": func(c *computer) { c.does["1.2.0"] = homeworker.About{} },
		"it doesn't run":     func(c *computer) { delete(c.does, "1.2.0") },
		"it can't build":     func(c *computer) { c.broken["1.2.0"] = true },
		"it ends after the build": func(c *computer) {
			c.onCall = func(name string) {
				if name == "check" && c.runs == "1.2.0" {
					delete(c.does, "1.2.0")
				}
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			c := setup(t)
			c.installed("1.1.0", image("go 1"))
			c.publish("1.2.0", image("go 2"))
			change(c)
			err := c.Update(t.Context(), true)
			if err == nil || !slices.Equal(c.starts, []string{"1.1.0", "1.2.0", "1.1.0"}) {
				t.Errorf("%v, %q were started", err, c.starts)
			}
			t.Log(err)
			c.wantRuns("1.1.0")
			if c.goImage() != "go 1" || !strings.Contains(c.kept().Problem, "1.2.0 was taken back") {
				t.Errorf("Go's image is %q, and the owner is told %q", c.goImage(), c.kept().Problem)
			}
			// Not at each look, but a later one at once.
			if err := c.Update(t.Context(), true); err != nil || len(c.starts) != 3 {
				t.Errorf("%v, %q were started", err, c.starts)
			}
			c.onCall = nil
			c.publish("1.2.1", image("go 2"))
			if err := c.Update(t.Context(), true); err != nil {
				t.Error(err)
			}
			c.wantRuns("1.2.1")
		})
	}
}

func TestFailedIsTriedAgain(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.2.0", image("go 2"))
	c.broken["1.2.0"] = true
	c.Update(t.Context(), true)
	delete(c.broken, "1.2.0")
	k := c.kept()
	k.At = time.Now().Add(-25 * time.Hour)
	files.WriteJSON(c.file(), k)
	if err := c.Update(t.Context(), true); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.0")
}

// If the platform is away, or this computer can't build, no update is to blame.
func TestNotWorseThanBefore(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.2.0", image("go 1"))
	c.does["1.1.0"], c.does["1.2.0"] = homeworker.About{}, homeworker.About{}
	c.broken["1.1.0"], c.broken["1.2.0"] = true, true
	if err := c.Update(t.Context(), true); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.0")
	delete(c.does, "1.2.0") // it doesn't even run
	c.publish("1.2.1", image("go 1"))
	if err := c.Update(t.Context(), true); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.1")
}

func TestUpdatesOff(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.2.0", image("go 2"))
	os.WriteFile(c.Config, []byte("[updates]\nenabled = false\n"), 0o600)
	if err := c.Update(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	c.wantRuns("1.1.0")
	if c.kept().Waiting != "1.2.0" || c.asked[len(c.asked)-1] != "/tags" {
		t.Errorf("%q waits, and %q were asked", c.kept().Waiting, c.asked)
	}
	// A file that can't be read may say the same.
	os.WriteFile(c.Config, []byte("[updates]\nenabled = no\n"), 0o600)
	if err := c.Update(t.Context(), true); err == nil {
		t.Error("with a mistake in the file")
	}
	c.wantRuns("1.1.0")
	if err := c.Update(t.Context(), false); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.0")
	if c.kept().Waiting != "" {
		t.Error("it still waits")
	}
}

func TestWaitsForBuilds(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.2.0", image("go 2"))
	c.does["1.1.0"] = homeworker.About{Connected: true, Busy: true}
	if err := c.Update(t.Context(), true); err == nil || len(c.starts) != 1 {
		t.Error(err, c.starts)
	}
	c.wantRuns("1.1.0")
	n := 0
	c.onCall = func(string) {
		if n++; n == 5 {
			c.does["1.1.0"] = homeworker.About{Connected: true}
		}
	}
	if err := c.Update(t.Context(), true); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.0")
}

// The power is cut while a version is on trial.
func TestTrialGoesOn(t *testing.T) {
	for _, good := range []bool{true, false} {
		c := setup(t)
		c.installed("1.1.0", image("go 1"))
		c.publish("1.2.0", image("go 2"))
		if !good {
			c.does["1.2.0"] = homeworker.About{}
		}
		ctx, cut := context.WithCancel(t.Context())
		c.onCall = func(string) {
			if c.runs == "1.2.0" {
				cut()
			}
		}
		if err := c.Update(ctx, true); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if c.link(current) != "1.2.0" || c.proven() != "1.1.0" {
			t.Fatalf("%s and %s", c.link(current), c.proven())
		}
		// GitHub may be out of reach by then.
		c.onCall, c.tags = nil, nil
		if err := c.Update(t.Context(), true); (err == nil) != good {
			t.Error(err)
		}
		if good {
			c.wantRuns("1.2.0")
		} else {
			c.wantRuns("1.1.0")
		}
	}
}

// Or after the old version was put back, and before it was started.
func TestOldOneIsStarted(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.does["1.2.0"] = homeworker.About{}
	c.runs = "1.2.0"
	if err := c.Update(t.Context(), true); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.1.0")
}

// The command of that name is the one on trial, which mustn't decide about itself.
func TestTheProvenOneDecides(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.2.0", image("go 2"))
	ctx, cut := context.WithCancel(t.Context())
	c.onCall = func(string) {
		if c.runs == "1.2.0" {
			cut()
		}
	}
	c.Update(ctx, true)
	c.onCall = nil
	became := ""
	c.become = func(program string) error { became = program; return errors.New("it goes on there") }
	c.program = filepath.Join(c.Lib, "1.2.0", "apps-home")
	if err := c.Update(t.Context(), false); err == nil || became != filepath.Join(c.Lib, "1.1.0", "apps-home") || c.proven() != "1.1.0" {
		t.Errorf("%v, it became %q, and %s is proven", err, became, c.proven())
	}
	c.program = became
	if err := c.Update(t.Context(), false); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.0")
}

// One on trial may have worked for hours before it is judged.
func TestTrialThatGoesOnWaitsForBuilds(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	c.publish("1.2.0", image("go 2"))
	ctx, cut := context.WithCancel(t.Context())
	c.onCall = func(string) {
		if c.runs == "1.2.0" {
			cut()
		}
	}
	c.Update(ctx, true)
	c.onCall = nil
	c.does["1.2.0"] = homeworker.About{Connected: true, Busy: true}
	n := len(c.starts)
	if err := c.Update(t.Context(), true); err == nil || len(c.starts) != n {
		t.Errorf("a build was cut off: %v, %q", err, c.starts)
	}
	c.does["1.2.0"] = homeworker.About{Connected: true}
	if err := c.Update(t.Context(), true); err != nil {
		t.Error(err)
	}
	c.wantRuns("1.2.0")
}

// The power is cut when the command is gone already: it can be installed again.
func TestUninstallCutOff(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	systemctl := c.systemctl
	c.systemctl = func(ctx context.Context, args ...string) error {
		if _, err := os.Lstat(c.Bin); err != nil {
			panic("cut off")
		}
		return systemctl(ctx, args...)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("it wasn't cut off")
			}
		}()
		c.Uninstall(t.Context(), false, func(context.Context) error { return nil })
	}()
	c.systemctl, c.tags = systemctl, nil
	c.installed("1.1.0", image("go 1"))
	c.wantRuns("1.1.0")
}

func TestUninstall(t *testing.T) {
	c := setup(t)
	c.installed("1.1.0", image("go 1"))
	cleaned := false
	clean := func(context.Context) error { cleaned = true; return nil }
	joined := filepath.Join(c.Dir, "joined.json")
	os.WriteFile(joined, nil, 0o600)
	if err := c.Uninstall(t.Context(), false, clean); err == nil || cleaned {
		t.Error("it was removed while it is connected")
	}
	os.Remove(joined)
	data := filepath.Join(c.Dir, "trash", "recipes", "notes")
	os.MkdirAll(filepath.Dir(data), 0o700)
	os.WriteFile(data, nil, 0o600)
	os.WriteFile(c.Config, []byte("# mine\n"), 0o600)
	left := func() (all []string) {
		root := filepath.Dir(c.Dir)
		for _, d := range []string{"lib", "bin", "units", "state", "etc"} {
			filepath.WalkDir(filepath.Join(root, d), func(path string, e os.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					all = append(all, strings.TrimPrefix(path, root+"/"))
				}
				return nil
			})
		}
		return all
	}
	if err := c.Uninstall(t.Context(), false, clean); err != nil || !cleaned {
		t.Error(err)
	}
	if got := left(); !slices.Equal(got, []string{"state/trash/recipes/notes", "etc/config.toml"}) {
		t.Errorf("left: %q", got)
	}
	c.installed("1.1.1", image("go 1"))
	if b, _ := os.ReadFile(c.Config); string(b) != "# mine\n" {
		t.Errorf("the owner's file was replaced: %q", b)
	}
	if err := c.Uninstall(t.Context(), true, clean); err != nil || len(left()) > 0 {
		t.Errorf("%v, left: %q", err, left())
	}
}
