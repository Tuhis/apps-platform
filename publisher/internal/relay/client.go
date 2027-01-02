package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Client is the publisher's side. It is safe for concurrent use.
type Client struct {
	url, keyFile, ordersFile string
	http                     *http.Client

	mu  sync.Mutex
	all map[string]*http.Transport // to computers, by ID and key
}

// NewClient reads the files at each use, so that a new key for the relay needs no
// restart. What is in ordersFile makes the key that computers take orders from. If
// it is lost or changed, each of them has to be connected again.
func NewClient(address, keyFile, ordersFile string) *Client {
	return &Client{url: strings.TrimSuffix(address, "/"), keyFile: keyFile, ordersFile: ordersFile, all: map[string]*http.Transport{},
		http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Client) ordersKey() (ed25519.PrivateKey, error) {
	secret, err := readKey(c.ordersFile)
	if err != nil {
		return nil, err
	}
	seed, err := hkdf.Key(sha256.New, []byte(secret), nil, "apps-platform orders v1", ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// PublicKey is what a computer is told to take orders from.
func (c *Client) PublicKey() (ed25519.PublicKey, error) {
	key, err := c.ordersKey()
	if err != nil {
		return nil, err
	}
	return key.Public().(ed25519.PublicKey), nil
}

// Tell replaces what the relay knows.
func (c *Client) Tell(ctx context.Context, t Table) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	key, err := readKey(c.keyFile)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url+"/v1/table", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("the relay answered %d: %q", resp.StatusCode, why)
	}
	return nil
}

// To is the way to a computer, which has to prove that it has the key.
func (c *Client) To(id string, identity ed25519.PublicKey) http.RoundTripper {
	c.mu.Lock()
	defer c.mu.Unlock()
	name := id + string(identity)
	t := c.all[name]
	if t == nil {
		t = &http.Transport{
			// The transport's address is http, and what is dialled is TLS already.
			DialContext:        func(ctx context.Context, _, _ string) (net.Conn, error) { return c.dial(ctx, id, identity) },
			DisableCompression: true, ExpectContinueTimeout: 5 * time.Second, IdleConnTimeout: time.Minute, MaxIdleConnsPerHost: 2, MaxConnsPerHost: 8,
		}
		c.all[name] = t
	}
	return t
}

func (c *Client) dial(ctx context.Context, id string, identity ed25519.PublicKey) (_ net.Conn, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	key, err := readKey(c.keyFile)
	if err != nil {
		return nil, err
	}
	orders, err := c.ordersKey()
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(c.url)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" { // as the publisher's other neighbours
		return nil, errors.New("the relay's address must begin with http://")
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "80")
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		if !stop() && err == nil {
			err = ctx.Err()
		}
		if err != nil {
			conn.Close()
		}
	}()
	req, err := http.NewRequest(http.MethodGet, c.url+"/v1/computers/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	req.Header = http.Header{"Connection": {"Upgrade"}, "Upgrade": {"apps-orders"}, "Authorization": {"Bearer " + key}}
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return nil, fmt.Errorf("the relay answered %d: %q", resp.StatusCode, why)
	}
	cert, err := certificate(orders)
	if err != nil {
		return nil, err
	}
	inner := tls.Client(&buffered{conn, r}, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{*cert}, NextProtos: []string{"http/1.1"},
		// There is no name or authority to check, but one key.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || !identity.Equal(s.PeerCertificates[0].PublicKey) {
				return errors.New("this isn't the computer that was connected")
			}
			return nil
		}})
	return inner, inner.HandshakeContext(ctx)
}

// certificate holds the key, which is all that the other side looks at.
func certificate(key ed25519.PrivateKey) (*tls.Certificate, error) {
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}
