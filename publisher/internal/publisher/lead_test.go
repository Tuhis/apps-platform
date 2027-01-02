package publisher

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// two returns the env, whose own copy leads, and a second env for another copy
// of the same publisher.
func two(t *testing.T) (first, second *env, stopSecond func()) {
	e := setup(t)
	o := *e
	o.p, o.url, stopSecond = e.another()
	return e, &o, stopSecond
}

func TestEitherCopyWillDo(t *testing.T) {
	first, second, _ := two(t)
	first.must(anna, "create_app", args{"name": "todo"})
	id := second.upload(anna, "todo", "Dockerfile", "FROM scratch")
	if text := first.must(anna, "deploy", args{"app": "todo", "upload_id": id}); !strings.Contains(text, "was deployed") {
		t.Fatal(text)
	}
	// The one that doesn't lead takes the order, and hears the end of it.
	id = first.upload(anna, "todo", "Dockerfile", "FROM scratch", "a", "b")
	if text := second.must(anna, "deploy", args{"app": "todo", "upload_id": id}); !strings.Contains(text, "Version 2 of todo was deployed") {
		t.Fatal(text)
	}
	unlock, err := first.p.lock(t.Context(), "todo")
	if err != nil {
		t.Fatal(err)
	}
	second.refused(anna, "delete_app", args{"app": "todo"}, "another change to todo is under way")
	unlock()
	second.must(anna, "delete_app", args{"app": "todo"})
}

func TestTheOtherCopyFinishesADeployment(t *testing.T) {
	first, second, _ := two(t)
	first.must(anna, "create_app", args{"name": "todo"})
	id := first.upload(anna, "todo", "Dockerfile", "slow")
	first.p.wait = 100 * time.Millisecond
	if text := first.must(anna, "deploy", args{"app": "todo", "upload_id": id}); !strings.Contains(text, "still running") {
		t.Fatal(text)
	}
	if second.p.leading.Load() {
		t.Fatal("two leaders")
	}
	first.stop()
	first.waitFor("the other to lead", second.p.leading.Load)
	first.worker.Lock()
	first.worker.release = true
	first.worker.Unlock()
	first.waitFor("the deployment", func() bool {
		return strings.Contains(second.must(anna, "get_deployment", args{"app": "todo", "version": 1}), "was deployed")
	})
	if got := second.events("published"); got != "anna published todo" {
		t.Fatal(got)
	}
}

// For a moment after a failure, two may do the leader's work.
func TestTwoLeadersAnnounceOnce(t *testing.T) {
	first, second, _ := two(t)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); second.p.Follow(ctx) }()
	defer func() { stop(); <-ended }()
	for i := range 5 {
		app := fmt.Sprintf("app%d", i)
		first.must(anna, "create_app", args{"name": app})
		first.must(anna, "deploy", args{"app": app, "upload_id": first.upload(anna, app, "Dockerfile", "FROM scratch")})
	}
	time.Sleep(50 * time.Millisecond)
	if got := first.events("published"); strings.Count(got, "published") != 5 {
		t.Fatal(got)
	}
}

func TestALeaderWithoutADatabaseStops(t *testing.T) {
	first, second, _ := two(t)
	var pid int
	if err := first.p.db.QueryRow(`SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	for range 3 { // whoever leads next
		if _, err := first.p.db.Exec(`SELECT pg_terminate_backend($1)`, pid); err != nil {
			t.Fatal(err)
		}
		first.waitFor("a new leader", func() bool {
			var now int
			return first.p.db.QueryRow(`SELECT coalesce(max(pid), 0) FROM pg_locks WHERE locktype = 'advisory' AND granted AND pid != $1 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`, pid).Scan(&now) == nil &&
				now != 0 && func() bool { pid = now; return true }()
		})
		first.waitFor("one leader", func() bool { return first.p.leading.Load() != second.p.leading.Load() })
	}
	first.publish(anna, "todo")
}

func TestLimitsHoldAcrossCopies(t *testing.T) {
	first, second, _ := two(t)
	u := User{anna.id, anna.name}
	first.p.Seen(t.Context(), u)
	var all sync.WaitGroup
	for i := range 12 {
		all.Go(func() {
			[]*Publisher{first.p, second.p}[i%2].CreateApp(t.Context(), u, fmt.Sprintf("app%d", i), "")
		})
	}
	all.Wait()
	var n int
	if err := first.p.db.QueryRow(`SELECT count(*) FROM apps`).Scan(&n); err != nil || n != maxApps {
		t.Fatal(n, err)
	}
}

func TestBytesThatTheDatabaseRefuses(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.refused(anna, "get_logs", args{"app": "to\x00do"}, "you have no app called")
	e.refused(anna, "deploy", args{"app": "todo", "upload_id": "a\x00"}, "has no upload")
	e.refused(anna, "get_deployment", args{"app": "todo", "version": 1 << 40}, "has no version")
	for _, path := range []string{"/uploads/%00", "/downloads/%ff"} {
		method := map[bool]string{true: "PUT", false: "GET"}[strings.HasPrefix(path, "/u")]
		if status, text := e.request(method, path, nil, nil); status != 400 || !strings.Contains(text, "token is wrong") {
			t.Error(path, status, text)
		}
	}
}

func TestImport(t *testing.T) {
	old, data := t.TempDir(), t.TempDir()
	db, err := sql.Open("sqlite", "file:"+old+"/publisher.db?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile("testdata/sqlite.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	defer db.Close() // still open: a crash leaves the newest rows in the WAL as well
	os.MkdirAll(old+"/sources/todo", 0o700)
	os.MkdirAll(old+"/uploads", 0o700)
	source := pack("Dockerfile", "FROM scratch", "a", "one")
	os.WriteFile(old+"/sources/todo/2.tar.gz", source, 0o600)
	os.WriteFile(old+"/uploads/"+strings.Repeat("a", 32)+".tar.gz", source, 0o600)

	e := setup(t)
	e.stop()
	e.cfg.DataDir, e.cfg.DatabaseURL = data, testDB(t)
	log := slog.New(slog.DiscardHandler)
	if err := Import(t.Context(), e.cfg.DatabaseURL, data, t.TempDir(), log); err == nil {
		t.Fatal("imported from an empty directory")
	}
	// A file that takes longer than a transaction may idle.
	slow := old + "/uploads/slow"
	if err := syscall.Mkfifo(slow, 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		w, err := os.OpenFile(slow, os.O_WRONLY, 0)
		if err == nil {
			time.Sleep(2 * time.Second)
			w.Close()
		}
	}()
	if err := Import(t.Context(), e.cfg.DatabaseURL+"?idle_in_transaction_session_timeout=1000", data, old, log); err != nil {
		t.Fatal(err)
	}
	os.Remove(slow)
	if err := Import(t.Context(), e.cfg.DatabaseURL, data, old, log); err != nil { // changes nothing
		t.Fatal(err)
	}
	// From where the files are to stay.
	if err := Import(t.Context(), testDB(t), old, old, log); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(old + "/sources/todo/2.tar.gz"); !bytes.Equal(b, source) {
		t.Fatal("a file changed")
	}
	e.start()
	if text := e.must(anna, "list_apps", nil); !strings.Contains(text, "todo") || strings.Contains(text, "gone") {
		t.Fatal(text)
	}
	if got := e.events(""); got != "anna published todo" {
		t.Fatal(got)
	}
	// An upload from before, and a version after the old ones.
	e.worker.apps["todo"] = &fakeApp{last: 2, current: 2, states: map[int]string{2: "live"}, files: map[int]map[string]string{}, secrets: map[string]string{}}
	if text := e.must(anna, "deploy", args{"app": "todo", "upload_id": strings.Repeat("a", 32)}); !strings.Contains(text, "Version 3 of todo was deployed") {
		t.Fatal(text)
	}
	e.must(anna, "put_files", args{"app": "todo", "base_version": 2, "files": []args{{"path": "b", "content": "two"}}})
	e.refused(bob, "create_app", args{"name": "gone"}, "taken")
	e.refused(anna, "prepare_upload", args{"app": "halted"}, "the operator has stopped halted")
	if left, _ := filepath.Glob(old + "/sources/todo/*"); len(left) != 1 {
		t.Fatal("the old directory changed")
	}
}
