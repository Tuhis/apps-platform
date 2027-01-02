package registrar

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// How somebody new gets an account without a one-time password
// (docs/24-joining-without-a-one-time-password.md). The registrar tells the login
// who they are, as an OpenID Connect provider that the login trusts for this, and
// the login makes the account and lets them choose a password.
//
// The publisher orders a vouch, and gets a code for the browser to carry to the
// login. The login redeems it at LoginHandler, which has an address of its own.
// Everyone gets an identity that is new and random, so that a vouch can't be for
// somebody who has an account. The login has locks of its own besides.

const (
	vouchPath    = "/vouches"
	codePath     = "/vouches/code"
	redeemedPath = "/vouches/redeemed"

	// VouchFor is how long somebody can go on, and get another code.
	VouchFor   = 10 * time.Minute
	codeFor    = time.Minute
	rememberIt = time.Hour // whether it was redeemed

	// LoginID is what the login calls itself here.
	LoginID = "login"
)

// NewPerson is what somebody new says about themselves.
type NewPerson struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	First    string `json:"first"`
	Last     string `json:"last"`
}

// What is wrong with a NewPerson, if it isn't the username.
var (
	ErrEmail = errors.New("this isn't an email address")
	ErrFirst = errors.New("a first name can't be empty, longer than 100 letters, or have characters such as < or #")
	ErrLast  = errors.New("a last name can't be empty, longer than 100 letters, or have characters such as < or #")
)

var (
	emailRE = regexp.MustCompile(`^[a-z0-9.!#$%&'*+/=?^_{|}~-]{1,64}@[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	// The login refuses these in a name, and would ask for it again.
	nameOddRE = regexp.MustCompile("[<>&\"$%!#?§,;:*~/\\\\|^=\\[\\]{}()\\p{Cc}\\p{Cf}]")
	ticketRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	nonceRE   = regexp.MustCompile(`^[A-Za-z0-9._~-]{8,512}$`)
)

// Check looks at all but the username, which CheckName does.
func (n NewPerson) Check() error {
	odd := func(s string) bool {
		return s == "" || s != strings.TrimSpace(s) || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 100 || nameOddRE.MatchString(s)
	}
	switch {
	case len(n.Email) > 254 || !emailRE.MatchString(n.Email):
		return ErrEmail
	case odd(n.First):
		return ErrFirst
	case odd(n.Last):
		return ErrLast
	}
	return nil
}

// vouch is for one person. It is in memory only, so a restart ends all of them.
type vouch struct {
	person   NewPerson
	id       string // random, and never the login's own
	made     time.Time
	code     [32]byte // the newest one's hash, until it is used
	nonce    string
	codeMade time.Time
	redeemed bool
}

type (
	vouchOrder struct {
		Ticket string    `json:"ticket"`
		Person NewPerson `json:"person"`
	}
	codeOrder struct {
		Ticket string `json:"ticket"`
		Nonce  string `json:"nonce"`
	}
	redeemedOrder struct {
		Ticket string `json:"ticket"`
	}
)

// More results of an order.
const (
	vouched      = "vouched"
	addressInUse = "address in use"
	gone         = "gone"    // there is no such vouch any more
	differs      = "differs" // the ticket is for somebody else
)

// serveVouches answers an order whose key was looked at.
func (g *Registrar) serveVouches(rw http.ResponseWriter, r *http.Request) {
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
	d := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<10))
	d.DisallowUnknownFields()
	read := func(o any, ticket *string) bool { // the decoder's error could hold an address
		if d.Decode(o) != nil || d.Decode(new(any)) != io.EOF || !ticketRE.MatchString(*ticket) {
			refuse(http.StatusBadRequest, "not an order")
			return false
		}
		return true
	}
	switch r.RequestURI {
	case vouchPath:
		var o vouchOrder
		if !read(&o, &o.Ticket) {
			return
		}
		status, res := g.vouch(r.Context(), o)
		switch res.Result {
		case vouched:
			g.made.Add(1)
		case failed:
			g.failed.Add(1)
		default:
			g.refused.Add(1)
		}
		answer(status, res)
	case codePath:
		var o codeOrder
		if !read(&o, &o.Ticket) {
			return
		}
		if !nonceRE.MatchString(o.Nonce) {
			refuse(http.StatusBadRequest, "not an order")
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		v := g.vouches[o.Ticket]
		if v == nil || g.now().Sub(v.made) >= VouchFor {
			answer(http.StatusNotFound, result{Result: gone})
			return
		}
		code := rand.Text() + rand.Text()
		v.code, v.nonce, v.codeMade = sha256.Sum256([]byte(code)), o.Nonce, g.now()
		answer(http.StatusOK, map[string]string{"code": code})
	case redeemedPath:
		var o redeemedOrder
		if !read(&o, &o.Ticket) {
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		v := g.vouches[o.Ticket]
		if v == nil {
			answer(http.StatusNotFound, result{Result: gone})
			return
		}
		answer(http.StatusOK, map[string]bool{"redeemed": v.redeemed})
	default:
		refuse(http.StatusNotFound, "no such path")
	}
}

func (g *Registrar) vouch(ctx context.Context, o vouchOrder) (int, result) {
	if err := CheckName(o.Person.Username); err != nil {
		return g.refuse(http.StatusBadRequest, err.Error())
	}
	if err := o.Person.Check(); err != nil {
		return g.refuse(http.StatusBadRequest, err.Error())
	}
	// The same order again is from a form that was sent twice.
	same := func() (int, result, bool) { // with the lock
		v := g.vouches[o.Ticket]
		switch {
		case v == nil:
			return 0, result{}, false
		case g.now().Sub(v.made) >= VouchFor:
			return http.StatusNotFound, result{Result: gone}, true
		case v.person != o.Person:
			return http.StatusConflict, result{Result: differs}, true
		}
		return http.StatusOK, result{Result: vouched}, true
	}
	g.mu.Lock()
	status, res, ok := same()
	g.mu.Unlock()
	if ok {
		return status, res
	}
	// Each try counts, as it also tells whether an address has an account.
	if _, ok := g.take(); !ok {
		return g.refuse(http.StatusTooManyRequests, "too many accounts in a day")
	}
	if g.cfg.PeopleClient != "" {
		ctx, cancel := context.WithTimeout(ctx, g.peopleIn)
		defer cancel()
		what, err := g.taken(ctx, o.Person)
		if err != nil {
			g.log.Error("nobody was vouched for", "name", o.Person.Username, "err", err)
			return http.StatusBadGateway, result{Result: failed, Why: "the login doesn't say what is in use"}
		} else if what != "" {
			g.log.Info(what, "name", o.Person.Username)
			return http.StatusConflict, result{Result: what}
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if status, res, ok := same(); ok { // meanwhile
		return status, res
	}
	g.vouches[o.Ticket] = &vouch{person: o.Person, id: rand.Text() + rand.Text(), made: g.now()}
	time.AfterFunc(VouchFor, g.forget)
	time.AfterFunc(rememberIt, g.forget)
	g.log.Info("vouched", "name", o.Person.Username)
	return http.StatusOK, result{Result: vouched}
}

// forget drops who it was when they can't go on any more, and later the rest.
func (g *Registrar) forget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for t, v := range g.vouches {
		switch age := g.now().Sub(v.made); {
		case age >= rememberIt:
			delete(g.vouches, t)
		case age >= VouchFor:
			v.person, v.code, v.codeMade = NewPerson{}, [32]byte{}, time.Time{}
		}
	}
}

// taken says whether the login has this username or address already. The login
// looks again when it makes the account, so this is only to tell people sooner.
func (g *Registrar) taken(ctx context.Context, n NewPerson) (string, error) {
	token, err := g.tokenOf(ctx, g.cfg.PeopleClient, g.cfg.PeopleSecretFile)
	if err != nil {
		return "", fmt.Errorf("the token: %w", err)
	}
	for _, q := range []struct{ by, value, result string }{{"username", n.Username, inUse}, {"email", n.Email, addressInUse}} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.URL+"/admin/realms/"+url.PathEscape(g.cfg.Realm)+"/users?"+
			url.Values{q.by: {q.value}, "exact": {"true"}, "briefRepresentation": {"true"}}.Encode(), nil)
		if err != nil {
			return "", errors.New("the login's address is wrong") // the error has the address of the person
		}
		req.Header.Set("Authorization", "Bearer "+token)
		var found []struct {
			Username string `json:"username"`
			Email    string `json:"email"`
		}
		if err := g.ask(req, &found); errors.Is(err, errNotSent) {
			return "", errNotSent // the same
		} else if err != nil {
			return "", err
		}
		for _, f := range found {
			if q.by == "username" && strings.EqualFold(f.Username, n.Username) || q.by == "email" && strings.EqualFold(f.Email, n.Email) {
				return q.result, nil
			}
		}
	}
	return "", nil
}

// signKeys are from a file with one or more private RSA keys. The first one
// signs. The others were it, or will be: the login learns of a new key only after
// a while.
func signKeys(file string) ([]*rsa.PrivateKey, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var all []*rsa.PrivateKey
	for {
		var block *pem.Block
		if block, b = pem.Decode(b); block == nil {
			break
		}
		var key any
		if key, err = x509.ParsePKCS8PrivateKey(block.Bytes); err != nil {
			if key, err = x509.ParsePKCS1PrivateKey(block.Bytes); err != nil {
				return nil, errors.New(file + " has something that is no private RSA key")
			}
		}
		k, ok := key.(*rsa.PrivateKey)
		if !ok || k.N.BitLen() < 2048 {
			return nil, errors.New(file + " needs RSA keys of at least 2048 bits")
		}
		all = append(all, k)
	}
	if all == nil {
		return nil, errors.New(file + " has no key")
	}
	return all, nil
}

func encoded(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func keyID(k *rsa.PrivateKey) string {
	sum := sha256.Sum256(x509.MarshalPKCS1PublicKey(&k.PublicKey))
	return encoded(sum[:12])
}

// LoginHandler is for the login alone: our public keys, and redeeming a code. It
// takes no order.
func (g *Registrar) LoginHandler() http.Handler {
	answer := func(rw http.ResponseWriter, status int, v any) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		// The login keeps connections, and after a new start of ours it would send a
		// code into a dead one, and refuse whoever came with it.
		rw.Header().Set("Connection", "close")
		rw.WriteHeader(status)
		json.NewEncoder(rw).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /certs", func(rw http.ResponseWriter, _ *http.Request) {
		keys, err := signKeys(g.cfg.VouchKeyFile)
		if err != nil {
			g.log.Error("the key for vouching can't be read", "err", err)
			http.Error(rw, "the registrar isn't set up", http.StatusInternalServerError)
			return
		}
		all := []any{}
		for _, k := range keys {
			all = append(all, map[string]string{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": keyID(k),
				"n": encoded(k.N.Bytes()), "e": encoded(big.NewInt(int64(k.E)).Bytes())})
		}
		answer(rw, http.StatusOK, map[string]any{"keys": all})
	})
	mux.HandleFunc("POST /token", func(rw http.ResponseWriter, r *http.Request) {
		refuse := func(status int, what, why string) {
			g.log.Warn("a code wasn't redeemed", "why", why)
			answer(rw, status, map[string]string{"error": what})
		}
		secret, err := readKey(g.cfg.VouchSecretFile)
		if err != nil {
			g.log.Error("the login's secret can't be read", "err", err)
			answer(rw, http.StatusInternalServerError, map[string]string{"error": "server_error"})
			return
		}
		r.Body = http.MaxBytesReader(rw, r.Body, 16<<10)
		if r.ParseForm() != nil {
			refuse(http.StatusBadRequest, "invalid_request", "not a form")
			return
		}
		if r.PostForm.Get("client_id") != LoginID || !same(r.PostForm.Get("client_secret"), secret) {
			refuse(http.StatusUnauthorized, "invalid_client", "wrong secret")
			return
		}
		if r.PostForm.Get("grant_type") != "authorization_code" {
			refuse(http.StatusBadRequest, "unsupported_grant_type", "another grant type")
			return
		}
		v, ok := g.redeem(r.PostForm.Get("code"))
		if !ok {
			refuse(http.StatusBadRequest, "invalid_grant", "no such code, or it is used or too old")
			return
		}
		token, err := g.identity(v)
		if err != nil {
			g.log.Error("signing failed", "err", err)
			answer(rw, http.StatusInternalServerError, map[string]string{"error": "server_error"})
			return
		}
		// The login wants an access token too. This one opens nothing.
		answer(rw, http.StatusOK, map[string]any{"id_token": token, "access_token": rand.Text(), "token_type": "Bearer", "expires_in": 60})
	})
	return mux
}

// redeem finds whom a code is for, once.
func (g *Registrar) redeem(code string) (vouch, bool) {
	sum := sha256.Sum256([]byte(code))
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, v := range g.vouches {
		if v.codeMade.IsZero() || v.code != sum { // of a random code, so the time it takes says nothing
			continue
		}
		made := v.codeMade
		v.code, v.codeMade = [32]byte{}, time.Time{}
		if g.now().Sub(made) >= codeFor || g.now().Sub(v.made) >= VouchFor {
			return vouch{}, false
		}
		v.redeemed = true
		return *v, true
	}
	return vouch{}, false
}

// identity is what the login believes.
func (g *Registrar) identity(v vouch) (string, error) {
	keys, err := signKeys(g.cfg.VouchKeyFile)
	if err != nil {
		return "", err
	}
	now := g.now().Unix()
	head, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": keyID(keys[0])})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]any{"iss": g.cfg.VouchIssuer, "aud": LoginID, "sub": v.id, "iat": now, "exp": now + 60, "nonce": v.nonce,
		"preferred_username": v.person.Username, "email": v.person.Email, "email_verified": false, "given_name": v.person.First, "family_name": v.person.Last})
	if err != nil {
		return "", err
	}
	text := encoded(head) + "." + encoded(body)
	sum := sha256.Sum256([]byte(text))
	signature, err := rsa.SignPKCS1v15(nil, keys[0], crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return text + "." + encoded(signature), nil
}

// What the publisher's side returns. With any of them, and any other error, no
// account was made: only the login does that, later.
var (
	ErrAddressInUse = errors.New("this email address is in use")
	// ErrGone: the vouch was too long ago, or the registrar was started anew.
	ErrGone = errors.New("the vouch is gone")
	// ErrDiffers: the ticket is for somebody who said something else.
	ErrDiffers = errors.New("the vouch is for somebody else")
)

// Vouch has the registrar vouch for somebody new. ticket is the publisher's own
// secret name for it: whoever has it, and the registrar's key, gets the codes. The
// same again changes nothing.
func (c *Client) Vouch(ctx context.Context, ticket string, n NewPerson) error {
	var res result
	if err := c.order(ctx, vouchPath, vouchOrder{ticket, n}, &res); err != nil {
		return err
	}
	switch res.Result {
	case vouched:
		return nil
	case inUse:
		return ErrInUse
	case addressInUse:
		return ErrAddressInUse
	case gone:
		return ErrGone
	case differs:
		return ErrDiffers
	}
	return fmt.Errorf("%w: %.200q", ErrNotMade, res.Why)
}

// VouchCode gives a code that the browser carries to the login. nonce is the
// login's.
func (c *Client) VouchCode(ctx context.Context, ticket, nonce string) (string, error) {
	var res struct {
		result
		Code string `json:"code"`
	}
	if err := c.order(ctx, codePath, codeOrder{ticket, nonce}, &res); err != nil {
		return "", err
	}
	if res.Result == gone {
		return "", ErrGone
	} else if !codeRE.MatchString(res.Code) {
		return "", fmt.Errorf("no code: %.200q", res.Why)
	}
	return res.Code, nil
}

// Redeemed says whether the login was told. Then it may have made the account.
func (c *Client) Redeemed(ctx context.Context, ticket string) (bool, error) {
	var res struct {
		result
		Redeemed *bool `json:"redeemed"`
	}
	if err := c.order(ctx, redeemedPath, redeemedOrder{ticket}, &res); err != nil {
		return false, err
	}
	if res.Result == gone {
		return false, ErrGone
	} else if res.Redeemed == nil {
		return false, errors.New("the answer isn't the registrar's")
	}
	return *res.Redeemed, nil
}

// order sends one that is harmless to lose.
func (c *Client) order(ctx context.Context, path string, in, out any) error {
	key, err := readKey(c.keyFile)
	if err != nil {
		return err
	}
	b, err := json.Marshal(in)
	if err != nil {
		return errors.New("the order can't be written")
	}
	ctx, cancel := context.WithTimeout(ctx, c.in)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := send(c.http, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(out) != nil {
		return fmt.Errorf("the answer, a %d, isn't the registrar's", resp.StatusCode)
	}
	return nil
}
