package worker

import (
	"archive/tar"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	digest   = "sha256:83f0e9cceca90b27471f0dcb3fc9483d0ea36706aad31207c7d1fc2182932064"
	index    = `{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.docker.distribution.manifest.v2+json","digest":"` + digest + `","annotations":{"org.opencontainers.image.created":"x"}}]}`
	manifest = `[{"Config":"blobs/sha256/x","RepoTags":null,"Layers":[]}]`
)

type file struct {
	name, body string
	kind       byte
}

func archive(files ...file) []byte {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	for _, f := range files {
		if f.kind == 0 {
			f.kind = tar.TypeReg
		}
		h := &tar.Header{Name: f.name, Typeflag: f.kind, Mode: 0o644, Size: int64(len(f.body))}
		if f.kind != tar.TypeReg {
			h.Size, h.Linkname = 0, f.body
		}
		if err := t.WriteHeader(h); err != nil {
			panic(err)
		}
		if f.kind == tar.TypeReg {
			io.WriteString(t, f.body)
		}
	}
	t.Close()
	return b.Bytes()
}

func TestImageFilter(t *testing.T) {
	blob := "blobs/sha256/" + strings.Repeat("a", 64)
	good := []file{
		{"blobs", "", tar.TypeDir}, {"blobs/sha256", "", tar.TypeDir},
		{blob, "a layer", 0}, {"index.json", index, 0}, {"manifest.json", manifest, 0}, {"oci-layout", "{}", 0},
	}
	with := func(i int, f file) []file {
		files := append([]file(nil), good...)
		files[i] = f
		return files
	}
	for name, c := range map[string]struct {
		files []file
		err   string
	}{
		"as BuildKit writes it": {good, ""},
		"nothing":               {nil, "no image"},
		"no manifest":           {append(append([]file(nil), good[:4]...), good[5]), "no image"},
		"a tag": {with(4, file{"manifest.json", `[{"RepoTags":["apps-builder:latest"]}]`, 0}),
			"nameless"},
		"a tag, other case": {with(4, file{"manifest.json", `[{"RepoTags":null,"repotags":["apps-builder:latest"]}]`, 0}),
			"duplicate key"},
		"a tag after the end": {with(4, file{"manifest.json", manifest + manifest, 0}), "trailing"},
		"two images in manifest.json": {with(4, file{"manifest.json", `[{"RepoTags":null},{"RepoTags":null}]`, 0}),
			"nameless"},
		"a name in index.json": {with(3, file{"index.json", strings.Replace(index, "org.opencontainers.image.created", "io.containerd.image.name", 1), 0}),
			"annotation"},
		"two images in index.json": {with(3, file{"index.json", `{"manifests":[{"digest":"` + digest + `"},{"digest":"` + digest + `"}]}`, 0}),
			"2 images"},
		"an index of indexes": {with(3, file{"index.json", `{"manifests":[{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` + digest + `"}]}`, 0}),
			"single image"},
		"no digest":           {with(3, file{"index.json", `{"manifests":[{"digest":"apps/other:1"}]}`, 0}), "single image"},
		"index.json twice":    {append(append([]file(nil), good...), good[3]), "unexpected entry"},
		"an old-style file":   {with(2, file{"repositories", `{"apps/other":{"1":"x"}}`, 0}), "unexpected entry"},
		"a way out":           {with(2, file{"../../etc/passwd", "x", 0}), "unexpected entry"},
		"a link":              {with(2, file{blob, "/etc/passwd", tar.TypeSymlink}), "unexpected entry"},
		"a gzip layer":        {with(2, file{blob, "\x1f\x8b\x08\x00", 0}), "compressed"},
		"a zstd layer":        {with(2, file{blob, "\x28\xb5\x2f\xfd\x00", 0}), "compressed"},
		"larger than allowed": {with(2, file{blob, strings.Repeat("x", 40<<10), 0}), "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &imageFilter{max: 30 << 10}
			var out bytes.Buffer
			err := f.copy(&out, bytes.NewReader(archive(c.files...)))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("got %v, want %q", err, c.err)
				}
				return
			}
			if err != nil || f.id != digest {
				t.Fatalf("got %v and %q", err, f.id)
			}
			n := 0
			for r := tar.NewReader(&out); ; n++ {
				if _, err := r.Next(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if n != len(good) {
				t.Errorf("%d entries came through, not %d", n, len(good))
			}
		})
	}
}

func TestTokenCookiesAreDropped(t *testing.T) {
	re := regexp.MustCompile(tokenCookies)
	for in, want := range map[string]string{
		"a=1; b=2":                    "a=1; b=2",
		"a=1; apps_at-1f=t; b=2":      "a=1; b=2",
		"a=1;OauthHMAC-1f=t":          "a=1",
		"a=1; refreshtoken=t; IdX=2":  "a=1; IdX=2",
		"apps_id=t":                   "",
		"apps_at=1; apps_id=2; c=3":   "; c=3", // an empty pair, which every parser skips
		"my_apps_at=1; x=OauthHMAC=2": "my_apps_at=1; x=OauthHMAC=2",
	} {
		if got := re.ReplaceAllString(in, ""); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"poll": true, "my-app-2": true, "ab": false, "a": false, "-ab": false, "ab-": false, "Poll": false,
		"a/../b": false, "a.b.c": false, "2048": false, "abc\n": false, strings.Repeat("a", 41): false,
	} {
		if appRE.MatchString(name) != ok {
			t.Errorf("%q: want %v", name, ok)
		}
	}
}

func TestExportKeepsLinksAsLinks(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(t.TempDir(), "secrets.json")
	os.WriteFile(other, []byte("another app's"), 0o600)
	os.WriteFile(filepath.Join(dir, "a.db"), []byte("mine"), 0o600)
	os.Symlink(other, filepath.Join(dir, "file"))
	os.Symlink(filepath.Dir(other), filepath.Join(dir, "dir"))
	var b bytes.Buffer
	if err := writeTar(&b, dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "mine") || strings.Contains(b.String(), "another app's") {
		t.Error("the archive doesn't hold what it should")
	}
}

func TestOnlyThePublisherGetsIn(t *testing.T) {
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n) }
	newCA := func() (*x509.Certificate, *ecdsa.PrivateKey) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ca"}, IsCA: true, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageCertSign, NotAfter: time.Now().Add(time.Hour)}
		der, _ := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
		c, _ = x509.ParseCertificate(der)
		return c, key
	}
	ca, caKey := newCA()
	otherCA, otherKey := newCA()
	issue := func(name string, usage x509.ExtKeyUsage, ca *x509.Certificate, caKey *ecdsa.PrivateKey) (cert, key []byte) {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		c := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{name}, NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{usage}}
		der, _ := x509.CreateCertificate(rand.Reader, c, ca, k.Public(), caKey)
		b, _ := x509.MarshalPKCS8PrivateKey(k)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})
	}
	cert, key := issue("worker", x509.ExtKeyUsageServerAuth, ca, caKey)
	os.WriteFile(path("tls.crt"), cert, 0o600)
	os.WriteFile(path("tls.key"), key, 0o600)
	os.WriteFile(path("ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600)

	w := &Worker{cfg: &Config{CertFile: path("tls.crt"), KeyFile: path("tls.key"), CAFile: path("ca.crt"), ClientName: "publisher"},
		log: slog.New(slog.DiscardHandler), apps: map[string]*entry{}}
	s := httptest.NewUnstartedServer(w.Handler())
	s.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	s.TLS = w.TLSConfig()
	s.StartTLS()
	defer s.Close()

	pool := x509.NewCertPool()
	pool.AddCert(ca)
	for name, c := range map[string]struct {
		cn    string
		usage x509.ExtKeyUsage
		ca    *x509.Certificate
		key   *ecdsa.PrivateKey
		ok    bool
	}{
		"the publisher":              {"publisher", x509.ExtKeyUsageClientAuth, ca, caKey, true},
		"no certificate":             {},
		"another name":               {"grafana", x509.ExtKeyUsageClientAuth, ca, caKey, false},
		"a wildcard":                 {"*", x509.ExtKeyUsageClientAuth, ca, caKey, false},
		"the worker's own":           {"worker", x509.ExtKeyUsageServerAuth, ca, caKey, false},
		"a server's with the name":   {"publisher", x509.ExtKeyUsageServerAuth, ca, caKey, false},
		"another CA's with the name": {"publisher", x509.ExtKeyUsageClientAuth, otherCA, otherKey, false},
	} {
		t.Run(name, func(t *testing.T) {
			conf := &tls.Config{RootCAs: pool, ServerName: "worker"}
			if c.cn != "" {
				cert, key := issue(c.cn, c.usage, c.ca, c.key)
				pair, err := tls.X509KeyPair(cert, key)
				if err != nil {
					t.Fatal(err)
				}
				// Sent even if the server's list of CAs doesn't ask for it.
				conf.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &pair, nil }
			}
			res, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: conf}}).Get(s.URL + "/v1/apps")
			if (err == nil && res.StatusCode == 200) != c.ok {
				t.Errorf("got %v, %v", res, err)
			}
		})
	}
}

func TestLimits(t *testing.T) {
	max := Limits{1024, 2000, 5120}
	def := Limits{512, 1000, 1024}
	for _, c := range []struct {
		l  Limits
		ok bool
	}{{Limits{}, true}, {max, true}, {Limits{MemoryMB: 1025}, false}, {Limits{MilliCPU: 2001}, false}, {Limits{DataMB: 5121}, false}, {Limits{MemoryMB: -1}, false}} {
		if err := c.l.orDefault(def).within(max); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.l, err)
		}
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	l := &tail{max: 5}
	for range 10 {
		io.WriteString(l, "abc")
	}
	if got := l.String(); got != "[earlier output cut]\nbcabc" {
		t.Errorf("%q", got)
	}
}

// A deploy that the worker died in the middle of has failed, however far it got.
func TestInterruptedDeployIsForgotten(t *testing.T) {
	for name, pending := range map[string]*Pending{"before the switch": nil, "during it": {Version: 2}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			// Docker with nothing in it.
			l, err := net.Listen("unix", filepath.Join(dir, "docker.sock"))
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: http.NotFoundHandler()}
			go srv.Serve(l)
			defer srv.Close()

			app := &App{Name: "poll", Stopped: true, Current: 1, Last: 2, Pending: pending,
				Versions: map[int]*Version{1: {Image: "one", Live: true}, 2: {Image: "two"}}}
			if err := os.MkdirAll(filepath.Join(dir, "apps/poll"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := writeJSON(filepath.Join(dir, "apps/poll/app.json"), app); err != nil {
				t.Fatal(err)
			}
			w, err := New(t.Context(), &Config{AppData: dir, Scratch: dir, DockerSocket: filepath.Join(dir, "docker.sock")}, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if err := w.recoverApp(t.Context(), "poll"); err != nil {
				t.Fatal(err)
			}
			for version, state := range map[int]string{1: "live", 2: "failed"} {
				d, err := w.deployment("poll", version)
				if err != nil || d.State != state {
					t.Errorf("version %d is %+v (%v), not %s", version, d, err, state)
				}
			}
			if _, err := w.Rollback(t.Context(), "poll", 2); !isUserError(err) {
				t.Errorf("rolling back to it: %v", err)
			}
		})
	}
}

func isUserError(err error) bool {
	var u *userError
	return errors.As(err, &u)
}
