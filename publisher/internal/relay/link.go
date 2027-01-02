package relay

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// link is one computer's connection. It is HTTP/2 with the computer as the
// server, and each stream in it is a connection of its own: net/http speaks over
// it as over any other. So a WebSocket needs nothing special.
type link struct {
	id       string
	identity ed25519.PublicKey
	ctx      context.Context
	close    func()
	h2       *http.ClientConn

	orders chan struct{} // those open
	visits chan struct{}
	begin  *rate.Limiter // visits
	proxy  *httputil.ReverseProxy

	mu   sync.Mutex
	open map[*visit]bool
}

// visit is one that is under way.
type visit struct {
	app string
	end context.CancelFunc
}

const (
	maxOrders = 16 // at the same time. Some are kept for the next order
	maxIdle   = 16 // visits' connections that are kept for the next visit
	maxHeader = 16 << 10
)

func (g *Relay) newLink(conn net.Conn, id string, identity ed25519.PublicKey) (*link, error) {
	l := &link{id: id, identity: identity, orders: make(chan struct{}, maxOrders), visits: make(chan struct{}, g.cfg.Visits),
		begin: rate.NewLimiter(rate.Limit(g.cfg.PerSecond), g.cfg.Burst), open: map[*visit]bool{}}
	var cancel context.CancelFunc
	l.ctx, cancel = context.WithCancel(context.Background())
	l.close = func() { cancel(); conn.Close() }
	slowed := &limited{Conn: conn, ctx: l.ctx, closed: cancel, in: rate.NewLimiter(rate.Limit(g.cfg.Speed), chunk), out: rate.NewLimiter(rate.Limit(g.cfg.Speed), chunk)}

	t := &http.Transport{
		Protocols:              &http.Protocols{},
		DialContext:            func(context.Context, string, string) (net.Conn, error) { return slowed, nil },
		MaxResponseHeaderBytes: maxHeader,
		// What a computer sends and nobody takes stays in memory here. So that is
		// little for each stream, and has a limit for all of them together.
		HTTP2: &http.HTTP2Config{MaxReceiveBufferPerStream: 128 << 10, MaxReceiveBufferPerConnection: 4<<20 - 1, SendPingTimeout: 20 * time.Second, PingTimeout: 15 * time.Second},
	}
	t.Protocols.SetUnencryptedHTTP2(true)
	ctx, done := context.WithTimeout(l.ctx, handshakeIn)
	defer done()
	var err error
	if l.h2, err = t.NewClientConn(ctx, "http", "home:80"); err != nil {
		l.close()
		return nil, err
	}
	l.proxy = g.proxyTo(l)
	return l, nil
}

var errFull = errors.New("the computer has as many connections as it may")

// stream opens one. ctx is only for the opening.
func (l *link) stream(ctx context.Context, kind string) (net.Conn, error) {
	life, end := context.WithCancel(l.ctx)
	ours, theirs := net.Pipe()
	stop := context.AfterFunc(ctx, end)
	late := time.AfterFunc(openIn, end)
	body, up := io.Pipe()
	all := func() { end(); up.Close(); ours.Close() }
	req, err := http.NewRequestWithContext(life, http.MethodPost, "http://home/"+kind, body)
	if err != nil {
		all()
		return nil, err
	}
	resp, err := l.h2.RoundTrip(req)
	if err != nil {
		all()
		return nil, err
	}
	if opened := stop() && late.Stop(); !opened || resp.StatusCode != http.StatusOK {
		all()
		resp.Body.Close()
		return nil, errors.New("the computer didn't take a connection")
	}
	go func() {
		defer all()
		io.Copy(up, ours)
	}()
	go func() {
		defer all()
		defer resp.Body.Close()
		io.Copy(ours, resp.Body)
	}()
	return theirs, nil
}

// forOrders is stream with a limit.
func (l *link) forOrders(ctx context.Context) (net.Conn, error) {
	select {
	case l.orders <- struct{}{}:
	default:
		return nil, errFull
	}
	free := sync.OnceFunc(func() { <-l.orders })
	conn, err := l.stream(ctx, "orders")
	if err != nil {
		free()
		return nil, err
	}
	return &counted{conn, free}, nil
}

type counted struct {
	net.Conn
	free func()
}

func (c *counted) Close() error {
	defer c.free()
	return c.Conn.Close()
}

// begins notes a visit. ok is false if the computer has too many.
func (l *link) begins(app string, end context.CancelFunc) (done func(), ok bool) {
	if !l.begin.Allow() {
		return nil, false
	}
	select {
	case l.visits <- struct{}{}:
	default:
		return nil, false
	}
	v := &visit{app, end}
	l.mu.Lock()
	l.open[v] = true
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		delete(l.open, v)
		l.mu.Unlock()
		<-l.visits
	}, true
}

// end ends the visits to some apps.
func (l *link) end(gone func(app string) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for v := range l.open {
		if gone(v.app) {
			v.end()
		}
	}
}

const chunk = 64 << 10 // bytes that pass without a pause

// limited is a connection that is no faster than its computer may be.
type limited struct {
	net.Conn
	ctx     context.Context
	closed  func()
	in, out *rate.Limiter
}

func (c *limited) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p[:min(len(p), chunk)])
	if waited := c.in.WaitN(c.ctx, n); waited != nil && err == nil {
		err = waited
	}
	return n, err
}

func (c *limited) Write(p []byte) (n int, err error) {
	for len(p) > 0 && err == nil {
		part := p[:min(len(p), chunk)]
		if err := c.out.WaitN(c.ctx, len(part)); err != nil {
			return n, err
		}
		var wrote int
		wrote, err = c.Conn.Write(part)
		n, p = n+wrote, p[wrote:]
	}
	return n, err
}

// Close is also what HTTP/2 does when the computer is gone.
func (c *limited) Close() error {
	c.closed()
	return c.Conn.Close()
}

// quiet is for net/http's own remarks, which hostile answers could set off.
var quiet = slog.NewLogLogger(slog.DiscardHandler, 0)
