package publisher

import (
	"strings"
	"testing"
	"time"
)

// age makes what was recorded so far older.
func (e *env) age(by time.Duration) {
	e.t.Helper()
	if _, err := e.p.db.Exec(`UPDATE audit SET time = time - $1`, int64(by.Seconds())); err != nil {
		e.t.Fatal(err)
	}
}

func TestDeletionOfAnUnpublishedAppIsQuiet(t *testing.T) {
	e := setup(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.must(anna, "delete_app", args{"app": "todo"})
	if got := e.events("todo"); got != "" {
		t.Errorf("notifications: %q", got)
	}
	e.publish(anna, "todo")
	e.must(anna, "delete_app", args{"app": "todo"})
	if got := e.events("todo"); got != "anna published todo; anna deleted todo" {
		t.Errorf("notifications: %q", got)
	}
	// Not because it was published in an earlier life.
	e.must(anna, "create_app", args{"name": "todo"})
	e.must(anna, "delete_app", args{"app": "todo"})
	if got := e.events("deleted"); got != "anna deleted todo" {
		t.Errorf("notifications: %q", got)
	}
}

func TestCreationsPerDay(t *testing.T) {
	first, second, _ := two(t)
	for i := range 10 {
		e := []*env{first, second}[i%2]
		e.must(anna, "create_app", args{"name": "todo"})
		e.must(anna, "delete_app", args{"app": "todo"})
		if i == 0 {
			first.age(time.Hour)
		}
	}
	// From what was recorded, not from now: the minute, or the hour, may have changed since.
	var oldest int64
	if err := first.p.db.QueryRow(`SELECT min(time) FROM audit WHERE event = 'app.created'`).Scan(&oldest); err != nil {
		t.Fatal(err)
	}
	next := time.Unix(oldest, 0).Add(24*time.Hour + time.Minute).UTC().Format("2006-01-02 15:04")
	for _, e := range []*env{first, second} {
		e.refused(anna, "create_app", args{"name": "todo"}, "Don't try again now")
		e.refused(anna, "create_app", args{"name": "another"}, next)
	}
	if got := first.events("anna reached"); got != "anna reached a limit: new apps" {
		t.Errorf("notifications: %q", got)
	}
	first.must(bob, "create_app", args{"name": "bobs"})
	first.age(23*time.Hour + time.Minute) // only the first is a day old
	first.must(anna, "create_app", args{"name": "todo"})
	first.refused(anna, "create_app", args{"name": "another"}, "Don't try again now")
	// Whatever the limit, what is there can go.
	first.must(anna, "delete_app", args{"app": "todo"})
}

func TestOneLimitNotificationPerDay(t *testing.T) {
	e := setup(t)
	e.must(anna, "list_apps", nil)
	u := User{anna.id, anna.name}
	for range 2 {
		for _, app := range []string{"one", "two"} {
			for _, what := range []string{"apples", "pears"} {
				if err := e.p.noted(t.Context(), u, app, overLimit(what, "too many")); err == nil {
					t.Fatal("no refusal")
				}
			}
		}
	}
	count := func() (n int) {
		if err := e.p.db.QueryRow(`SELECT count(*) FROM audit WHERE event = 'limit.reached'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := e.events("limit"); got != "anna reached a limit: apples" || count() != 2 {
		t.Errorf("%d recorded, notifications: %q", count(), got)
	}
	e.age(25 * time.Hour)
	e.p.noted(t.Context(), u, "one", overLimit("pears", "too many"))
	if got := e.events("limit"); got != "anna reached a limit: apples; anna reached a limit: pears" {
		t.Errorf("notifications: %q", got)
	}
	// Other refusals are not limits.
	e.p.noted(t.Context(), u, "one", refuse("no"))
	if count() != 3 {
		t.Error(count(), "recorded")
	}
}

// did records that anna did something n times, just now.
func (e *env) did(event string, n int) {
	e.t.Helper()
	if _, err := e.p.db.Exec(`INSERT INTO audit (time, user_id, app, event, detail) SELECT unixepoch(), $1, 'todo', $2, '' FROM generate_series(1, $3)`, anna.id, event, n); err != nil {
		e.t.Fatal(err)
	}
}

func TestDeploymentsPerDay(t *testing.T) {
	e := setup(t)
	e.must(anna, "create_app", args{"name": "todo"})
	e.did("deploy.started", 199)
	last := args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")}
	e.must(anna, "deploy", last)
	over := args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "FROM scratch")}
	e.refused(anna, "deploy", over, "Don't try again now")
	e.refused(anna, "deploy", over, "Tell the person")
	// An answer that got lost can still be asked for again.
	if text := e.must(anna, "deploy", last); !strings.Contains(text, "Version 1 of") {
		t.Error(text)
	}
	if got := e.events("limit"); got != "anna reached a limit: deployments" {
		t.Errorf("notifications: %q", got)
	}
	e.publish(bob, "bobs")
	// The refusal didn't cost the upload.
	e.age(25 * time.Hour)
	if text := e.must(anna, "deploy", over); !strings.Contains(text, "Version 2 of") {
		t.Error(text)
	}
}

func TestDeploymentsAtTheSameTime(t *testing.T) {
	first, second, _ := two(t)
	u := User{anna.id, anna.name}
	deploy := func(e *env, app string) error {
		_, err := e.p.Deploy(t.Context(), u, app, e.upload(anna, app, "Dockerfile", "slow"))
		return err
	}
	for _, app := range []string{"one", "two", "three"} {
		first.must(anna, "create_app", args{"name": app})
	}
	for _, app := range []string{"one", "two"} {
		if err := deploy(first, app); err != nil {
			t.Fatal(err)
		}
	}
	if err := deploy(second, "three"); err == nil || !strings.Contains(err.Error(), "2 deployments under way") {
		t.Fatal(err)
	}
	first.publish(bob, "bobs")
	first.worker.Lock()
	first.worker.release = true
	first.worker.Unlock()
	first.waitFor("the deployments", func() bool {
		all, err := first.p.allUnfinished(t.Context())
		return err == nil && len(all) == 0
	})
	if err := deploy(second, "three"); err != nil {
		t.Fatal(err)
	}
	if got := first.events("limit"); got != "" {
		t.Errorf("notifications: %q", got)
	}
}

func TestRollbacksPerDay(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.must(anna, "rollback", args{"app": "todo", "version": 1})
	e.did("rollback.started", 48)
	// One that fails has restarted the app too.
	e.worker.Lock()
	e.worker.apps["todo"].states[1] = "failed"
	e.worker.Unlock()
	e.refused(anna, "rollback", args{"app": "todo", "version": 1}, "no longer has version 1")
	e.refused(anna, "rollback", args{"app": "todo", "version": 1}, "Don't try again now")
	if got := e.events("limit"); got != "anna reached a limit: rollbacks" {
		t.Errorf("notifications: %q", got)
	}
}

func TestDataDownloadsPerDay(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	e.worker.apps["todo"].data = []byte("a tar")
	e.did("data.downloaded", 19)
	text := e.must(anna, "download_data", args{"app": "todo"})
	if status, _ := e.browse(anna, "GET", "/apps/todo/data", nil, nil); status != 200 {
		t.Fatal(status)
	}
	// The command that the agent has got meanwhile, the tool and the console.
	h := map[string]string{"Download-Token": find(t, `Download-Token: (\w+)`, text)}
	if status, got := e.request("GET", find(t, `(/downloads/\w+)`, text), h, nil); status != 400 || !strings.Contains(got, "Don't try again now") {
		t.Error(status, got)
	}
	e.refused(anna, "download_data", args{"app": "todo"}, "Tell the person")
	if status, got := e.browse(anna, "GET", "/apps/todo/data", nil, nil); status != 400 || !strings.Contains(got, "20 data downloads") || strings.Contains(got, "Tell the person") {
		t.Error(status, got)
	}
	if got := e.events("limit"); got != "anna reached a limit: data downloads" {
		t.Errorf("notifications: %q", got)
	}
}

func TestUploadsPerHour(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo") // one upload
	e.did("upload.started", 98)
	files := args{"app": "todo", "files": []args{{"path": "Dockerfile", "content": "FROM scratch"}}}
	last := e.must(anna, "put_files", files)
	e.refused(anna, "put_files", files, "100 uploads in an hour")
	e.refused(anna, "prepare_upload", args{"app": "todo"}, "Don't try again now")
	e.refused(anna, "prepare_upload", args{"app": "todo"}, "Tell the person")
	if got := e.events("limit"); got != "anna reached a limit: uploads" {
		t.Errorf("notifications: %q", got)
	}
	e.publish(bob, "bobs")
	// What has arrived can still be deployed.
	e.must(anna, "deploy", args{"app": "todo", "upload_id": find(t, `upload_id:? (\w+)`, last)})
	e.age(time.Hour + time.Minute)
	e.must(anna, "prepare_upload", args{"app": "todo"})
}
