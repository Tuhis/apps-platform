package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Agents tell the operator when the platform itself gets in their way
// (docs/06-agent-feedback.md). A note's text is untrusted, and is kept in its
// table alone: never in the audit log, the log or a notification.

const (
	maxNote  = 2000 // characters
	keepNote = 365 * 24 * time.Hour
)

var noteKinds = []string{"error", "unclear", "missing"}

// maxNotes doesn't go through noted: the operator has five notes to read
// already, and was told of the first.
var maxNotes = atMost{5, 24 * time.Hour, "feedback.sent", "notes to the operator"}

// SendFeedback keeps a note for the operator. client is what the agent calls
// itself. removed is how much of the text looked like secrets.
func (p *Publisher) SendFeedback(ctx context.Context, u User, client, kind, app, text string) (id int64, removed int, err error) {
	if !slices.Contains(noteKinds, kind) {
		return 0, 0, refuse("kind must be error, unclear or missing")
	}
	if n := utf8.RuneCountInString(text); n > maxNote {
		return 0, 0, refuse("the text has %d characters, and the most is %d. Shorten it", n, maxNote)
	}
	// Cleaned first, or an invisible character could hide a secret.
	text, removed = withoutSecrets(strings.TrimSpace(clean(text)))
	if text == "" {
		return 0, 0, refuse("the text is empty")
	}
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		a, state, about := &App{}, "", ""
		if app != "" {
			var err error
			if a, err = ownApp(ctx, tx, u, app); err != nil {
				var told *userError
				if errors.As(err, &told) {
					return refuse("%s. If the note isn't about one of the person's apps, leave app out", told.text)
				}
				return err
			}
			about = " about " + a.Name
			if a.Newest > 0 {
				v, err := getVersion(ctx, tx, a.Name, a.Newest)
				if err != nil {
					return err
				}
				state = v.State
			}
		}
		if err := maxNotes.allow(ctx, tx, u); err != nil {
			return err
		}
		now := time.Now()
		var before bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM audit WHERE user_id = $1 AND event = $2 AND time > $3)`,
			u.ID, maxNotes.event, now.Add(-maxNotes.in).Unix()).Scan(&before); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO feedback (time, user_id, kind, app, live, newest, state, client, text)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
			now.Unix(), u.ID, kind, a.Name, a.Live, a.Newest, state, clientName(client), text).Scan(&id); err != nil {
			return err
		}
		message := ""
		if !before {
			message = fmt.Sprintf("%s's agent sent feedback%s (note %d)", u.Name, about, id)
		}
		return p.audit(ctx, tx, u, "", maxNotes.event, fmt.Sprintf("note %d", id), message)
	})
	return id, removed, err
}

// clientName makes one line of a User-Agent, and a short one.
func clientName(s string) string {
	s = strings.Join(strings.Fields(clean(s)), " ")
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "")
	}
	return s
}

var keyRE = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)

// withoutSecrets replaces what looks like a key or a token: a long run with
// both letters and digits. It also hits commit hashes, and misses passwords.
func withoutSecrets(s string) (string, int) {
	n := 0
	return keyRE.ReplaceAllStringFunc(s, func(run string) string {
		if !strings.ContainsAny(run, "0123456789") || strings.Trim(run, "0123456789_-") == "" {
			return run
		}
		n++
		return "[removed]"
	}), n
}

func (p *Publisher) feedbackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /feedback", func(rw http.ResponseWriter, r *http.Request) {
		text, err := p.feedback(r.Context())
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprint(rw, text)
	})
	mux.HandleFunc("POST /feedback-delete/{id}", func(rw http.ResponseWriter, r *http.Request) {
		if err := p.deleteFeedback(context.WithoutCancel(r.Context()), r.PathValue("id")); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		fmt.Fprintln(rw, "done")
	})
}

// feedback is every note, the newest first. What the agent and its client wrote
// is between marks; the rest is the publisher's own, or from the login.
func (p *Publisher) feedback(ctx context.Context) (string, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT feedback.id, time, kind, users.name, user_id, app, live, newest, state, client, text
		FROM feedback JOIN users ON users.id = user_id ORDER BY feedback.id DESC`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id, at int64
		var live, newest int
		var kind, name, user, app, state, client, text string
		if err := rows.Scan(&id, &at, &kind, &name, &user, &app, &live, &newest, &state, &client, &text); err != nil {
			return "", err
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "%d  %s UTC  %s  %s (%s)", id, time.Unix(at, 0).UTC().Format("2006-01-02 15:04"), kind, name, user)
		switch {
		case app == "":
		case newest == 0:
			fmt.Fprintf(&b, "  %s: never deployed", app)
		case live == 0:
			fmt.Fprintf(&b, "  %s: none live, newest %d, %s", app, newest, state)
		default:
			fmt.Fprintf(&b, "  %s: live %d, newest %d, %s", app, live, newest, state)
		}
		b.WriteString(untrusted("The note", "Client: "+clean(client)+"\n"+clean(text)))
	}
	if b.Len() == 0 {
		b.WriteString("No notes.")
	}
	b.WriteString("\n")
	return b.String(), rows.Err()
}

func (p *Publisher) deleteFeedback(ctx context.Context, id string) error {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return refuse("a note's number is needed, as `admin feedback` shows it")
	}
	return inTx(ctx, p.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM feedback WHERE id = $1`, n)
		if err != nil {
			return err
		}
		if gone, _ := r.RowsAffected(); gone == 0 {
			return refuse("there is no note %d", n)
		}
		return p.audit(ctx, tx, operator, "", "feedback.deleted", fmt.Sprintf("note %d", n), "")
	})
}
