// Package registrar makes accounts in the login, Keycloak, for people who join
// through a link (docs/03-invite-links.md, D3 to D5). It is a program of its own
// because the publisher must not have the credential that this takes. This file
// is that program, client.go is the publisher's side. It also lists somebody's
// own passkeys, without that credential: keys.go. And with another one, which
// can only look, it tells the publisher about people's accounts: people.go.
package registrar

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	URL        string // the login's, without /realms/...
	Realm      string
	ClientID   string
	SecretFile string // the client's secret. Both files are read each time, so that a new one needs no restart
	Group      string // its name, without a slash. Accounts are made in it, and the credential reaches nothing else
	KeyFile    string // what the publisher must show

	// The login's client for looking at one's own passkeys, and where in the
	// console it returns to. Without them there is no list.
	KeysClient, KeysReturn string

	// The login's client for looking at people's accounts, and its secret. Without
	// them nobody is told about those.
	PeopleClient, PeopleSecretFile string

	// For vouching (vouch.go): the keys that sign, what the login shows, and our
	// name in its settings. Without them nobody is vouched for.
	VouchKeyFile, VouchSecretFile, VouchIssuer string
}

const (
	path     = "/accounts"
	perDay   = 100
	day      = 24 * time.Hour
	tokenIn  = 3 * time.Second // for the login's answer
	createIn = 5 * time.Second // it hashes the password, which takes a moment
	tryEach  = time.Minute     // whether the login gives out a token
	lookEach = 5 * time.Second // the same, until it did
)

type order struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Results of an order. The publisher goes by these and not by the status, which
// something between the two could have set.
const (
	made    = "made"
	inUse   = "in use"
	refused = "refused" // nothing was made: the order is wrong, or there were too many
	failed  = "failed"  // nothing was made: the login refused or can't be reached
	unknown = "unknown" // the login's answer was lost, so the account may be there
)

type result struct {
	Result string `json:"result"`
	ID     string `json:"id,omitempty"`
	Why    string `json:"why,omitempty"`
}

// passwordRE has no character that could be written in another way, and the
// publisher needs none.
var passwordRE = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)

// Registrar is safe for concurrent use.
type Registrar struct {
	cfg  Config
	log  *slog.Logger
	http *http.Client
	now  func() time.Time
	// The constants, which tests change.
	tokenIn, createIn, keysIn, peopleIn time.Duration

	peopleHTTP *http.Client // keeps its connections, as looking can be repeated

	ready atomic.Bool
	up    atomic.Bool

	// When the accounts of the last day were made. It is only in memory: a
	// restart forgets it, so then up to 100 more can be made, and each copy
	// counts for itself. It is the last stop if the publisher's own limits fail,
	// and those are kept in its database.
	mu     sync.Mutex
	recent []time.Time
	// By ticket.
	vouches map[string]*vouch

	made, refused, failed, unknown atomic.Int64
}

func New(cfg Config, log *slog.Logger) *Registrar {
	return &Registrar{cfg: cfg, vouches: map[string]*vouch{}, log: log, http: oneShot(), now: time.Now, tokenIn: tokenIn, createIn: createIn, keysIn: keysIn, peopleIn: peopleIn,
		peopleHTTP: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: atOnce, IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Handler takes the orders POST /accounts, /keys, /people and the three of
// vouch.go. It isn't a ServeMux,
// which would answer some requests before the key is looked at.
func (g *Registrar) Handler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		status, res := g.allowed(r)
		if status == 0 && r.RequestURI == keysPath && g.cfg.KeysClient != "" {
			g.serveKeys(rw, r)
			return
		}
		if status == 0 && r.RequestURI == peoplePath && g.cfg.PeopleClient != "" {
			g.servePeople(rw, r)
			return
		}
		if status == 0 && g.cfg.VouchKeyFile != "" && (r.RequestURI == vouchPath || r.RequestURI == codePath || r.RequestURI == redeemedPath) {
			g.serveVouches(rw, r)
			return
		}
		if status == 0 {
			status, res = g.answer(rw, r)
		}
		switch res.Result {
		case made:
			g.made.Add(1)
		case inUse, refused:
			g.refused.Add(1)
		case failed:
			g.failed.Add(1)
		case unknown:
			g.unknown.Add(1)
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		rw.WriteHeader(status)
		json.NewEncoder(rw).Encode(res)
	})
}

func (g *Registrar) refuse(status int, why string) (int, result) {
	g.log.Warn("refused", "why", why)
	return status, result{Result: refused, Why: why}
}

// allowed looks at the publisher's key. It returns no status if that is right.
func (g *Registrar) allowed(r *http.Request) (int, result) {
	key, err := readKey(g.cfg.KeyFile)
	if err != nil {
		g.log.Error("the key can't be read", "err", err)
		return http.StatusInternalServerError, result{Result: failed, Why: "the registrar isn't set up"}
	}
	if h := r.Header.Values("Authorization"); len(h) != 1 || !same(h[0], "Bearer "+key) {
		return g.refuse(http.StatusUnauthorized, "wrong key")
	}
	return 0, result{}
}

func (g *Registrar) answer(rw http.ResponseWriter, r *http.Request) (int, result) {
	refuse := g.refuse
	if r.RequestURI != path {
		return refuse(http.StatusNotFound, "no such path")
	}
	if r.Method != http.MethodPost {
		return refuse(http.StatusMethodNotAllowed, "only POST")
	}
	var o order
	d := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<10))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || d.Decode(new(any)) != io.EOF { // its error could hold the password
		return refuse(http.StatusBadRequest, "not an order")
	}
	if err := CheckName(o.Username); err != nil {
		return refuse(http.StatusBadRequest, err.Error())
	}
	if !passwordRE.MatchString(o.Password) {
		return refuse(http.StatusBadRequest, "the password must be 20 to 128 of A-Z, a-z, 0-9, - and _")
	}
	giveBack, ok := g.take()
	if !ok {
		return refuse(http.StatusTooManyRequests, "too many accounts in a day")
	}
	// Someone who doesn't wait for the answer must not make it unknown.
	res := g.create(context.WithoutCancel(r.Context()), o)
	if res.Result != made && res.Result != unknown {
		giveBack()
	}
	return map[string]int{made: http.StatusCreated, inUse: http.StatusConflict, failed: http.StatusBadGateway, unknown: http.StatusGatewayTimeout}[res.Result], res
}

// take counts an account before it is made, so that orders that come at once
// can't get past the limit.
func (g *Registrar) take() (giveBack func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	for len(g.recent) > 0 && now.Sub(g.recent[0]) >= day {
		g.recent = g.recent[1:]
	}
	if len(g.recent) >= perDay {
		return nil, false
	}
	g.recent = append(g.recent, now)
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		for i, t := range g.recent {
			if t.Equal(now) { // any of the same moment will do
				g.recent = append(g.recent[:i:i], g.recent[i+1:]...)
				return
			}
		}
	}, true
}

func readKey(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", errors.New(file + " is empty")
	}
	return key, nil
}

// same compares hashes, so that not even the length can be measured.
func same(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// Run asks the login for a token now and then, so that /ready and the metrics
// show a wrong setting or a login that is away before somebody wants to join.
func (g *Registrar) Run(ctx context.Context) {
	for {
		_, err := g.token(ctx)
		if ctx.Err() != nil {
			return
		}
		if was := g.up.Swap(err == nil); err != nil {
			g.log.Error("the login gives no token", "err", err)
		} else if !was {
			g.log.Info("the login gives a token")
			g.ready.Store(true)
		}
		wait := tryEach
		if err != nil {
			wait = lookEach
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Server is for Handler.
func Server(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadTimeout: 5 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
		// Go would answer `OPTIONS *` by itself, with 200.
		DisableGeneralOptionsHandler: true}
}

// Status serves the metrics, and whether this copy can do its work.
func (g *Registrar) Status() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/plain; version=0.0.4")
		n := "apps_registrar_orders_total"
		fmt.Fprintf(rw, "# HELP %s Orders for an account. After an unknown one, the login's answer was lost and the account may be there.\n# TYPE %s counter\n", n, n)
		for _, c := range []struct {
			result string
			n      *atomic.Int64
		}{{made, &g.made}, {refused, &g.refused}, {failed, &g.failed}, {unknown, &g.unknown}} {
			fmt.Fprintf(rw, "%s{result=%q} %d\n", n, c.result, c.n.Load())
		}
		up := 0
		if g.up.Load() {
			up = 1
		}
		n = "apps_registrar_login_up"
		fmt.Fprintf(rw, "# HELP %s Whether the login gave a token when last tried, which is each minute.\n# TYPE %s gauge\n%s %d\n", n, n, n, up)
	})
	mux.HandleFunc("GET /ready", func(rw http.ResponseWriter, _ *http.Request) {
		// It stays ready: a copy that isn't can't tell the publisher what is wrong.
		if _, err := readKey(g.cfg.KeyFile); err != nil || !g.ready.Load() {
			http.Error(rw, "the login has given no token yet, or the publisher's key can't be read", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(rw, "ready")
	})
	mux.HandleFunc("GET /alive", func(rw http.ResponseWriter, _ *http.Request) { fmt.Fprintln(rw, "alive") })
	return mux
}
