package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What is merged decides whether there is a release, and its number.
func TestNextVersion(t *testing.T) {
	script, err := filepath.Abs("next-version.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATHS=ours go.mod", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %q: %v %s", name, args, err, out)
		}
		return string(out)
	}
	run("git", "init", "-q")
	run("git", "config", "maintenance.auto", "false") // it would go on after the test
	os.Mkdir(filepath.Join(dir, "ours"), 0o755)
	os.Mkdir(filepath.Join(dir, "theirs"), 0o755)
	merge := func(file, message string) {
		t.Helper()
		os.WriteFile(filepath.Join(dir, file), []byte(message), 0o644)
		run("git", "add", ".")
		run("git", "commit", "-q", "-m", message)
	}
	want := func(version, previous string) {
		t.Helper()
		all := ""
		if version != "" {
			all = "version=" + version + "\nprevious=" + previous + "\n"
		}
		if got := run(script); got != all {
			t.Errorf("%q, and it should be %q", got, all)
		}
	}
	merge("ours/a", "docs: nothing yet")
	want("", "")
	merge("ours/a", "fix(home-worker): the first")
	want("1.0.0", "")
	run("git", "tag", "home-worker/v1.0.0")
	run("git", "tag", "publisher/v7.0.0")
	want("", "")
	merge("theirs/a", "feat(publisher)!: something else")
	merge("ours/a", "chore: no fix: this")
	merge("ours/a_test.go", "fix: only a test")
	want("", "")
	merge("ours/a", "fix(home-worker): one")
	want("1.0.1", "1.0.0")
	merge("ours/a", "feat: two\n\nfix: it was wrong")
	merge("ours/a", "fix: three")
	want("1.1.0", "1.0.0")
	merge("go.mod", "refactor(x)!: four")
	want("2.0.0", "1.0.0")
	run("git", "tag", "home-worker/v1.10.0")
	run("git", "tag", "home-worker/v1.9.0")
	merge("ours/a", "fix: five\n\nBREAKING CHANGE: all of it")
	want("2.0.0", "1.10.0")
	// A run for an older commit, which comes late.
	run("git", "checkout", "-q", "home-worker/v1.0.0")
	merge("ours/b", "fix: elsewhere")
	if got := strings.TrimSpace(run(script)); got != "" {
		t.Errorf("an older commit would be released as %q", got)
	}
}

// Otherwise it would look as if no release were due.
func TestNextVersionFails(t *testing.T) {
	for name, fails := range map[string]string{"go": "-deps", "git": "log"} {
		t.Run(name, func(t *testing.T) {
			real, err := exec.LookPath(name)
			if err != nil {
				t.Fatal(err)
			}
			run := func(fails string) (string, error) {
				dir := t.TempDir()
				os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\ncase \" $* \" in *\" "+fails+" \"*) exit 1;; esac\nexec "+real+" \"$@\"\n"), 0o755)
				cmd := exec.Command("bash", "next-version.sh")
				cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			if out, err := run("nothing"); err != nil {
				t.Fatal(err, out)
			}
			if out, err := run(fails); err == nil {
				t.Errorf("%s failed, and it said %q", name, out)
			}
		})
	}
}
