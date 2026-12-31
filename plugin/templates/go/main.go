package main

import (
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	_ "time/tzdata" // time zones, and below certificates: the image has neither

	_ "golang.org/x/crypto/x509roots/fallback"
	_ "modernc.org/sqlite"
)

// The pages are part of the program, which is the only file in the image.
//
//go:embed public
var public embed.FS

var db *sql.DB

func main() {
	// Only /data survives a restart. It is copied before each update.
	var err error
	if db, err = sql.Open("sqlite", "/data/app.db"); err != nil {
		log.Fatal(err)
	}
	// SQLite has one writer at a time. With one connection, requests take turns
	// instead of failing with "database is locked". So read a query's rows to
	// their end, or close them, before you start the next one.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), text TEXT NOT NULL);
	`); err != nil {
		log.Fatal(err)
	}

	pages, err := fs.Sub(public, "public")
	if err != nil {
		log.Fatal(err)
	}
	http.Handle("GET /", http.FileServerFS(pages))
	http.HandleFunc("GET /api/notes", withUser(listNotes))
	http.HandleFunc("POST /api/notes", withUser(addNote))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Fatal(http.ListenAndServe("0.0.0.0:"+port, nil))
}

// First and last name, which people choose themselves and which can be missing.
// Then it is the username. Go reads the headers as the UTF-8 that they are.
func nameOf(r *http.Request) string {
	h := r.Header
	if full := strings.TrimSpace(h.Get("X-Apps-First-Name") + " " + h.Get("X-Apps-Last-Name")); full != "" {
		return full
	}
	if username := h.Get("X-Apps-User"); username != "" {
		return username
	}
	return "someone"
}

// Everybody who gets here has logged in. X-Apps-User-Id never changes, so use it
// as the key. The names are for showing, and can change. A request has only the
// caller's own, so keep the latest one here to show it to others.
func withUser(next func(w http.ResponseWriter, r *http.Request, userID string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID := r.Header.Get("X-Apps-User-Id")
		if _, err := db.Exec(`INSERT INTO users (id, name) VALUES (?, ?)
			ON CONFLICT (id) DO UPDATE SET name = excluded.name WHERE name <> excluded.name`, userID, nameOf(r)); err != nil {
			fail(w, r, err)
			return
		}
		next(w, r, userID)
	}
}

type note struct {
	ID   int64  `json:"id"`
	User string `json:"user"`
	Text string `json:"text"`
	Mine bool   `json:"mine"`
}

func listNotes(w http.ResponseWriter, r *http.Request, userID string) {
	rows, err := db.Query(`SELECT notes.id, name, text, user_id = ? FROM notes
		JOIN users ON users.id = user_id ORDER BY notes.id DESC LIMIT 100`, userID)
	if err != nil {
		fail(w, r, err)
		return
	}
	defer rows.Close()
	notes := []note{}
	for rows.Next() {
		var n note
		if err := rows.Scan(&n.ID, &n.User, &n.Text, &n.Mine); err != nil {
			fail(w, r, err)
			return
		}
		notes = append(notes, n)
	}
	if err := rows.Err(); err != nil {
		fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, notes)
}

func addNote(w http.ResponseWriter, r *http.Request, userID string) {
	var body struct{ Text string }
	// A body that isn't JSON leaves the text empty.
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 100<<10)).Decode(&body)
	text := []rune(strings.TrimSpace(body.Text))
	if len(text) == 0 {
		reply(w, http.StatusBadRequest, map[string]string{"error": "Write something first."})
		return
	}
	if _, err := db.Exec("INSERT INTO notes (user_id, text) VALUES (?, ?)", userID, string(text[:min(len(text), 500)])); err != nil {
		fail(w, r, err)
		return
	}
	reply(w, http.StatusCreated, struct{}{})
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// fail puts the reason in the log, where get_logs finds it, and not in the answer.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	reply(w, http.StatusInternalServerError, map[string]string{"error": "Something went wrong."})
}
