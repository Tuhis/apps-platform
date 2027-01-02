package publisher

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

const (
	ticketLife = 10 * time.Minute // to start an upload or a download
	uploadLife = 24 * time.Hour   // to deploy it
	maxUploads = 3                // of one app, not deployed yet
	maxPutText = 200 << 10
)

func (p *Publisher) newUpload(ctx context.Context, u User, app string, hash []byte, id string, life time.Duration) error {
	if err := p.needRoom(); err != nil {
		return err
	}
	var old []string
	err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		a, err := ownApp(ctx, tx, u, app)
		if err != nil {
			return err
		}
		if a.Stopped {
			return refuse("the operator has stopped %s. Ask them about it", app)
		}
		if err := maxUploaded.allow(ctx, tx, u); err != nil {
			return err
		}
		if err := p.audit(ctx, tx, u, app, maxUploaded.event, "", ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO uploads (id, app, token, expires) VALUES ($1, $2, $3, $4)`, id, app, hash, time.Now().Add(life).Unix()); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `DELETE FROM uploads WHERE app = $1 AND seq NOT IN
			(SELECT seq FROM uploads WHERE app = $1 ORDER BY seq DESC LIMIT $2) RETURNING id`, app, maxUploads)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			old = append(old, id)
		}
		return rows.Err()
	})
	if err != nil {
		return p.noted(ctx, u, app, err)
	}
	for _, id := range old {
		os.Remove(p.uploadPath(id))
	}
	return nil
}

// PrepareUpload returns the ID and the one-time token of a new upload.
func (p *Publisher) PrepareUpload(ctx context.Context, u User, app string) (id, token string, err error) {
	id, token, hash := newToken()
	return id, token, p.newUpload(ctx, u, app, hash, id, ticketLife)
}

// inspectFile is inspect for a file.
func inspectFile(path string) (*archiveInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return inspect(f)
}

// keep makes an archive that inspect has passed ready to deploy.
func (p *Publisher) keep(ctx context.Context, id, tmp string) error {
	if err := os.Rename(tmp, p.uploadPath(id)); err != nil {
		return err
	}
	r, err := p.db.ExecContext(ctx, `UPDATE uploads SET ready = true, expires = $1 WHERE id = $2`, time.Now().Add(uploadLife).Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		os.Remove(p.uploadPath(id))
		return refuse("newer uploads have replaced this one")
	}
	return nil
}

// create opens a file for an upload in progress. The caller removes it, which
// does nothing once keep has renamed it.
func (p *Publisher) create() (*os.File, error) {
	return os.CreateTemp(filepath.Join(p.cfg.DataDir, "uploads"), "part-*")
}

// uploadHandler takes the archive that prepare_upload's command sends. The
// token is the only login here.
func (p *Publisher) uploadHandler(rw http.ResponseWriter, r *http.Request) {
	info, id, err := p.receive(rw, r)
	if err != nil {
		p.failText(rw, r, err)
		return
	}
	fmt.Fprintf(rw, "Uploaded %d files, %d KB unpacked. Now call deploy with upload_id %s\n", info.Files, info.Bytes>>10, id)
}

var errToken = refuse("this upload token is wrong, used or too old. Call prepare_upload for a new one")

func (p *Publisher) receive(rw http.ResponseWriter, r *http.Request) (*archiveInfo, string, error) {
	id := r.PathValue("id")
	if !idRE.MatchString(id) {
		return nil, "", errToken
	}
	h := sha256.Sum256([]byte(r.Header.Get("Upload-Token")))
	var app string
	var u User
	err := p.db.QueryRowContext(r.Context(), `SELECT apps.name, users.id, users.name FROM uploads JOIN apps ON apps.name = app JOIN users ON users.id = owner
		WHERE uploads.id = $1 AND token = $2 AND expires > $3`, id, h[:], time.Now().Unix()).Scan(&app, &u.ID, &u.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", errToken
	} else if err != nil {
		return nil, "", err
	}
	// Whoever holds the token uploads for the app's owner.
	if err := p.may(r.Context(), u, access.Publish, "upload"); err != nil {
		return nil, "", err
	}
	// Refusals up to here leave the token good for another try.
	free, err := p.takeSlot(u.ID)
	if err != nil {
		return nil, "", err
	}
	defer free()
	if err := p.needRoom(); err != nil {
		return nil, "", err
	}
	f, err := p.create()
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	// Checked and used up in one statement, so that two requests can't both
	// succeed.
	used, err := p.db.ExecContext(r.Context(), `UPDATE uploads SET token = NULL WHERE id = $1 AND token = $2`, id, h[:])
	if err != nil {
		return nil, "", err
	}
	if n, _ := used.RowsAffected(); n == 0 {
		return nil, "", errToken
	}
	http.NewResponseController(rw).SetReadDeadline(time.Now().Add(ticketLife))
	n, err := io.Copy(f, io.LimitReader(r.Body, maxUpload+1))
	var disk *os.PathError
	if errors.As(err, &disk) {
		return nil, "", err
	} else if err != nil {
		return nil, "", refuse("the upload broke off. Call prepare_upload and try again")
	}
	if n > maxUpload {
		return nil, "", p.noted(r.Context(), u, app, overLimit("the size of an upload", "the archive is larger than %d MB. Leave out dependencies and build output", maxUpload>>20))
	}
	if err := f.Close(); err != nil {
		return nil, "", err
	}
	info, err := inspectFile(f.Name())
	if err != nil {
		return nil, "", err
	}
	return info, id, p.keep(r.Context(), id, f.Name())
}

// sum tells an agent what arrived, so that it can notice a file cut short.
type sum struct {
	Path   string
	Size   int
	SHA256 string
}

// PutFiles makes an upload from an earlier version, or an earlier upload, and
// changes to it.
func (p *Publisher) PutFiles(ctx context.Context, u User, app string, files []File, remove []string, baseVersion int, baseUpload string) (id string, sums []sum, info *archiveInfo, err error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return "", nil, nil, err
	}
	// Again in newUpload, where it counts. Here it saves the work.
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error { return maxUploaded.allow(ctx, tx, u) }); err != nil {
		return "", nil, nil, p.noted(ctx, u, app, err)
	}
	free, err := p.takeSlot(u.ID)
	if err != nil {
		return "", nil, nil, err
	}
	defer free()
	if err := p.needRoom(); err != nil {
		return "", nil, nil, err
	}
	total := 0
	for _, f := range files {
		total += len(f.Path) + len(f.Content)
	}
	if total > maxPutText {
		return "", nil, nil, refuse("that is %d KB, and one call can take %d. Send the rest in another call with base_upload_id", total>>10, maxPutText>>10)
	}
	var base io.Reader
	var path string
	switch {
	case baseVersion != 0 && baseUpload != "":
		return "", nil, nil, refuse("give base_version or base_upload_id, not both")
	case baseVersion != 0:
		if _, err := getVersion(ctx, p.db, app, baseVersion); err != nil {
			return "", nil, nil, err
		}
		path = p.sourcePath(app, baseVersion)
	case baseUpload != "":
		if err := p.readyUpload(ctx, p.db, app, baseUpload); err != nil {
			return "", nil, nil, err
		}
		path = p.uploadPath(baseUpload)
	}
	if path != "" {
		b, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, nil, refuse("that source is no longer kept. Only the newest %d versions' are", keepSources)
		} else if err != nil {
			return "", nil, nil, err
		}
		defer b.Close()
		base = b
	}
	f, err := p.create()
	if err != nil {
		return "", nil, nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := edit(&cappedWriter{f, maxUpload}, base, files, remove); err != nil {
		return "", nil, nil, err
	}
	if err := f.Close(); err != nil {
		return "", nil, nil, err
	}
	for _, f := range files {
		h := sha256.Sum256([]byte(f.Content))
		sums = append(sums, sum{f.Path, len(f.Content), hex.EncodeToString(h[:])})
	}
	// Before newUpload, which drops the oldest upload: a refused call must not
	// cost an agent the one it was building on.
	if info, err = inspectFile(f.Name()); err != nil {
		return "", nil, nil, err
	}
	id, _, _ = newToken()
	if err := p.newUpload(ctx, u, app, nil, id, uploadLife); err != nil {
		return "", nil, nil, err
	}
	return id, sums, info, p.keep(ctx, id, f.Name())
}

type cappedWriter struct {
	w    io.Writer
	left int
}

func (c *cappedWriter) Write(b []byte) (int, error) {
	if c.left -= len(b); c.left < 0 {
		return 0, refuse("the archive would be larger than %d MB", maxUpload>>20)
	}
	return c.w.Write(b)
}

func (p *Publisher) readyUpload(ctx context.Context, q querier, app, id string) error {
	var ready bool
	err := sql.ErrNoRows
	if idRE.MatchString(id) {
		err = q.QueryRowContext(ctx, `SELECT ready FROM uploads WHERE id = $1 AND app = $2 AND expires > $3`, id, app, time.Now().Unix()).Scan(&ready)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refuse("%s has no upload %.40q. It may be too old, or already deployed", app, id)
	case err == nil && !ready:
		return refuse("nothing usable has arrived for upload %s. Run prepare_upload's command, and read what it prints", id)
	}
	return err
}

// PrepareData returns the ID and the one-time token of a copy of an app's data.
// In downloads, version 0 stands for the data.
func (p *Publisher) PrepareData(ctx context.Context, u User, app string) (id, token string, err error) {
	if _, err := hasData(ctx, p.db, u, app); err != nil {
		return "", "", err
	}
	// Again in sendData. The command there shows no reason.
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error { return maxDownloaded.allow(ctx, tx, u) }); err != nil {
		return "", "", p.noted(ctx, u, app, err)
	}
	id, token, hash := newToken()
	_, err = p.db.ExecContext(ctx, `INSERT INTO downloads (id, app, version, token, expires) VALUES ($1, $2, 0, $3, $4)`, id, app, hash, time.Now().Add(ticketLife).Unix())
	return id, token, err
}

func hasData(ctx context.Context, q querier, u User, app string) (*App, error) {
	a, err := ownApp(ctx, q, u, app)
	if err == nil && a.Live == 0 {
		return nil, refuse("%s has no data yet: no version of it has run", app)
	}
	return a, err
}

const (
	maxData      = 20 << 30 // more than the worker ever sends
	dataDownload = time.Hour
)

// sendData sends a copy of an app's data, which is made while the app is
// paused for a moment. It returns an error only if it hasn't sent anything. The
// caller has taken a slot.
func (p *Publisher) sendData(rw http.ResponseWriter, r *http.Request, u User, app string) error {
	if _, err := hasData(r.Context(), p.db, u, app); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), dataDownload)
	defer cancel()
	// Before the copy: the record must not miss one that broke off.
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if err := maxDownloaded.allow(ctx, tx, u); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, app, maxDownloaded.event, "", "")
	}); err != nil {
		return p.noted(ctx, u, app, err)
	}
	data, err := p.at(ctx, app).data(ctx, app)
	if err != nil {
		return told(err)
	}
	defer data.Close()
	conn := http.NewResponseController(rw)
	conn.SetWriteDeadline(time.Now().Add(dataDownload))
	defer conn.SetWriteDeadline(time.Time{}) // the proxy uses the connection again
	rw.Header().Set("Content-Type", "application/gzip")
	rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s-data.tar.gz", app))
	gz, _ := gzip.NewWriterLevel(rw, gzip.BestSpeed)
	n, err := io.Copy(gz, io.LimitReader(data, maxData+1))
	if err == nil && n > maxData {
		err = errors.New("the worker sent too much")
	}
	if err == nil {
		err = gz.Close()
	}
	if err != nil {
		p.log.Warn("a data download broke off", "app", app, "err", err)
		panic(http.ErrAbortHandler) // so that the caller sees it too
	}
	return nil
}

// PrepareDownload returns the ID and the one-time token of a version's source.
func (p *Publisher) PrepareDownload(ctx context.Context, u User, app string, version int) (id, token string, err error) {
	if _, err := ownApp(ctx, p.db, u, app); err != nil {
		return "", "", err
	}
	if _, err := getVersion(ctx, p.db, app, version); err != nil {
		return "", "", err
	}
	if _, err := os.Stat(p.sourcePath(app, version)); errors.Is(err, os.ErrNotExist) {
		return "", "", refuse("the source of version %d is no longer kept. Only the newest %d versions' are", version, keepSources)
	} else if err != nil {
		return "", "", err
	}
	id, token, hash := newToken()
	_, err = p.db.ExecContext(ctx, `INSERT INTO downloads (id, app, version, token, expires) VALUES ($1, $2, $3, $4, $5)`, id, app, version, hash, time.Now().Add(ticketLife).Unix())
	return id, token, err
}

func (p *Publisher) downloadHandler(rw http.ResponseWriter, r *http.Request) {
	var app string
	var version int
	var u User
	h := sha256.Sum256([]byte(r.Header.Get("Download-Token")))
	id, now := r.PathValue("id"), time.Now().Unix()
	if !idRE.MatchString(id) {
		id = ""
	}
	err := p.db.QueryRowContext(r.Context(), `SELECT app, version, users.id, users.name FROM downloads JOIN apps ON apps.name = app JOIN users ON users.id = owner
		WHERE downloads.id = $1 AND token = $2 AND expires > $3`, id, h[:], now).Scan(&app, &version, &u.ID, &u.Name)
	if err == nil {
		if err := p.may(r.Context(), u, access.OpenApps, "download"); err != nil {
			p.failText(rw, r, err)
			return
		}
	}
	if err == nil && version == 0 {
		// Before the token is used up: this refusal says to try the same again.
		free, err := p.takeSlot(u.ID)
		if err != nil {
			p.failText(rw, r, err)
			return
		}
		defer free()
	}
	if err == nil { // only one of two at the same time gets a row back
		err = p.db.QueryRowContext(r.Context(), `DELETE FROM downloads WHERE id = $1 AND token = $2 AND expires > $3 RETURNING version`, id, h[:], now).Scan(&version)
	}
	if errors.Is(err, sql.ErrNoRows) {
		p.failText(rw, r, refuse("this download token is wrong, used or too old. Ask for a new one"))
		return
	} else if err != nil {
		p.failText(rw, r, err)
		return
	}
	if version == 0 {
		if err := p.sendData(rw, r, u, app); err != nil {
			p.failText(rw, r, err)
		}
		return
	}
	p.sendSource(rw, r, app, version)
}

func (p *Publisher) sendSource(rw http.ResponseWriter, r *http.Request, app string, version int) {
	f, err := os.Open(p.sourcePath(app, version))
	if err != nil {
		p.failText(rw, r, err)
		return
	}
	defer f.Close()
	rw.Header().Set("Content-Type", "application/gzip")
	rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s-%d.tar.gz", app, version))
	io.Copy(rw, f)
}

func (p *Publisher) failText(rw http.ResponseWriter, r *http.Request, err error) {
	var u *userError
	if errors.As(err, &u) {
		http.Error(rw, strings.TrimSpace(u.text+"\n\n"+u.output), cmp.Or(u.status, http.StatusBadRequest))
		return
	}
	p.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(rw, "something went wrong here. Try again later", http.StatusInternalServerError)
}

// tidy removes files that no row speaks of, and rows that have expired.
func (p *Publisher) tidy(ctx context.Context) error {
	if _, err := p.db.ExecContext(ctx, `DELETE FROM uploads WHERE expires < unixepoch() - 3600`); err != nil {
		return err
	}
	if _, err := p.db.ExecContext(ctx, `DELETE FROM computer_codes WHERE until < unixepoch()`); err != nil {
		return err
	}
	if _, err := p.db.ExecContext(ctx, `DELETE FROM downloads WHERE expires < unixepoch()`); err != nil {
		return err
	}
	if _, err := p.db.ExecContext(ctx, `DELETE FROM feedback WHERE time < unixepoch() - $1`, int64(keepNote.Seconds())); err != nil {
		return err
	}
	if _, err := p.db.ExecContext(ctx, `DELETE FROM alarms WHERE acknowledged < unixepoch() - $1`, int64(keepAlarm.Seconds())); err != nil {
		return err
	}
	if err := p.forget(ctx); err != nil {
		return err
	}
	files, err := os.ReadDir(filepath.Join(p.cfg.DataDir, "uploads"))
	if err != nil {
		return err
	}
	for _, f := range files {
		// An hour's grace for uploads and put_files under way.
		if i, err := f.Info(); err != nil || time.Since(i.ModTime()) < time.Hour {
			continue
		}
		var known bool
		if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM uploads WHERE id = $1)`, strings.TrimSuffix(f.Name(), ".tar.gz")).Scan(&known); err != nil {
			return err
		}
		if !known {
			os.Remove(filepath.Join(p.cfg.DataDir, "uploads", f.Name()))
		}
	}
	return nil
}
