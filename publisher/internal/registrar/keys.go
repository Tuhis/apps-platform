package registrar

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// How somebody signs in (docs/18-your-account.md, D10 to D12). The publisher
// hands on the code that the login gave them for this, and gets the list. The
// token between the two stays here, and is forgotten at once: it can look at
// their account, and change nothing.

const (
	keysPath = "/keys"
	keysIn   = 5 * time.Second // for both of the login's answers
	mostKeys = 100
)

// Keys are what somebody can sign in with.
type Keys struct {
	ID       string    `json:"id"` // whose they are, which can be somebody else than the console thinks
	Password bool      `json:"password"`
	Passkeys []Passkey `json:"passkeys"`
}

type Passkey struct {
	ID   string    `json:"id"`
	Name string    `json:"name"` // which they chose, or empty
	Made time.Time `json:"made"`
}

type keysOrder struct {
	Code     string `json:"code"`
	Verifier string `json:"verifier"`
}

var (
	codeRE     = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,512}$`)
	verifierRE = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
	// KeyID is what a passkey's ID looks like.
	KeyID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// serveKeys answers an order whose key was looked at.
func (g *Registrar) serveKeys(rw http.ResponseWriter, r *http.Request) {
	answer := func(status int, v any) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		rw.WriteHeader(status)
		json.NewEncoder(rw).Encode(v)
	}
	refuse := func(status int, why string) {
		status, res := g.refuse(status, why)
		answer(status, res)
	}
	if r.Method != http.MethodPost {
		refuse(http.StatusMethodNotAllowed, "only POST")
		return
	}
	var o keysOrder
	d := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<10))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || d.Decode(new(any)) != io.EOF || !codeRE.MatchString(o.Code) || !verifierRE.MatchString(o.Verifier) {
		refuse(http.StatusBadRequest, "not an order")
		return
	}
	k, err := g.keys(r.Context(), o)
	if err != nil {
		g.log.Warn("no list of passkeys", "err", err)
		answer(http.StatusBadGateway, result{Result: failed, Why: "the login gave no list"})
		return
	}
	answer(http.StatusOK, k)
}

func (g *Registrar) keys(ctx context.Context, o keysOrder) (*Keys, error) {
	ctx, cancel := context.WithTimeout(ctx, g.keysIn)
	defer cancel()
	realm := g.cfg.URL + "/realms/" + url.PathEscape(g.cfg.Realm)
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {g.cfg.KeysClient}, "redirect_uri": {g.cfg.KeysReturn}, "code": {o.Code}, "code_verifier": {o.Verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, realm+"/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t struct {
		Token string `json:"access_token"`
	}
	if err := g.ask(req, &t); err != nil {
		return nil, fmt.Errorf("the token: %w", err)
	}
	// It comes from the login itself, so its signature needs no check.
	var claims struct {
		Sub string `json:"sub"`
	}
	parts := strings.Split(t.Token, ".")
	if len(parts) != 3 {
		return nil, errors.New("the token isn't one")
	}
	if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err != nil || json.Unmarshal(b, &claims) != nil || !access.UserID.MatchString(claims.Sub) {
		return nil, errors.New("the token doesn't say whose it is")
	}

	if req, err = http.NewRequestWithContext(ctx, http.MethodGet, realm+"/account/credentials", nil); err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.Token)
	req.Header.Set("Accept", "application/json") // else it answers with a page
	var kinds []struct {
		Type string `json:"type"`
		Have []struct {
			Credential struct {
				ID    string `json:"id"`
				Label string `json:"userLabel"`
				Made  int64  `json:"createdDate"`
			} `json:"credential"`
		} `json:"userCredentialMetadatas"`
	}
	if err := g.ask(req, &kinds); err != nil {
		return nil, fmt.Errorf("the list: %w", err)
	}
	k := &Keys{ID: claims.Sub, Passkeys: []Passkey{}}
	for _, kind := range kinds {
		switch kind.Type {
		case "password":
			k.Password = len(kind.Have) > 0
		case "webauthn-passwordless":
			for _, h := range kind.Have {
				if !KeyID.MatchString(h.Credential.ID) || len(k.Passkeys) == mostKeys {
					return nil, errors.New("the list isn't as expected")
				}
				k.Passkeys = append(k.Passkeys, Passkey{h.Credential.ID, h.Credential.Label, time.UnixMilli(h.Credential.Made).UTC()})
			}
		}
	}
	return k, nil
}

// ask reads an answer of the login's. What else it says stays out of the errors.
func (g *Registrar) ask(req *http.Request, out any) error {
	resp, err := send(g.http, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered %d", resp.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil {
		return errors.New("its answer can't be read")
	}
	return nil
}

// Keys lists what somebody can sign in with, for a code that the login gave them.
func (c *Client) Keys(ctx context.Context, code, verifier string) (*Keys, error) {
	key, err := readKey(c.keyFile)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(keysOrder{code, verifier})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.in)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+keysPath, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := send(c.http, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	k := &Keys{}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the registrar answered %d", resp.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(k) != nil || !access.UserID.MatchString(k.ID) {
		return nil, errors.New("the answer isn't the registrar's")
	}
	return k, nil
}
