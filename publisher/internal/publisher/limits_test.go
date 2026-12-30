package publisher

import (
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
	next := time.Now().Add(23 * time.Hour).UTC().Format("2006-01-02 15:")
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
