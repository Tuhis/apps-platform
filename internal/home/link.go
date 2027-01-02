// Package home is a creator's computer's side of its connection to the platform
// (docs/20-home-apps.md). The computer opens it, as home networks let nothing in.
// The relay then has streams in it. There are two connections: through the streams
// of one come the publisher's orders, in TLS that the relay is no part of, and
// through those of the other people's visits, which so can't hold up the orders.
//
// The other side is publisher/internal/relay. The publisher is a Go module of its
// own, and its tests read this file through a symlink, so that the two halves are
// tried together. Hence only the standard library.
package home

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// About is what a computer says about itself when it is connected.
type About struct {
	Name     string            // what its owner calls it
	Identity ed25519.PublicKey // proves later who it is
	Key      string            // what its apps' secrets are sealed for, in base64
	System   string            // for its owner to recognise it by, such as "Debian 13, arm64"
}

// Joined is what it has to remember.
type Joined struct {
	ID        string            `json:"id"`
	Relay     string            `json:"relay"`     // its address
	Publisher ed25519.PublicKey `json:"publisher"` // orders come from whoever has the other half
}

// Join uses the code that the console at this address has shown. The relay has no
// part in it, so it can't pass itself off as the publisher later.
func Join(ctx context.Context, console, code string, about About) (*Joined, error) {
	if _, err := address(console); err != nil {
		return nil, err
	}
	b, err := json.Marshal(map[string]any{"code": code, "name": about.Name, "identity": []byte(about.Identity), "key": about.Key, "system": about.System})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(console, "/")+"/connect-computer", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// The code goes nowhere else.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err = io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d: %.500s", console, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	j := &Joined{}
	if err := json.Unmarshal(b, j); err != nil || j.ID == "" || len(j.Publisher) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%s gave an answer that makes no sense", console)
	}
	_, err = address(j.Relay)
	return j, err
}

// Number is what the computer and the console both show, so that its owner sees
// that it is this one which they confirm.
func Number(identity ed25519.PublicKey) string {
	sum := sha256.Sum256(identity)
	n := binary.BigEndian.Uint32(sum[:4]) % 1e6
	return fmt.Sprintf("%03d %03d", n/1000, n%1000)
}

// address checks one that we connect to. Without TLS only this computer is, which
// tests do.
func address(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, fmt.Errorf("%q is not an address with https", s)
	}
	return u, nil
}

// Link is the two connections.
type Link struct {
	Joined
	Identity ed25519.PrivateKey

	Orders http.Handler // gets only what the publisher sent
	Visits http.Handler // the host says for which app
	Log    *slog.Logger
	// State, if it is set, hears of each change: "orders" or "visits", and nil once
	// that is connected.
	State func(kind string, err error)
}

// errRefused is the relay's answer to a computer that it doesn't know: it isn't
// confirmed yet, or was cut off.
var errRefused = errors.New("the relay refused this computer: it isn't confirmed in the console yet, or was cut off there")

// Run keeps the connections until ctx ends.
func (l *Link) Run(ctx context.Context) error {
	cert, err := certificate(l.Identity)
	if err != nil {
		return err
	}
	if len(l.Publisher) != ed25519.PublicKeySize {
		return errors.New("the publisher's key is missing")
	}
	orders, visits := newStreams(), newStreams()
	var both sync.WaitGroup
	for _, s := range []struct {
		kind    string
		streams *streams
		server  *http.Server
		in      net.Listener
	}{
		{"orders", orders, l.server(l.Orders), tls.NewListener(orders, ordersTLS(cert, l.Publisher))},
		{"visits", visits, l.server(l.Visits), visits},
	} {
		go s.server.Serve(s.in)
		defer s.server.Close()
		both.Go(func() { l.keep(ctx, s.kind, s.streams) })
	}
	both.Wait()
	return ctx.Err()
}

// keep has one of the connections until ctx ends.
func (l *Link) keep(ctx context.Context, kind string, to *streams) {
	mux := http.NewServeMux()
	mux.Handle("POST /stream", to)
	var wait time.Duration
	for {
		began := time.Now()
		err := l.connect(ctx, kind, mux)
		if ctx.Err() != nil {
			return
		}
		l.Log.Warn("not connected to the relay", "for", kind, "err", err)
		l.state(kind, err)
		switch {
		case time.Since(began) > time.Minute:
			wait = time.Second
		case errors.Is(err, errRefused):
			wait = 5 * time.Second
		default:
			wait = min(max(2*wait, time.Second), 30*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		// Not all at the same moment, after the relay was away.
		case <-time.After(wait/2 + mathrand.N(wait)):
		}
	}
}

func (l *Link) state(kind string, err error) {
	if l.State != nil {
		l.State(kind, err)
	}
}

// server has no timeout for a whole request: an order can bring a large source,
// and a visit can be a WebSocket.
func (l *Link) server(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10, ErrorLog: slog.NewLogLogger(l.Log.Handler(), slog.LevelDebug)}
}

// What both sides sign and read. See publisher/internal/relay/relay.go.
const signedFor = "apps-platform relay v1"

func toSign(kind, host, id, nonce string) []byte {
	return []byte(signedFor + "\x00" + kind + "\x00" + host + "\x00" + id + "\x00" + nonce)
}

// held is how much of a stream waits here until an app takes it. It is so little
// that the 16 orders or 100 visits which the relay allows fit in the connection
// together: then apps that read nothing don't hold up the others.
var held = map[string]int{"orders": 232 << 10, "visits": 40 << 10}

// connect serves the relay until the connection ends.
func (l *Link) connect(ctx context.Context, kind string, h http.Handler) error {
	u, err := address(l.Relay)
	if err != nil {
		return err
	}
	conn, err := l.dial(ctx, u, kind)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	l.Log.Info("connected to the relay", "for", kind)
	l.state(kind, nil)

	// From here on the relay asks and this computer answers, in HTTP/2.
	s := l.server(h)
	s.Protocols = &http.Protocols{}
	s.Protocols.SetUnencryptedHTTP2(true)
	// So that either side notices within a minute that the other is gone.
	s.HTTP2 = &http.HTTP2Config{MaxConcurrentStreams: 250, MaxReceiveBufferPerStream: held[kind], MaxReceiveBufferPerConnection: 4<<20 - 1, SendPingTimeout: 20 * time.Second, PingTimeout: 15 * time.Second}
	s.IdleTimeout = 0
	defer s.Close()
	one := &single{conn: conn, closed: make(chan struct{})}
	s.Serve(one)
	return errors.New("the connection ended")
}

// dial connects and shows who this is.
func (l *Link) dial(ctx context.Context, u *url.URL, kind string) (_ net.Conn, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), map[string]string{"https": "443", "http": "80"}[u.Scheme])
	}
	var conn net.Conn
	if u.Scheme == "https" {
		conn, err = (&tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}}).DialContext(ctx, "tcp", host)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	req, err := http.NewRequest(http.MethodGet, strings.TrimSuffix(u.String(), "/")+"/v1/connect/"+kind, nil)
	if err != nil {
		return nil, err
	}
	req.Header = http.Header{"Connection": {"Upgrade"}, "Upgrade": {"apps-home"}, "X-Apps-Computer": {l.ID}}
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body.Close()
		return nil, fmt.Errorf("the relay answered %d", resp.StatusCode)
	}
	if _, err := conn.Write(ed25519.Sign(l.Identity, toSign(kind, u.Host, l.ID, resp.Header.Get("X-Apps-Nonce")))); err != nil {
		return nil, err
	}
	answer := make([]byte, 4)
	if _, err := io.ReadFull(r, answer); err != nil {
		return nil, err
	}
	switch string(answer) {
	case "okay":
		if !stop() {
			return nil, ctx.Err()
		}
		return &buffered{conn, r}, nil
	case "gone":
		return nil, errRefused
	}
	return nil, errors.New("the relay isn't ready yet")
}

// certificate holds the key, which is all that the other side looks at.
func certificate(key ed25519.PrivateKey) (*tls.Certificate, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("this computer's key is missing")
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// ordersTLS lets in nobody but the publisher. The relay is between the two, and
// has neither key.
func ordersTLS(cert *tls.Certificate, publisher ed25519.PublicKey) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{*cert}, NextProtos: []string{"http/1.1"},
		ClientAuth: tls.RequireAnyClientCert, // who it is from is checked here, also for a resumed session:
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || !publisher.Equal(s.PeerCertificates[0].PublicKey) {
				return errors.New("this isn't the publisher")
			}
			return nil
		}}
}

// streams makes connections of the relay's streams.
type streams struct {
	conns  chan net.Conn
	closed chan struct{}
}

func newStreams() *streams {
	return &streams{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (s *streams) Accept() (net.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-s.closed:
		return nil, net.ErrClosed
	}
}

func (s *streams) Close() error   { close(s.closed); return nil } // the server does it once
func (s *streams) Addr() net.Addr { return &net.UnixAddr{Name: "relay", Net: "relay"} }

func (s *streams) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	ours, theirs := net.Pipe()
	defer ours.Close()
	select {
	case s.conns <- theirs:
	case <-s.closed:
		return
	case <-r.Context().Done():
		return
	}
	rc := http.NewResponseController(rw)
	rw.WriteHeader(http.StatusOK)
	rc.Flush()
	go func() {
		defer ours.Close()
		io.Copy(ours, r.Body)
	}()
	b := make([]byte, 32<<10)
	for {
		n, err := ours.Read(b)
		if n > 0 {
			if _, err := rw.Write(b[:n]); err != nil || rc.Flush() != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// single is a listener with one connection. Accept returns the second time when
// that is closed.
type single struct {
	conn   net.Conn
	closed chan struct{}
	given  bool
}

func (s *single) Accept() (net.Conn, error) {
	if s.given {
		<-s.closed
		return nil, net.ErrClosed
	}
	s.given = true
	return &watched{Conn: s.conn, closed: s.closed}, nil
}
func (s *single) Close() error   { return nil }
func (s *single) Addr() net.Addr { return s.conn.LocalAddr() }

type watched struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (w *watched) Close() error {
	w.once.Do(func() { close(w.closed) })
	return w.Conn.Close()
}

// buffered still has what was read too far.
type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }
