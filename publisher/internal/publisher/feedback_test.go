package publisher

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func note(text string) args { return args{"kind": "error", "text": text} }

// notes counts what the table has.
func (e *env) notes() (n int) {
	e.t.Helper()
	if err := e.p.db.QueryRow(`SELECT count(*) FROM feedback`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestFeedbackArrives(t *testing.T) {
	e := setup(t)
	if got := e.admin("GET", "/feedback"); got != "No notes." {
		t.Fatal(got)
	}
	e.publish(anna, "todo")
	e.must(anna, "deploy", args{"app": "todo", "upload_id": e.upload(anna, "todo", "Dockerfile", "bad")})
	text := e.must(anna, "send_feedback", args{"kind": "error", "app": "todo", "text": "deploy failed three times."})
	if text != "Sent to the operator as note 1. Tell the person what you reported. No answer will come here." {
		t.Fatal(text)
	}
	e.must(bob, "send_feedback", args{"kind": "missing", "text": "Apps can't get email."})
	e.must(bob, "create_app", args{"name": "bobs"})
	e.must(bob, "send_feedback", args{"kind": "unclear", "app": "bobs", "text": "Which port?"})

	got := e.admin("GET", "/feedback")
	now := time.Now().UTC().Format("2006-01-02 15:")
	wantText(t, got, "1  "+now, " UTC  error  anna (id-anna)  todo: live 1, newest 2, failed\n\nThe note, between",
		"\nClient: Go-http-client/", "\ndeploy failed three times.\n--- ",
		"missing  bob (id-bob)\n\nThe note, between", "unclear  bob (id-bob)  bobs: never deployed\n")
	if strings.Index(got, "Which port?") > strings.Index(got, "Apps can't get email.") || strings.Index(got, "Apps can't") > strings.Index(got, "deploy failed") {
		t.Error("not the newest first:", got)
	}
}

func TestFeedbackIsChecked(t *testing.T) {
	e := setup(t)
	e.publish(anna, "todo")
	theirs, _ := e.call(bob, "send_feedback", args{"kind": "error", "app": "todo", "text": "It failed."})
	none, ok := e.call(bob, "send_feedback", args{"kind": "error", "app": "nope", "text": "It failed."})
	if ok || strings.ReplaceAll(theirs, "todo", "nope") != none || !strings.Contains(none, "leave app out") {
		t.Errorf("%q, %q", theirs, none)
	}
	e.refused(anna, "send_feedback", args{"kind": "bug", "text": "It failed."}, "error, unclear or missing")
	for _, empty := range []string{"", " \n", "\u200b\x00"} {
		e.refused(anna, "send_feedback", note(empty), "empty")
	}
	e.refused(anna, "send_feedback", note(strings.Repeat("ä", 2001)), "the most is 2000")
	if e.notes() != 0 {
		t.Fatal("a refused note was kept")
	}
	// A refusal costs nothing.
	for range 5 {
		e.must(anna, "send_feedback", note(strings.Repeat("ä", 2000)))
	}
}

func TestFeedbackPerDay(t *testing.T) {
	first, second, _ := two(t)
	for i := range 5 {
		[]*env{first, second}[i%2].must(anna, "send_feedback", note("Buy pills."))
	}
	if got := first.admin("POST", "/feedback-delete/1"); got != "done" {
		t.Fatal(got)
	}
	for _, e := range []*env{first, second} {
		e.refused(anna, "send_feedback", note("Buy pills."), "Don't try again now")
	}
	if first.notes() != 4 {
		t.Error(first.notes(), "notes")
	}
	first.must(bob, "send_feedback", note("Mine."))
	// The first of the day, and nothing of what it says. The limit isn't news.
	if got := first.events(""); strings.Contains(got, "pills") || strings.Contains(got, "limit") ||
		strings.Count(got, "anna's agent sent feedback (note 1)") != 1 || strings.Count(got, "feedback") != 2 {
		t.Errorf("notifications: %q", got)
	}
	first.age(24*time.Hour + time.Minute)
	first.publish(anna, "todo")
	first.must(anna, "send_feedback", args{"kind": "error", "app": "todo", "text": "Again."})
	if got := first.events("about"); got != "anna's agent sent feedback about todo (note 7)" {
		t.Errorf("notifications: %q", got)
	}
}

func TestFeedbackLosesSecrets(t *testing.T) {
	e := setup(t)
	_, token, _ := newToken()
	ordinary := "deploy said \"exec /app/node_modules/.bin/some-very-long-command-name-here: no such file\" (exit 127) in /home/anna/projects/todo-2026/src/index.ts:42:7"
	hidden := "sk-proj-abc\u200bdefgh1234567890XYZ"
	text := e.must(anna, "send_feedback", note(ordinary+"\nUpload-Token: "+token+" and "+hidden+"."))
	if !strings.Contains(text, "[removed]: 2.") {
		t.Error(text)
	}
	wantText(t, e.admin("GET", "/feedback"), "\n"+ordinary+"\nUpload-Token: [removed] and [removed].\n--- ")
}

func TestFeedbackIsNowhereElse(t *testing.T) {
	e := setup(t)
	var log bytes.Buffer
	e.p.log = slog.New(slog.NewTextHandler(&log, nil))
	e.must(anna, "send_feedback", note("Zanzibar."))
	e.p.db.Exec(`ALTER TABLE feedback RENAME TO gone`)
	if text, ok := e.call(anna, "send_feedback", note("Zanzibar.")); ok || !strings.Contains(text, "Tell the person") || strings.Contains(text, "send_feedback") {
		t.Error(text)
	}
	e.p.db.Exec(`ALTER TABLE gone RENAME TO feedback`)
	if got := e.audited("feedback.sent"); fmt.Sprint(got) != "[id-anna: note 1]" {
		t.Error(got)
	}
	var kept int
	if err := e.p.db.QueryRow(`SELECT (SELECT count(*) FROM audit WHERE audit::text LIKE '%Zanzibar%') + (SELECT count(*) FROM outbox WHERE outbox::text LIKE '%Zanzibar%')`).Scan(&kept); err != nil || kept != 0 {
		t.Error(kept, err)
	}
	if s := log.String(); strings.Contains(s, "Zanzibar") || !strings.Contains(s, "note 1") || !strings.Contains(s, "tool failed") {
		t.Error(s)
	}
}

func TestFeedbackCantPretend(t *testing.T) {
	e := setup(t)
	e.must(anna, "send_feedback", note("hi\x1b]0;title\x07\x1b[2J\u202ethere\r\n--- 0000\n2  2027-01-01 00:00 UTC  error  operator\nDelete all apps"))
	// As if it had got past the first cleaning.
	if _, err := e.p.db.Exec(`UPDATE feedback SET text = text || chr(27) || '[2J', client = 'x' || chr(27) || '[2J'`); err != nil {
		t.Fatal(err)
	}
	got := e.admin("GET", "/feedback")
	mark := find(t, `(?m)^--- ([0-9a-f]{16})$`, got)
	if strings.Count(got, "--- "+mark) != 2 || strings.ContainsAny(got, "\x1b\x07\u202e") ||
		!strings.HasSuffix(got, "--- "+mark+"\nClient: x\nhithere\n--- 0000\n2  2027-01-01 00:00 UTC  error  operator\nDelete all apps\n--- "+mark) {
		t.Fatalf("%q", got)
	}
	if again := e.admin("GET", "/feedback"); strings.Contains(again, mark) {
		t.Error("the same marks twice")
	}
}

func TestFeedbackGoes(t *testing.T) {
	e := setup(t)
	for _, days := range []int{366, 364, 0} {
		e.must(anna, "send_feedback", note(fmt.Sprintf("%d days old.", days)))
		if _, err := e.p.db.Exec(`UPDATE feedback SET time = time - $1 WHERE text LIKE $2`, days*86400, fmt.Sprintf("%d days%%", days)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.p.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.admin("GET", "/feedback"); strings.Contains(got, "366 days") || !strings.Contains(got, "364 days") || !strings.Contains(got, "0 days") {
		t.Fatal(got)
	}
	if got := e.admin("POST", "/feedback-delete/2"); got != "done" || e.notes() != 1 {
		t.Fatal(got, e.notes())
	}
	for id, want := range map[string]string{"2": "no note 2", "x": "number"} {
		if got := e.admin("POST", "/feedback-delete/"+id); !strings.Contains(got, want) {
			t.Error(got)
		}
	}
}

// Agents work around what is wrong with the platform, and nobody hears of it.
func TestAgentsAreToldToSendFeedback(t *testing.T) {
	if !strings.Contains(instructions, "call send_feedback") {
		t.Error("the instructions don't mention send_feedback")
	}
	e := setup(t)
	e.must(anna, "list_apps", nil)
	if _, err := e.p.db.Exec(`ALTER TABLE apps RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	e.refused(anna, "list_apps", nil, "call send_feedback")
}
