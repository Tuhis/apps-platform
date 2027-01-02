package registrar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// create makes the account. It never tries again after a lost answer: if the
// first try did make it, the second would be told that the name is in use, and
// that can't be told from somebody else's account. The credential can't look up
// whose it is either, except among those in the group. The caller is told that it
// doesn't know, and the person takes another name.
func (g *Registrar) create(ctx context.Context, o order) result {
	fail := func(why string, err error) result {
		g.log.Error("no account made", "name", o.Username, "why", why, "err", err)
		return result{Result: failed, Why: why}
	}
	lost := func(err error) result {
		g.log.Error("an account may have been made", "name", o.Username, "err", err)
		return result{Result: unknown, Why: "the login's answer was lost"}
	}
	token, err := g.token(ctx)
	if err != nil {
		return fail("the login gives no token", err)
	}
	b, err := json.Marshal(map[string]any{
		"username": o.Username, "enabled": true, "groups": []string{"/" + g.cfg.Group},
		"credentials": []any{map[string]any{"type": "password", "value": o.Password, "temporary": true}},
	})
	if err != nil {
		return fail("the order can't be written", errors.New("JSON"))
	}
	ctx, cancel := context.WithTimeout(ctx, g.createIn)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.URL+"/admin/realms/"+url.PathEscape(g.cfg.Realm)+"/users", bytes.NewReader(b))
	if err != nil {
		return fail("the login's address is wrong", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := send(g.http, req)
	if errors.Is(err, errNotSent) {
		return fail("the login can't be reached", err)
	} else if err != nil {
		return lost(err)
	}
	defer resp.Body.Close()
	// What the login says beside the status stays unread and out of the log: it
	// could repeat the password.
	switch code := resp.StatusCode; {
	case code == http.StatusCreated:
		where := resp.Header.Get("Location")
		id := where[strings.LastIndex(where, "/")+1:]
		if !access.UserID.MatchString(id) {
			return lost(errors.New("the login made it, but didn't say its ID"))
		}
		g.log.Info("account made", "name", o.Username, "id", id)
		return result{Result: made, ID: id}
	case code == http.StatusConflict:
		g.log.Info("the name is in use", "name", o.Username)
		return result{Result: inUse, Why: "this username is in use"}
	case code == http.StatusBadRequest:
		return fail("the login refused", errors.New("it answered 400. Check that its password policy accepts the one-time passwords"))
	case code >= 300 && code < 500 && code != http.StatusRequestTimeout:
		return fail("the login refused", fmt.Errorf("it answered %d", code))
	default: // also a proxy's, which can't tell how far the login got
		return lost(fmt.Errorf("the login answered %d", code))
	}
}

// token gets one that is good for a minute or so. Accounts are made too rarely to
// keep it.
func (g *Registrar) token(ctx context.Context) (string, error) {
	return g.tokenOf(ctx, g.cfg.ClientID, g.cfg.SecretFile)
}

func (g *Registrar) tokenOf(ctx context.Context, client, secretFile string) (string, error) {
	secret, err := readKey(secretFile)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, g.tokenIn)
	defer cancel()
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {client}, "client_secret": {secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.URL+"/realms/"+url.PathEscape(g.cfg.Realm)+"/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := send(g.http, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("it answered %d", resp.StatusCode)
	}
	var t struct {
		Token string `json:"access_token"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t) != nil || t.Token == "" {
		return "", errors.New("its answer has no token")
	}
	return t.Token, nil
}

// oneShot uses each connection once. On one that is kept, the other end may just
// be hanging up, and then nobody knows whether the request got there. It follows
// no redirect, which would send the password on.
func oneShot() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var errNotSent = errors.New("no connection")

// send tells whether a request that failed could have arrived: if there was no
// connection, the error is errNotSent. Go's own text is only in that one. Later,
// it could quote what came back.
func send(c *http.Client, r *http.Request) (*http.Response, error) {
	var connected atomic.Bool
	r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}))
	start := time.Now()
	resp, err := c.Do(r)
	switch {
	case err == nil:
		return resp, nil
	case !connected.Load():
		return nil, fmt.Errorf("%w: %w", errNotSent, err)
	case r.Context().Err() != nil:
		return nil, fmt.Errorf("no answer within %s", time.Since(start).Round(100*time.Millisecond))
	}
	return nil, errors.New("the connection broke, or the answer can't be read")
}
