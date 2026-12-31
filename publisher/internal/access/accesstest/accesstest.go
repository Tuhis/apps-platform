// Package accesstest gives tests a real OpenFGA, with a store of their own, and
// lets it fail.
package accesstest

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// Server stands in front of one of the OpenFGA servers of ../../../compose.test.yaml.
type Server struct {
	Config access.Config
	fault  atomic.Pointer[string]
	prefix string // of apps in the store
	// Fails this many requests to an address that contains Path, then none.
	Drop     atomic.Int64
	DropPath atomic.Pointer[string]
	Asked    atomic.Int64
	Writes   atomic.Int64
}

const key = "test-key-1"

// Failures are the ways in which an OpenFGA can fail.
var Failures = []string{"stopped", "slow", "wrong key", "error", "nonsense", "empty answer", "redirect"}

// SlowWrite is how long a write takes after Fail("slow writes"), which is no
// failure: it works, and questions are as fast as ever.
const SlowWrite = 2 * time.Second

// New returns the first server, with an empty store name of the test's own.
func New(t testing.TB) *Server {
	return start(t, 0, "test-"+strings.ToLower(rand.Text()), "")
}

var shared struct {
	sync.Once
	store string
	err   error
}

// Creators returns the first server, where these are creators. All tests of a
// package share its store, as making hundreds at once is too slow, so none may
// change a role in it, or read all of it. Each has its own apps there, as it
// goes by other names than the test says.
func Creators(t testing.TB, users ...string) *Server {
	t.Helper()
	shared.Do(func() {
		s := New(t)
		c := access.New(s.Config, slog.New(slog.DiscardHandler))
		_, shared.err = c.Init(t.Context())
		for _, u := range users {
			shared.err = errors.Join(shared.err, c.SetRole(t.Context(), u, access.Creator))
		}
		shared.store = s.Config.Store
	})
	if shared.err != nil {
		t.Fatal(shared.err)
	}
	return start(t, 0, shared.store, strings.ToLower(rand.Text())+".")
}

// Other returns the second server, with the same store.
func (s *Server) Other(t testing.TB) *Server { return start(t, 1, s.Config.Store, s.prefix) }

func start(t testing.TB, n int, store, prefix string) *Server {
	t.Helper()
	urls := strings.Split(os.Getenv("TEST_OPENFGA_URLS"), ",")
	if len(urls) != 2 {
		t.Fatal("TEST_OPENFGA_URLS doesn't have two addresses: see README.md")
	}
	to, err := url.Parse(urls[n])
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{prefix: prefix}
	s.Fail("")
	s.DropPath.Store(new(string))
	proxy := httputil.NewSingleHostReverseProxy(to)
	proxy.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	if prefix != "" {
		direct := proxy.Director
		proxy.Director = func(r *http.Request) {
			direct(r)
			if r.Body == nil {
				return
			}
			b, _ := io.ReadAll(r.Body)
			b = bytes.ReplaceAll(b, []byte(`"app:`), []byte(`"app:`+prefix))
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		}
		proxy.ModifyResponse = func(r *http.Response) error {
			b, err := io.ReadAll(r.Body)
			b = bytes.ReplaceAll(b, []byte(`"app:`+prefix), []byte(`"app:`))
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
			r.Header.Del("Content-Length")
			return err
		}
	}
	hs := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		s.Asked.Add(1)
		if strings.HasSuffix(r.URL.Path, "/write") {
			s.Writes.Add(1)
		}
		if strings.Contains(r.URL.Path, *s.DropPath.Load()) && s.Drop.Add(-1) >= 0 {
			panic(http.ErrAbortHandler)
		}
		switch *s.fault.Load() {
		case "stopped":
			panic(http.ErrAbortHandler)
		case "slow":
			io.Copy(io.Discard, r.Body) // or the end of the connection isn't noticed
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		case "slow writes": // as when the database waits for its standby
			if strings.HasSuffix(r.URL.Path, "/write") {
				time.Sleep(SlowWrite)
			}
			proxy.ServeHTTP(rw, r)
		case "wrong key":
			r.Header.Set("Authorization", "Bearer something-else") // the server's own answer to that
			proxy.ServeHTTP(rw, r)
		case "error":
			http.Error(rw, `{"code":"internal_error","message":"x"}`, http.StatusInternalServerError)
		case "nonsense":
			io.WriteString(rw, "<html>allowed: true</html>")
		case "empty answer":
			io.WriteString(rw, "{}")
		case "redirect":
			http.Redirect(rw, r, "http://127.0.0.1:1/", http.StatusTemporaryRedirect)
		default:
			proxy.ServeHTTP(rw, r)
		}
	}))
	hs.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	hs.Start()
	t.Cleanup(hs.Close)
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Config = access.Config{URL: hs.URL, KeyFile: file, Store: store}
	return s
}

// Fail makes it fail in one of Failures, or no more with "".
func (s *Server) Fail(how string) { s.fault.Store(&how) }

// Client returns a client, for which the model is loaded.
func (s *Server) Client(t testing.TB) *access.Client {
	t.Helper()
	c := access.New(s.Config, slog.New(slog.DiscardHandler))
	if _, err := c.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c
}
