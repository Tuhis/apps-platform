package publisher

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// workerClient talks to the worker, which runs beside friends' code. So its
// answers are claims: they are cut to size, cleaned, and never decide who owns
// what.
type workerClient struct {
	base string
	http *http.Client // nil for a computer that isn't connected

	home   *computer // if it is on one
	broken error     // why nothing can be asked
}

// send is for every request.
func (c *workerClient) send(req *http.Request) (*http.Response, error) {
	if c.broken != nil {
		return nil, c.broken
	}
	if c.http == nil {
		return nil, &awayError{home: c.home}
	}
	resp, err := c.http.Do(req)
	if err != nil && c.home != nil {
		err = &awayError{c.home, err}
	}
	return resp, err
}

func noRedirect(*http.Request, []*http.Request) error { return errors.New("the worker redirected") }

// maxAnswer is well above what an honest worker sends: at most 1 MiB of logs.
const maxAnswer = 2 << 20

// maxSet is for a set of secrets, which can be larger: 50 of 32 KB, in base64.
const maxSet = 4 << 20

type workerError struct {
	status int
	text   string
	output string
}

func (e *workerError) Error() string { return e.text }

func isStatus(err error, status int) bool {
	var w *workerError
	return errors.As(err, &w) && w.status == status
}

func newWorkerClient(cfg *Config) *workerClient {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Read for each connection, so that a renewed certificate needs no
		// restart.
		cert, err := tls.LoadX509KeyPair(cfg.WorkerCert, cfg.WorkerKey)
		if err != nil {
			return nil, err
		}
		ca, err := os.ReadFile(cfg.WorkerCA)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return nil, fmt.Errorf("%s: no certificate", cfg.WorkerCA)
		}
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: &tls.Config{
			MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pool}}
		return d.DialContext(ctx, network, addr)
	}
	return &workerClient{base: strings.TrimSuffix(cfg.WorkerURL, "/"), http: &http.Client{
		Transport:     &http.Transport{DialTLSContext: dial, DisableCompression: true, ExpectContinueTimeout: 5 * time.Second, IdleConnTimeout: time.Minute, MaxConnsPerHost: 32},
		CheckRedirect: noRedirect,
	}}
}

func (c *workerClient) do(ctx context.Context, timeout time.Duration, method, path string, body io.Reader, answer any) error {
	return c.call(ctx, timeout, method, "/v1/apps"+path, body, answer)
}

func (c *workerClient) call(ctx context.Context, timeout time.Duration, method, path string, body io.Reader, answer any) error {
	return c.callFor(ctx, timeout, maxAnswer, method, path, body, answer)
}

func (c *workerClient) callFor(ctx context.Context, timeout time.Duration, most int64, method, path string, body io.Reader, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		// So that a refusal arrives instead of a broken connection.
		req.Header.Set("Expect", "100-continue")
	}
	resp, err := c.send(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > most {
		return errors.New("the worker's answer is too long")
	}
	if resp.StatusCode >= 300 {
		return answered(resp.StatusCode, b)
	}
	if answer == nil {
		return nil
	}
	return json.Unmarshal(b, answer)
}

// data returns the app's data as a tar. It breaks off with an error if the
// worker's end does. What is in it is up to the app.
func (c *workerClient) data(ctx context.Context, app string) (io.ReadCloser, error) {
	return c.stream(ctx, "/v1/apps"+appPath(app)+"/data")
}

func (c *workerClient) stream(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.send(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		return nil, answered(resp.StatusCode, b)
	}
	return resp.Body, nil
}

// answered makes an error of a refusal.
func answered(status int, body []byte) error {
	var e struct{ Error, Output string }
	if json.Unmarshal(body, &e) != nil || e.Error == "" {
		e.Error = "the app server answered " + strconv.Itoa(status)
	}
	return &workerError{status: status, text: tail(clean(e.Error), 1000), output: tail(clean(e.Output), maxKeptLog)}
}

func appPath(app string) string { return "/" + url.PathEscape(app) }

func versionPath(app string, version int) string {
	return fmt.Sprintf("%s/deployments/%d", appPath(app), version)
}

func (c *workerClient) deploy(ctx context.Context, app string, version int, o orders, source io.Reader) error {
	return c.do(ctx, 5*time.Minute, http.MethodPut, versionPath(app, version)+o.query(), source, nil)
}

type workerDeployment struct{ State, Error, Log, Output string }

func (c *workerClient) deployment(ctx context.Context, app string, version int) (*workerDeployment, error) {
	d := &workerDeployment{}
	if err := c.do(ctx, 20*time.Second, http.MethodGet, versionPath(app, version), nil, d); err != nil {
		return nil, err
	}
	switch d.State {
	case "queued", "building", "starting", "live", "failed":
	default:
		return nil, errors.New("the worker answered with an unknown state")
	}
	d.Error, d.Log, d.Output = tail(clean(d.Error), 1000), tail(clean(d.Log), maxKeptLog), tail(clean(d.Output), maxKeptLog)
	return d, nil
}

// These wait until the app answers, which the worker allows 30 s, perhaps
// twice.
const changeTimeout = 2 * time.Minute

func (c *workerClient) rollback(ctx context.Context, app string, version int) error {
	return c.do(ctx, changeTimeout, http.MethodPost, fmt.Sprintf("%s/rollback/%d", appPath(app), version), nil, nil)
}

func (c *workerClient) delete(ctx context.Context, app string) error {
	return c.do(ctx, changeTimeout, http.MethodDelete, appPath(app), nil, nil)
}

func (c *workerClient) logs(ctx context.Context, app string, lines int) (string, error) {
	var a struct{ Log string }
	err := c.do(ctx, 20*time.Second, http.MethodGet, fmt.Sprintf("%s/logs?lines=%d", appPath(app), lines), nil, &a)
	return clean(a.Log), err
}

type workerApp struct {
	Name     string
	State    string
	Current  int
	Last     int
	Versions []int
	Secrets  []string

	SecretsRevision int64  `json:"secrets_revision"` // 0 without a sealed set
	SecretsDigest   string `json:"secrets_digest"`   // of that set, "" from a worker that is too old
	SecretsError    string `json:"secrets_error"`    // why they can't be opened: untrusted

	SecretsPlaintext bool `json:"secrets_plaintext"` // it still has them in plaintext too

	Exceptions int // only on a computer: what its owner lets it reach at home
}

// workerState is what the worker has.
type workerState struct {
	apps map[string]workerApp
	keys map[string]bool // the IDs of the private keys that it holds
	said claims          // only a computer's home worker does
}

func (c *workerClient) apps(ctx context.Context) (map[string]workerApp, error) {
	s, err := c.state(ctx)
	if err != nil {
		return nil, err
	}
	return s.apps, nil
}

func (c *workerClient) state(ctx context.Context) (*workerState, error) {
	var a struct {
		Apps []workerApp
		Keys []string `json:"secret_keys"`

		Version  string
		Firewall *bool
		Problem  string
		Limits   Limits // of each app
		MemoryMB int64  `json:"memory_mb"`
		Update   struct{ Waiting, Problem string }
	}
	if err := c.do(ctx, 10*time.Second, http.MethodGet, "", nil, &a); err != nil {
		return nil, err
	}
	all, keys := map[string]workerApp{}, map[string]bool{}
	for _, id := range a.Keys {
		if keyIDRE.MatchString(id) && len(keys) < 10 {
			keys[id] = true
		}
	}
	for _, app := range a.Apps {
		switch app.State {
		case "new", "running", "stopped":
		default:
			app.State = "unknown"
		}
		names := app.Secrets[:0]
		for _, s := range app.Secrets {
			if secretRE.MatchString(s) {
				names = append(names, s)
			}
		}
		app.Secrets = names
		app.SecretsRevision = max(app.SecretsRevision, 0)
		app.SecretsError = tail(strings.TrimSpace(clean(app.SecretsError)), 1000)
		all[app.Name] = app
	}
	s := &workerState{apps: all, keys: keys}
	if c.home == nil {
		return s, nil
	}
	short := func(s string) string { return tail(strings.ReplaceAll(clean(cut(s, 40)), "\n", " "), 40) }
	s.said = claims{Version: short(a.Version), Open: a.Firewall != nil && !*a.Firewall, Waiting: short(a.Update.Waiting), Failed: tail(strings.TrimSpace(clean(a.Update.Problem)), 1000),
		Problem: tail(strings.TrimSpace(clean(a.Problem)), 1000), Opened: map[string]int{}}
	if a.Limits.possible() {
		s.said.Each = a.Limits
	}
	if within(maxLimit, a.MemoryMB) {
		s.said.MemoryMB = a.MemoryMB
	}
	for name, app := range all {
		if app.Exceptions > 0 && appRE.MatchString(name) {
			s.said.Opened[name] = min(app.Exceptions, 1000)
		}
	}
	return s, nil
}

const maxKeptLog = 64 << 10

var escapes = regexp.MustCompile(`\x1b(\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-Z\\-_])`)

// clean makes a log safe to show: no terminal escapes, no control or invisible
// characters.
func clean(s string) string {
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == '\r' {
			return '\n'
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// tail keeps the end of s, from the start of a line if there is one.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	if _, rest, ok := strings.Cut(s, "\n"); ok && rest != "" {
		s = rest
	}
	return "[…]\n" + strings.ToValidUTF8(s, "")
}

func (c *workerClient) stop(ctx context.Context, app string) error {
	return c.do(ctx, changeTimeout, http.MethodPost, appPath(app)+"/stop", nil, nil)
}

func (c *workerClient) start(ctx context.Context, app string) error {
	return c.do(ctx, changeTimeout, http.MethodPost, appPath(app)+"/start", nil, nil)
}

// setSecret removes the secret if value is nil.
func (c *workerClient) setSecret(ctx context.Context, app, name string, value *string) error {
	path := appPath(app) + "/secrets/" + url.PathEscape(name)
	if value == nil {
		return c.do(ctx, changeTimeout, http.MethodDelete, path, nil, nil)
	}
	return c.do(ctx, changeTimeout, http.MethodPut, path, strings.NewReader(*value), nil)
}

var keyIDRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// putSecrets replaces an app's sealed set. The worker has it if err is nil. why
// says then why the app didn't start with it: untrusted.
func (c *workerClient) putSecrets(ctx context.Context, app string, set *secretSet) (why string, err error) {
	b, err := json.Marshal(set)
	if err != nil {
		return "", err
	}
	var a struct {
		Revision int64
		Started  bool
		Error    string
	}
	if err := c.do(ctx, changeTimeout, http.MethodPut, appPath(app)+"/secrets", bytes.NewReader(b), &a); err != nil {
		return "", err
	}
	if a.Revision != set.Revision {
		return "", errors.New("the worker answered with another revision than it was sent")
	}
	if a.Started {
		return "", nil
	}
	return tail(strings.TrimSpace(clean(a.Error)), 1000), nil
}

// sealSecrets has the worker seal what an app has for a key. The answer needs
// checking.
func (c *workerClient) sealSecrets(ctx context.Context, app, key string, revision int64) (*secretSet, error) {
	b, err := json.Marshal(map[string]any{"key": key, "revision": revision})
	if err != nil {
		return nil, err
	}
	set := &secretSet{}
	return set, c.callFor(ctx, changeTimeout, maxSet, http.MethodPost, "/v1/apps"+appPath(app)+"/secrets/seal", bytes.NewReader(b), set)
}
