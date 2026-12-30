package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Import moves what a publisher from before Postgres kept in the directory old
// to the database and to dataDir. It does nothing if the database has users
// already, so it can run at every start. It changes nothing in old, except that
// SQLite may tidy up after a crash. Nothing else may use either meanwhile.
//
// It can go, together with SQLite, once nobody has such a directory.
func Import(ctx context.Context, databaseURL, dataDir, old string, log *slog.Logger) error {
	file := filepath.Join(old, "publisher.db")
	if _, err := os.Stat(file); err != nil {
		return err // or it would make an empty one
	}
	db, locks, inner, err := openDB(databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	defer locks.Close()
	defer inner.Close()
	from, err := sql.Open("sqlite", "file:"+file+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer from.Close()

	return inTx(ctx, db, func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&used); err != nil {
			return err
		}
		if used {
			log.Info("nothing to import: the database is in use")
			return nil
		}
		// Copying the files can take longer than openDB lets a transaction idle.
		if _, err := tx.ExecContext(ctx, `SET LOCAL idle_in_transaction_session_timeout = 0`); err != nil {
			return err
		}
		// Before the rows, which commit last and say that all of it is there.
		files := 0
		for _, d := range []string{"uploads", "sources"} {
			n, err := copyTree(filepath.Join(dataDir, d), filepath.Join(old, d))
			if err != nil {
				return err
			}
			files += n
		}
		// In the order that the references between them need.
		for _, t := range []struct{ name, columns, from string }{
			{"users", "id, name, first_seen", ""},
			{"apps", "name, owner, created, deleted, stopped, announced, live, last", ""},
			{"versions", "app, version, upload, created, state, error, log, output", ""},
			{"uploads", "id, seq, app, token, expires, ready", "id, rowid, app, token, expires, ready"},
			{"downloads", "id, app, version, token, expires", ""},
			{"audit", "id, time, user_id, app, event, detail", "id, time, user, app, event, detail"},
			{"outbox", "id, time, recipient, event, message, url, sent", ""},
			{"log_positions", "app, position", ""},
		} {
			if t.from == "" {
				t.from = t.columns
			}
			n, err := copyRows(ctx, tx, from, t.name, t.columns, t.from)
			if err != nil {
				return fmt.Errorf("%s: %w", t.name, err)
			}
			log.Info("imported", "table", t.name, "rows", n)
		}
		for _, id := range [][2]string{{"uploads", "seq"}, {"audit", "id"}, {"outbox", "id"}} {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('%[1]s', '%[2]s'), coalesce(max(%[2]s), 0) + 1, false) FROM %[1]s`, id[0], id[1])); err != nil {
				return err
			}
		}
		log.Info("imported", "files", files)
		return nil
	})
}

func copyRows(ctx context.Context, tx *sql.Tx, from *sql.DB, table, columns, source string) (n int, err error) {
	rows, err := from.QueryContext(ctx, "SELECT "+source+" FROM "+table)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	names := strings.Split(columns, ", ")
	marks := make([]string, len(names))
	values, into := make([]any, len(names)), make([]any, len(names))
	for i := range names {
		marks[i], into[i] = fmt.Sprintf("$%d", i+1), &values[i]
	}
	insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, columns, strings.Join(marks, ", "))
	for ; rows.Next(); n++ {
		if err := rows.Scan(into...); err != nil {
			return n, err
		}
		for i, name := range names {
			switch v := values[i].(type) {
			case int64: // SQLite has no booleans
				if name == "stopped" || name == "announced" || name == "ready" {
					values[i] = v != 0
				}
			case string: // it may hold what Postgres refuses
				values[i] = strings.ReplaceAll(strings.ToValidUTF8(v, "\uFFFD"), "\x00", "")
			}
		}
		if _, err := tx.ExecContext(ctx, insert, values...); err != nil {
			return n, err
		}
	}
	return n, rows.Err()
}

func copyTree(to, from string) (files int, err error) {
	err = filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o700)
		}
		files++
		return copyFile(filepath.Join(to, rel), path)
	})
	return files, err
}

func copyFile(to, from string) (err error) {
	r, err := os.Open(from)
	if err != nil {
		return err
	}
	defer r.Close()
	info, err := r.Stat()
	if err != nil {
		return err
	}
	if there, err := os.Stat(to); err == nil && os.SameFile(info, there) {
		return nil // already in place, and opening it to write would empty it
	}
	w, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return errors.Join(err, w.Sync(), w.Close(), os.Chtimes(to, time.Time{}, info.ModTime()))
}
