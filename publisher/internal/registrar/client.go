package registrar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// What Create returns if there is no ID. All its errors are one of these.
var (
	ErrInUse   = errors.New("this username is in use")
	ErrNotMade = errors.New("no account was made")
	// ErrUnknown: the account may be there, and then nobody knows its ID here.
	// Don't try the same name again.
	ErrUnknown = errors.New("an account may have been made")
)

// orderIn is longer than the registrar needs at most, so that its own answer
// about what happened gets here.
const orderIn = tokenIn + createIn + 4*time.Second

// Client gives the registrar its orders. It is safe for concurrent use.
type Client struct {
	url, keyFile string
	http         *http.Client
	in           time.Duration // orderIn, which tests change
}

// NewClient reads the key at each order, so that a new one needs no restart.
func NewClient(url, keyFile string) *Client {
	return &Client{url: url, keyFile: keyFile, http: oneShot(), in: orderIn}
}

// Create makes an account with a one-time password, and returns its ID. It never
// tries twice: see Registrar.create.
func (c *Client) Create(ctx context.Context, username, password string) (id string, err error) {
	key, err := readKey(c.keyFile)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotMade, err)
	}
	b, err := json.Marshal(order{username, password})
	if err != nil {
		return "", ErrNotMade
	}
	ctx, cancel := context.WithTimeout(ctx, c.in)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+path, bytes.NewReader(b))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotMade, err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := send(c.http, req)
	if errors.Is(err, errNotSent) {
		return "", fmt.Errorf("%w: %w", ErrNotMade, err)
	} else if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	defer resp.Body.Close()
	var res result
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&res) != nil {
		return "", fmt.Errorf("%w: the answer, a %d, isn't the registrar's", ErrUnknown, resp.StatusCode)
	}
	switch res.Result {
	case made:
		if access.UserID.MatchString(res.ID) {
			return res.ID, nil
		}
	case inUse:
		return "", ErrInUse
	case refused, failed:
		return "", fmt.Errorf("%w: %.200q", ErrNotMade, res.Why)
	}
	return "", fmt.Errorf("%w: the registrar answered %d", ErrUnknown, resp.StatusCode)
}
