package publisher

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Notify sends what is in the outbox to ntfy, oldest first, until ctx ends. A
// message counts as sent once ntfy has accepted it, so a crash in between
// sends it twice rather than never.
func (p *Publisher) Notify(ctx context.Context) {
	client := &http.Client{Timeout: 10 * time.Second}
	wait := p.notifyEvery
	for {
		sent, err := p.sendNext(ctx, client)
		switch {
		case err != nil && ctx.Err() == nil:
			p.log.Warn("sending a notification", "err", err)
			wait = min(2*wait, 60*p.notifyEvery)
		case err == nil:
			wait = p.notifyEvery
		}
		if sent {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (p *Publisher) sendNext(ctx context.Context, client *http.Client) (sent bool, err error) {
	var id int64
	var message, link string
	err = p.db.QueryRowContext(ctx, `SELECT id, message, url FROM outbox WHERE sent IS NULL ORDER BY id LIMIT 1`).Scan(&id, &message, &link)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	// Read each time, so that a new token needs no restart.
	token, err := os.ReadFile(p.cfg.NtfyTokenFile)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.NtfyURL, strings.NewReader(message))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Click", link)
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("ntfy answered %s", resp.Status)
	}
	// Also if ctx has just ended, or the next leader would send it again.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = p.db.ExecContext(ctx, `UPDATE outbox SET sent = unixepoch() WHERE id = $1`, id)
	return err == nil, err
}
