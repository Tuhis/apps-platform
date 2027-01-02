// Package relay is what creators' computers connect to, as nothing can connect to
// them (docs/20-home-apps.md). It is a program of its own, and gets the least
// trust, as everybody can reach it: it has no access to the database, the login or
// the VM. It passes on three things:
//
//   - the publisher's orders, which are in TLS between the publisher and the
//     computer. The relay has neither key, so it can't read, change or make one;
//   - people's visits, which the proxy has checked. Each goes only to the computer
//     that the publisher says the app is on;
//   - nothing from one computer to another.
//
// What it knows, it has from the publisher (client.go), and keeps in memory only.
// After a restart it lets nobody in until the publisher has told it. The
// computer's side is internal/home/link.go in the repo's root.
package relay

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config says how it is set up. The limits are for each computer, and are set by New
// if they are 0.
type Config struct {
	Domain  string // apps are <name>.<Domain>
	Address string // where computers reach it, as the publisher tells them: https://…
	KeyFile string // what the publisher must show. It is read each time, so that a new one needs no restart

	Visits    int     // at the same time
	PerSecond float64 // visits that begin
	Burst     int     // of those
	Speed     int     // bytes a second, each way, for orders and for visits

	Patience time.Duration // with a visitor who takes nothing
}

// Table is what the publisher tells: which computers may connect, and which apps
// are on each. It is always the whole of it.
type Table struct {
	Computers map[string]Computer `json:"computers"` // by ID
}

type Computer struct {
	Identity ed25519.PublicKey `json:"identity"`
	Apps     map[string]bool   `json:"apps"` // true if visits go there. Else it is stopped, or its author paused
}

type Relay struct {
	cfg  Config
	host string // of cfg.Address
	log  *slog.Logger

	mu    sync.Mutex
	told  time.Time       // when the table came, or zero
	table Table           // what is in it is never changed, only replaced
	where map[string]spot // by app
	links map[way]*link

	handshakes chan struct{} // computers that haven't shown yet who they are

	passed, away, busy, none atomic.Int64 // visits, by what became of them
}

// way is one of a computer's two connections. Orders have their own, so that
// visits can't hold them up, whatever visitors and apps do.
type way struct{ kind, computer string }

const (
	forOrders = "orders"
	forVisits = "visits"
)

// spot is where an app is.
type spot struct {
	computer string
	open     bool
}

func New(cfg Config, log *slog.Logger) *Relay {
	if cfg.Visits == 0 {
		cfg.Visits = 100
	}
	if cfg.PerSecond == 0 {
		cfg.PerSecond = 50
	}
	if cfg.Burst == 0 {
		cfg.Burst = 300
	}
	if cfg.Speed == 0 {
		cfg.Speed = 100e6 / 8 // as an app in the VM has
	}
	if cfg.Patience == 0 {
		cfg.Patience = time.Minute
	}
	host := ""
	if u, err := url.Parse(cfg.Address); err == nil {
		host = u.Host
	}
	return &Relay{cfg: cfg, host: host, log: log, links: map[way]*link{}, handshakes: make(chan struct{}, 1000)}
}

const (
	maxTable    = 4 << 20
	handshakeIn = 10 * time.Second
	openIn      = 10 * time.Second // for a computer to take a stream
)

var idRE = regexp.MustCompile(`^[0-9a-f]{32}$`) // of a computer

// Computers is for where creators' computers connect, and has nothing else.
func (g *Relay) Computers() http.Handler {
	mux := http.NewServeMux()
	for _, kind := range []string{forOrders, forVisits} {
		mux.HandleFunc("GET /v1/connect/"+kind, func(rw http.ResponseWriter, r *http.Request) { g.connect(rw, r, kind) })
	}
	return mux
}

// Publisher is for the publisher only. It is at an address of its own, which
// computers can't reach, and needs the key.
func (g *Relay) Publisher() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/table", g.takeTable)
	mux.HandleFunc("GET /v1/computers/{id}", g.passOrders)
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		key, err := readKey(g.cfg.KeyFile)
		if err != nil {
			g.log.Error("the key can't be read", "err", err)
			http.Error(rw, "the relay isn't set up", http.StatusInternalServerError)
			return
		}
		if h := r.Header.Values("Authorization"); len(h) != 1 || !same(h[0], "Bearer "+key) {
			http.Error(rw, "wrong key", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(rw, r)
	})
}

func (g *Relay) takeTable(rw http.ResponseWriter, r *http.Request) {
	var t Table
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, maxTable)).Decode(&t); err != nil {
		http.Error(rw, "the table makes no sense: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := g.Tell(t); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

// Tell replaces the table. Whoever isn't in it any more is cut off before it
// returns, and so are the visits to apps that left.
func (g *Relay) Tell(t Table) error {
	where := map[string]spot{}
	for id, c := range t.Computers {
		if !idRE.MatchString(id) || len(c.Identity) != ed25519.PublicKeySize {
			return fmt.Errorf("the table has a computer that makes no sense: %.40q", id)
		}
		for app, open := range c.Apps {
			if _, two := where[app]; two {
				return fmt.Errorf("the table has the app %.40q twice", app)
			}
			where[app] = spot{id, open}
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.table, g.where, g.told = t, where, time.Now()
	for w, l := range g.links {
		if c, ok := t.Computers[w.computer]; !ok || !c.Identity.Equal(l.identity) {
			g.log.Info("cut off", "computer", w.computer, "for", w.kind)
			l.close()
			delete(g.links, w)
			continue
		}
		l.end(func(app string) bool { return where[app] != spot{w.computer, true} })
	}
	return nil
}

// connect lets a computer in that shows that it has the key which the table has
// for it. Then the connection is turned around: this side asks.
func (g *Relay) connect(rw http.ResponseWriter, r *http.Request, kind string) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "apps-home") {
		http.Error(rw, "this is for computers that run apps", http.StatusUpgradeRequired)
		return
	}
	select {
	case g.handshakes <- struct{}{}:
	default:
		http.Error(rw, "too many at the same time", http.StatusServiceUnavailable)
		return
	}
	shaking := sync.OnceFunc(func() { <-g.handshakes })
	defer shaking()
	id, nonce := r.Header.Get("X-Apps-Computer"), rand.Text()
	conn, err := upgrade(rw, "apps-home", "X-Apps-Nonce: "+nonce+"\r\n")
	if err != nil {
		return
	}
	conn.SetDeadline(time.Now().Add(handshakeIn))
	signature := make([]byte, ed25519.SignatureSize)
	if _, err := io.ReadFull(conn, signature); err != nil {
		conn.Close()
		return
	}
	answer, l := g.admit(conn, way{kind, id}, nonce, signature)
	if l == nil {
		io.WriteString(conn, answer)
		conn.Close()
		return
	}
	shaking()
	g.log.Info("connected", "computer", id, "for", kind)
	<-l.ctx.Done()
	g.mu.Lock()
	if w := (way{kind, id}); g.links[w] == l {
		delete(g.links, w)
	}
	g.mu.Unlock()
	g.log.Info("disconnected", "computer", id, "for", kind)
}

// What a computer signs. It names the address that it meant to reach, so that
// another server can't pass the signature on to this one. So this side takes its
// own address, and not what the request says. See internal/home/link.go.
func signed(kind, host, id, nonce string) []byte {
	return []byte("apps-platform relay v1\x00" + kind + "\x00" + host + "\x00" + id + "\x00" + nonce)
}

// admit returns no link if the computer isn't let in. It isn't told why: an ID
// that isn't there, a wrong key and one that was cut off look the same.
func (g *Relay) admit(conn net.Conn, w way, nonce string, signature []byte) (answer string, _ *link) {
	id := w.computer
	g.mu.Lock()
	told, c := !g.told.IsZero(), g.table.Computers[id]
	g.mu.Unlock()
	if !told {
		return "wait", nil
	}
	if len(c.Identity) != ed25519.PublicKeySize || !ed25519.Verify(c.Identity, signed(w.kind, g.host, id, nonce), signature) {
		return "gone", nil
	}
	if _, err := io.WriteString(conn, "okay"); err != nil {
		return "", nil
	}
	conn.SetDeadline(time.Time{})
	l, err := g.newLink(conn, id, c.Identity, w.kind)
	if err != nil {
		g.log.Warn("a computer doesn't speak as it should", "computer", id, "err", err)
		return "", nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// Again, as it may have been cut off meanwhile.
	if now := g.table.Computers[id]; !now.Identity.Equal(c.Identity) {
		l.close()
		return "", nil
	}
	if before := g.links[w]; before != nil { // which may not know yet that it is gone
		before.close()
	}
	g.links[w] = l
	return "", l
}

// passOrders joins the publisher with a computer. What goes through is TLS
// between those two.
func (g *Relay) passOrders(rw http.ResponseWriter, r *http.Request) {
	l := g.linkTo(forOrders, r.PathValue("id"))
	if l == nil {
		http.Error(rw, "that computer isn't connected", http.StatusNotFound)
		return
	}
	there, err := l.order(r.Context())
	if err != nil {
		http.Error(rw, "that computer doesn't answer", http.StatusGatewayTimeout)
		return
	}
	defer there.Close()
	here, err := upgrade(rw, "apps-orders", "")
	if err != nil {
		return
	}
	defer here.Close()
	go func() {
		defer here.Close()
		defer there.Close()
		io.Copy(there, here)
	}()
	io.Copy(here, there)
}

// upgrade takes a connection over from HTTP.
func upgrade(rw http.ResponseWriter, to, header string) (net.Conn, error) {
	conn, rest, err := http.NewResponseController(rw).Hijack()
	if err != nil {
		http.Error(rw, "this needs HTTP/1.1", http.StatusHTTPVersionNotSupported)
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+to+"\r\n"+header+"\r\n"); err != nil {
		conn.Close()
		return nil, err
	}
	return &buffered{conn, rest.Reader}, nil
}

// buffered still has what was read too far.
type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }

func readKey(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if len(key) < 32 {
		return "", errors.New(file + " has less than 32 characters")
	}
	return key, nil
}

// same compares hashes, so that not even the length can be measured.
func same(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// Server is for each of the handlers. It has no timeout for a whole request, as
// visits and orders can be long.
func Server(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
		// Go would answer `OPTIONS *` by itself, with 200.
		DisableGeneralOptionsHandler: true}
}

// Status serves the metrics, and for the access check which apps are at home.
func (g *Relay) Status() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /apps", func(rw http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		told, where := !g.told.IsZero(), g.where
		g.mu.Unlock()
		if !told {
			http.Error(rw, "the publisher hasn't told yet", http.StatusServiceUnavailable)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(slices.AppendSeq([]string{}, maps.Keys(where)))
	})
	mux.HandleFunc("GET /metrics", func(rw http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		told, known, connected := g.told, len(g.table.Computers), map[string]int{}
		for w := range g.links {
			connected[w.kind]++
		}
		g.mu.Unlock()
		rw.Header().Set("Content-Type", "text/plain; version=0.0.4")
		gauge := func(name, help string, v int64) {
			fmt.Fprintf(rw, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, v)
		}
		gauge("apps_relay_computers", "Computers that may connect.", int64(known))
		n := "apps_relay_computers_connected"
		fmt.Fprintf(rw, "# HELP %s Computers that are connected, by what the connection is for.\n# TYPE %s gauge\n", n, n)
		for _, kind := range []string{forOrders, forVisits} {
			fmt.Fprintf(rw, "%s{for=%q} %d\n", n, kind, connected[kind])
		}
		at := int64(0)
		if !told.IsZero() {
			at = told.Unix()
		}
		gauge("apps_relay_told_timestamp_seconds", "When the publisher last told which computers and apps there are. 0 if it hasn't since the start.", at)
		n = "apps_relay_visits_total"
		fmt.Fprintf(rw, "# HELP %s Visits to apps at home, by what became of them.\n# TYPE %s counter\n", n, n)
		for _, c := range []struct {
			result string
			n      *atomic.Int64
		}{{"passed", &g.passed}, {"away", &g.away}, {"busy", &g.busy}, {"none", &g.none}} {
			fmt.Fprintf(rw, "%s{result=%q} %d\n", n, c.result, c.n.Load())
		}
	})
	// Ready also before the publisher has told: it wouldn't reach a copy that isn't.
	mux.HandleFunc("GET /ready", func(rw http.ResponseWriter, _ *http.Request) {
		if _, err := readKey(g.cfg.KeyFile); err != nil {
			http.Error(rw, "the publisher's key can't be read", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(rw, "ready")
	})
	mux.HandleFunc("GET /alive", func(rw http.ResponseWriter, _ *http.Request) { fmt.Fprintln(rw, "alive") })
	return mux
}

// Close ends all connections.
func (g *Relay) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for w, l := range g.links {
		l.close()
		delete(g.links, w)
	}
}

// Connected says whether a computer is, for orders and for visits.
func (g *Relay) Connected(id string) bool {
	return g.linkTo(forOrders, id) != nil && g.linkTo(forVisits, id) != nil
}

func (g *Relay) linkTo(kind, id string) *link {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.links[way{kind, id}]
}
