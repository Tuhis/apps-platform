package worker

import (
	"archive/tar"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tuhis/apps-platform/internal/docker"
	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/image"
)

type file struct {
	name, body string
	kind       byte
}

// sparse is a file of a few hundred bytes that says it has size bytes of zeros.
func sparse(name string, size int64) file {
	data := fmt.Sprintf("0\n%-510s", "") // no pieces of data
	var b bytes.Buffer
	pax := ""
	for _, kv := range []string{"GNU.sparse.major=1", "GNU.sparse.minor=0", "GNU.sparse.name=" + name, fmt.Sprintf("GNU.sparse.realsize=%d", size)} {
		n := len(kv) + 4 // "NN " and the newline
		pax += fmt.Sprintf("%d %s\n", n, kv)
	}
	t := tar.NewWriter(&b)
	t.WriteHeader(&tar.Header{Name: "pax", Typeflag: tar.TypeReg, Size: int64(len(pax)), Mode: 0o644})
	io.WriteString(t, pax)
	t.WriteHeader(&tar.Header{Name: "sparse", Typeflag: tar.TypeReg, Size: int64(len(data)), Mode: 0o644})
	io.WriteString(t, data)
	t.Flush()
	raw := b.Bytes()
	// The library doesn't write such files, so turn the first entry into the
	// header of the second.
	raw[156] = tar.TypeXHeader
	sum := 0
	copy(raw[148:156], "        ")
	for _, c := range raw[:512] {
		sum += int(c)
	}
	copy(raw[148:156], fmt.Sprintf("%06o\x00 ", sum))
	return file{body: string(raw), kind: rawEntry}
}

const rawEntry = 0xff

func sha(body string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(body))) }

func blobFile(body string) file { return file{"blobs/sha256/" + sha(body), body, 0} }

// imageOf is what BuildKit writes for these layers.
func imageOf(layers ...string) []file {
	var ids []string
	files := []file{{"blobs", "", tar.TypeDir}, {"blobs/sha256", "", tar.TypeDir}}
	seen := map[string]bool{}
	for _, l := range layers {
		ids = append(ids, sha(l))
		if !seen[l] {
			files = append(files, blobFile(l))
		}
		seen[l] = true
	}
	return append(files, metadataOf(ids, ids)...)
}

func metadataOf(layers, diffs []string) []file {
	list := func(ids []string, format string) string {
		s := make([]string, len(ids))
		for i, id := range ids {
			s[i] = fmt.Sprintf(format, id)
		}
		return "[" + strings.Join(s, ",") + "]"
	}
	config := `{"architecture":"amd64","rootfs":{"type":"layers","diff_ids":` + list(diffs, `"sha256:%s"`) + `}}`
	manifest := `{"schemaVersion":2,"config":{"digest":"sha256:` + sha(config) + `"},"layers":` + list(layers, `{"digest":"sha256:%s"}`) + `}`
	index := `{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.docker.distribution.manifest.v2+json","digest":"sha256:` + sha(manifest) + `","annotations":{"org.opencontainers.image.created":"x"}}]}`
	return []file{blobFile(config), blobFile(manifest), {"index.json", index, 0},
		{"manifest.json", `[{"Config":"blobs/sha256/x","RepoTags":null,"Layers":[]}]`, 0},
		{"oci-layout", `{"imageLayoutVersion":"1.0.0"}`, 0}}
}

// node is a layer with one device file.
func node(kind byte, major, minor int64) []file {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	t.WriteHeader(&tar.Header{Name: "dev/null", Typeflag: kind, Devmajor: major, Devminor: minor, Mode: 0o666})
	t.Close()
	return imageOf(b.String())
}

func archive(files ...file) []byte {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	for _, f := range files {
		if f.kind == rawEntry {
			t.Flush()
			b.WriteString(f.body)
			continue
		}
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
	layer := string(archive(file{"etc/motd", "hello", 0}))
	good := imageOf(layer)
	const layerAt, configAt, manifestAt, indexAt, dockerAt, layoutAt = 2, 3, 4, 5, 6, 7
	digest := "sha256:" + sha(good[manifestAt].body)
	with := func(i int, f file) []file {
		files := append([]file(nil), good...)
		files[i] = f
		return files
	}
	without := func(i int) []file { return append(append([]file(nil), good[:i]...), good[i+1:]...) }
	index := func(body string) []file { return with(indexAt, file{"index.json", body, 0}) }
	docker := func(body string) []file { return with(dockerAt, file{"manifest.json", body, 0}) }
	// A real manifest that is about something else.
	about := func(manifest string) []file {
		files := index(`{"manifests":[{"digest":"sha256:` + sha(manifest) + `"}]}`)
		files[manifestAt] = blobFile(manifest)
		return files
	}
	half := string(archive(file{"half", strings.Repeat("x", 16<<10), 0}))
	repeat := func(l string, n int) (layers []string) {
		for range n {
			layers = append(layers, l)
		}
		return layers
	}
	// 100 directories each, of which none is mentioned.
	var deep []file
	for i := range 20 {
		deep = append(deep, file{fmt.Sprint(i, strings.Repeat("/a", 99)), "", 0})
	}
	same := make([]file, 1001)
	for i := range same {
		same[i] = file{"a/", "", tar.TypeDir}
	}
	many := []file{}
	for i := range 1000 {
		many = append(many, blobFile(fmt.Sprintf(`{"%d":0}`, i)))
	}
	for name, c := range map[string]struct {
		files []file
		err   string
	}{
		"as BuildKit writes it":       {good, ""},
		"no layers":                   {imageOf(), ""},
		"nothing":                     {nil, "no image"},
		"no manifest.json":            {without(dockerAt), "no image"},
		"no oci-layout":               {without(layoutAt), "no image"},
		"an invalid oci-layout":       {with(layoutAt, file{"oci-layout", "{}", 0}), "oci-layout"},
		"a tag":                       {docker(`[{"RepoTags":["apps-builder:latest"]}]`), "nameless"},
		"a tag, other case":           {docker(`[{"RepoTags":null,"repotags":["apps-builder:latest"]}]`), "duplicate key"},
		"a tag after the end":         {docker(good[dockerAt].body + good[dockerAt].body), "trailing"},
		"two images in manifest.json": {docker(`[{"RepoTags":null},{"RepoTags":null}]`), "nameless"},
		"a name in index.json": {index(strings.Replace(good[indexAt].body, "org.opencontainers.image.created", "io.containerd.image.name", 1)),
			"annotation"},
		"two images in index.json": {index(`{"manifests":[{"digest":"` + digest + `"},{"digest":"` + digest + `"}]}`), "2 images"},
		"an index of indexes": {index(`{"manifests":[{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"` + digest + `"}]}`),
			"single image"},
		"a hidden index of indexes":          {about(`{"manifests":[],"config":{}}`), "not of a single image"},
		"no digest":                          {index(`{"manifests":[{"digest":"apps/other:1"}]}`), "single image"},
		"another app's image":                {index(`{"manifests":[{"digest":"sha256:` + sha("other") + `"}]}`), "no manifest"},
		"another app's layer":                {without(layerAt), "is not in the image"},
		"another app's config":               {without(configAt), "no config"},
		"a layer posing as JSON":             {about(`{"config":{"digest":"sha256:` + sha(good[configAt].body) + `"},"layers":[{"digest":"sha256:` + sha(good[configAt].body) + `"}]}`), "is not in the image"},
		"a false digest":                     {with(layerAt, file{good[layerAt].name, string(archive()), 0}), "is really"},
		"index.json twice":                   {append(append([]file(nil), good...), good[indexAt]), "unexpected entry"},
		"an old-style file":                  {with(layerAt, file{"repositories", `{"apps/other":{"1":"x"}}`, 0}), "unexpected entry"},
		"a way out":                          {with(layerAt, file{"../../etc/passwd", "x", 0}), "unexpected entry"},
		"a link":                             {with(layerAt, file{good[layerAt].name, "/etc/passwd", tar.TypeSymlink}), "unexpected entry"},
		"a gzip layer":                       {imageOf("\x1f\x8b\x08\x00"), "compressed"},
		"a zstd layer":                       {imageOf("\x28\xb5\x2f\xfd\x00"), "compressed"},
		"a zstd layer after a skipped frame": {imageOf("\x50\x2a\x4d\x18" + layer), "compressed"},
		"a layer of something else":          {imageOf(strings.Repeat("x", 2<<10)), "reading a layer"},
		"larger than allowed":                {imageOf(string(archive(file{"big", strings.Repeat("x", 40<<10), 0}))), "larger than"},
		"a sparse blob":                      {with(layerAt, sparse(good[layerAt].name, 1<<40)), "larger than"},
		"a sparse file in a layer":           {imageOf(string(archive(sparse("big", 1<<40)))), "larger than"},
		"an empty layer twice":               {imageOf(string(archive()), layer, string(archive())), ""},
		"a file that looks like JSON":        {imageOf(string(archive(file{"{{name}}/a", "x", 0}))), ""},
		"one layer many times":               {imageOf(half, half), "larger than"},
		"too many layers":                    {imageOf(repeat(string(archive()), 128)...), "more than 127 layers"},
		"one directory many times":           {imageOf(string(archive(same...))), "more than 1000 files"},
		"many directories in one name":       {imageOf(string(archive(deep...))), "more than 1000 files"},
		"a very long name":                   {imageOf(string(archive(file{strings.Repeat("a/", 3_000) + "f", "", 0}))), "too long"},
		// Some distributions' images have these. The name says nothing.
		"a /dev/null":           {node(tar.TypeChar, 1, 3), ""},
		"a /dev/console":        {node(tar.TypeChar, 5, 1), ""},
		"another device":        {node(tar.TypeChar, 1, 1), "device file"},
		"one of another driver": {node(tar.TypeChar, 10, 3), "device file"},
		"a disk":                {node(tar.TypeBlock, 1, 3), "device file"},
		"another app's files": {append([]file{blobFile(layer)}, metadataOf([]string{sha(layer)}, []string{sha("other")})...),
			"doesn't match"},
		"an unmentioned layer":   {append([]file{blobFile(layer)}, metadataOf([]string{sha(layer)}, nil)...), "doesn't match"},
		"a huge number of blobs": {append(many, good...), "unexpected entry"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &image.Filter{Max: 30 << 10, MaxFiles: 1000}
			if c.err == "more than 1000 files" || name == "a huge number of blobs" || name == "many directories in one name" {
				f.Max = 10 << 20
			}
			var out bytes.Buffer
			err := f.Copy(&out, bytes.NewReader(archive(c.files...)))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("got %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if bytes.HasSuffix(out.Bytes(), make([]byte, 1024)) {
				t.Error("the archive was already complete")
			}
			if err := f.Finish(); err != nil {
				t.Fatal(err)
			}
			n := 0
			for r := tar.NewReader(&out); ; n++ {
				if _, err := r.Next(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if n != len(c.files) {
				t.Errorf("%d entries came through, not %d", n, len(c.files))
			}
			if name == "as BuildKit writes it" && f.ID != digest {
				t.Errorf("it is %q, not %q", f.ID, digest)
			}
		})
	}
	t.Run("data after it", func(t *testing.T) {
		f := &image.Filter{Max: 30 << 10, MaxFiles: 1000}
		if err := f.Copy(io.Discard, io.MultiReader(bytes.NewReader(archive(good...)), bytes.NewReader(make([]byte, 2<<20)))); err == nil {
			t.Error("was accepted")
		}
	})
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
	if _, err := files.WriteTar(&b, dir); err != nil {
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
	l := &docker.Tail{Max: 5}
	for range 10 {
		io.WriteString(l, "abc")
	}
	if got := l.String(); got != "[earlier output cut]\nbcabc" {
		t.Errorf("%q", got)
	}
}

func TestExportSize(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 5000), 0o600)
	os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "b"))
	size, err := files.WriteTar(nil, dir)
	if err != nil || size != 5000 {
		t.Errorf("a file with two names: %d bytes, %v", size, err)
	}
	var b bytes.Buffer
	if _, err := files.WriteTar(&b, dir); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&b)
	r.Next()
	if h, err := r.Next(); err != nil || h.Typeflag != tar.TypeLink || h.Linkname != "a" {
		t.Errorf("the second name is %+v, %v", h, err)
	}
	f, _ := os.Create(filepath.Join(dir, "holes"))
	f.Truncate(1 << 40)
	f.Close()
	if size, _ = files.WriteTar(nil, dir); size < 1<<40 {
		t.Errorf("a file of holes counts as %d", size)
	}
}

// fakeDocker answers for one container. It refuses whatever refuse matches.
type fakeDocker struct {
	mu       sync.Mutex
	refuse   string
	dying    int    // how many times Docker won't remove a container
	running  string // the image
	calls    []string
	output   []string // with times
	events   string
	created  map[string]any
	state    string // what inspect answers, if not an app that exited with code 7
	labels   map[string]string
	networks string
	before   func(call string)
	env      []string // of the container
	up       bool     // what was started runs, instead of exiting at once
}

func (d *fakeDocker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	call := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1.51")
	d.calls = append(d.calls, call)
	if d.before != nil {
		d.before(call)
	}
	switch {
	case d.refuse != "" && strings.Contains(call, d.refuse):
		http.Error(rw, `{"message":"no"}`, 500)
	case strings.HasPrefix(call, "DELETE /containers/apps-build"):
	case strings.HasPrefix(call, "DELETE /containers/") && d.dying > 0:
		d.dying--
		http.Error(rw, `{"message":"PID 5608 is zombie and can not be killed"}`, 500)
	case strings.HasPrefix(call, "DELETE /containers/"):
		d.running = ""
	case call == "POST /containers/create":
		var c struct {
			Image  string
			Env    []string
			Labels map[string]string
		}
		body, _ := io.ReadAll(r.Body)
		d.created = nil
		json.Unmarshal(body, &d.created)
		json.Unmarshal(body, &c)
		d.running, d.env, d.labels = c.Image, append([]string{"PATH=/bin", "LANG=C"}, c.Env...), c.Labels
	case call == "GET /events":
		io.WriteString(rw, d.events)
	case strings.HasSuffix(call, "/logs"):
		if d.running == "" {
			http.Error(rw, `{"message":"none"}`, 404)
			return
		}
		sec, nano, _ := strings.Cut(r.URL.Query().Get("since"), ".")
		s, _ := strconv.ParseInt(sec, 10, 64)
		n, _ := strconv.ParseInt(nano, 10, 64)
		begun := false // the times aren't checked again after the first that fits
		for _, l := range d.output {
			stamp, _, _ := strings.Cut(l, " ")
			if at, _ := time.Parse(time.RFC3339Nano, stamp); !begun && at.Before(time.Unix(s, n)) {
				continue
			}
			begun = true
			rw.Write(binary.BigEndian.AppendUint32([]byte{1, 0, 0, 0}, uint32(len(l))))
			io.WriteString(rw, l)
		}
	case call == "GET /networks":
		io.WriteString(rw, d.networks)
	case strings.HasPrefix(call, "GET /containers/"):
		if d.running == "" {
			http.Error(rw, `{"message":"none"}`, 404)
			return
		}
		if d.state != "" {
			io.WriteString(rw, d.state)
			return
		}
		state := m{"Running": false, "ExitCode": 7}
		if d.up {
			state = m{"Running": true}
		}
		json.NewEncoder(rw).Encode(m{"Image": d.running, "State": state, "Config": m{"Labels": d.labels, "Env": d.env}})
	case strings.HasPrefix(call, "GET /images/"):
		io.WriteString(rw, `{"Config":{"Env":["PATH=/bin","LANG=C"]}}`)
	}
}

func (d *fakeDocker) called(what string) (times int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.calls {
		if strings.HasSuffix(c, what) {
			times++
		}
	}
	return times
}

func (d *fakeDocker) set(refuse string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refuse = refuse
}

// testWorker has one app, poll, that runs version 1 and has data. The commands
// that need XFS are replaced; quotas go to the returned file.
func testWorker(t *testing.T, change func(*App)) (*Worker, *fakeDocker, func() string) {
	dir := t.TempDir()
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o755)
	quotas := filepath.Join(dir, "quotas")
	os.WriteFile(quotas, nil, 0o600)
	os.WriteFile(filepath.Join(bin, "cp"), []byte("#!/bin/sh\n[ \"$2\" = --reflink=always ] || exit 9\nexec "+cp+" -a \"$3\" \"$4\"\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "xfs_quota"), []byte("#!/bin/sh\necho \"$3\" >> "+quotas+"\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >> "+filepath.Join(dir, "systemctl")+"\n"), 0o755)
	t.Setenv("PATH", bin)

	fake := &fakeDocker{running: "one"}
	l, err := net.Listen("unix", filepath.Join(dir, "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: fake}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	app := &App{Name: "poll", Port: 1, Project: 1001, Current: 1, Last: 2, Versions: map[int]*Version{
		1: {Image: "one", Live: true, Limits: Limits{512, 1000, 500}}, 2: {Image: "two", Limits: Limits{64, 100, 100}}}}
	if change != nil {
		change(app)
	}
	data := filepath.Join(dir, "apps/poll/data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(data, "note"), []byte("precious"), 0o600)
	if err := files.WriteJSON(filepath.Join(dir, "apps/poll/app.json"), app); err != nil {
		t.Fatal(err)
	}
	w, err := New(t.Context(), &Config{AppData: dir, Scratch: dir, DockerSocket: filepath.Join(dir, "docker.sock"),
		CaddySocket: filepath.Join(dir, "none"), CaddyConfig: filepath.Join(dir, "caddy.json"),
		KeepVersions: 3, MaxLog: 1000, MaxSecret: 1000, SecretKeys: filepath.Join(dir, "keys"), DefaultLimits: Limits{512, 1000, 1024}, MaxLimits: Limits{1024, 1000, 1024},
		Cgroups: filepath.Join(dir, "cgroup"), Promise: 128 << 20, LookEvery: Duration{15 * time.Second}, DefaultOwner: OwnerLimits{2048, 30720}, MaxOwner: OwnerLimits{4096, 40960}},
		slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return w, fake, func() string { b, _ := os.ReadFile(quotas); return string(b) }
}

func note(t *testing.T, w *Worker) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.dataDir("poll"), "note"))
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

func ask(t *testing.T, w *Worker, path string, status int, answer any) {
	t.Helper()
	rec := httptest.NewRecorder()
	w.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	if rec.Code != status {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	if answer != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), answer); err != nil {
			t.Fatal(err)
		}
	}
}

type outputAnswer struct {
	Lines []Line
	More  bool
}

func TestOutputIsCollectedOnce(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	stamp := func(n int64) string { return time.Unix(1700000000, n).UTC().Format(time.RFC3339Nano) }
	fake.output = []string{stamp(1) + " one\n", stamp(2) + " two  spaces\r\n", stamp(1e8) + " \xff\n", stamp(2e8) + " \n"}
	fake.running = "apps/poll:1"
	var a outputAnswer
	ask(t, w, "/v1/apps/poll/output", 200, &a)
	var text []string
	for _, l := range a.Lines {
		text = append(text, l.Text)
	}
	if got := strings.Join(text, "|"); got != "one|two  spaces|\uFFFD|" || a.More {
		t.Fatalf("%q %v", got, a.More)
	}
	ask(t, w, fmt.Sprintf("/v1/apps/poll/output?after=%d", a.Lines[1].Time), 200, &a)
	if len(a.Lines) != 2 || a.Lines[0].Time != 1700000000*1e9+1e8 {
		t.Fatalf("%+v", a)
	}

	// More than fits: every line comes once, in order, and answers stay small
	// although each byte takes six in JSON.
	fake.output = nil
	for i := range 100 {
		// Docker cuts a long line into pieces with the same time.
		fake.output = append(fake.output, stamp(int64(i))+" "+strings.Repeat("\x01", maxLine), stamp(int64(i))+" the rest\n")
	}
	var after int64
	seen := 0
	for more := true; more; {
		a = outputAnswer{}
		rec := httptest.NewRecorder()
		w.Handler().ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/v1/apps/poll/output?after=%d", after), nil))
		if rec.Body.Len() > maxOutput+1000 {
			t.Fatalf("an answer of %d bytes", rec.Body.Len())
		}
		json.Unmarshal(rec.Body.Bytes(), &a)
		if len(a.Lines) == 0 {
			t.Fatal("stuck")
		}
		for _, l := range a.Lines {
			if l.Time != 1700000000*1e9+int64(seen) {
				t.Fatalf("line %d has time %d", seen, l.Time)
			}
			seen++
			after = l.Time
		}
		more = a.More
	}
	if seen != 100 {
		t.Fatal(seen)
	}

	// The pieces of a long line can have the other stream's lines between them.
	fake.output = []string{stamp(1) + " long", stamp(2) + " other\n", stamp(1) + " rest\n"}
	a = outputAnswer{}
	ask(t, w, "/v1/apps/poll/output", 200, &a)
	if len(a.Lines) != 2 || a.Lines[1].Text != "other" {
		t.Fatalf("%+v", a.Lines)
	}
	ask(t, w, fmt.Sprintf("/v1/apps/poll/output?after=%d", a.Lines[0].Time), 200, &a)
	if len(a.Lines) != 1 || a.Lines[0].Text != "other" {
		t.Fatalf("%+v", a.Lines)
	}

	// The clock was ahead when the first was written. It must not hide the rest.
	fake.output = []string{time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano) + " early\n", stamp(3) + " on time\n"}
	ask(t, w, "/v1/apps/poll/output", 200, &a)
	if len(a.Lines) != 1 || a.Lines[0].Text != "on time" {
		t.Fatalf("%+v", a.Lines)
	}

	ask(t, w, "/v1/apps/poll/output?after=-1", 400, nil)
	ask(t, w, "/v1/apps/nope/output", 404, nil)
	fake.running = ""
	ask(t, w, "/v1/apps/poll/output", 200, &a)
	if len(a.Lines) != 0 {
		t.Error("lines without a container")
	}
}

func TestJournal(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	bin := os.Getenv("PATH")
	script := `#!/bin/sh
echo "$@" >> ` + bin + `/args
echo '{"__REALTIME_TIMESTAMP":"1700000000000001","_SYSTEMD_UNIT":"sshd.service","MESSAGE":"Accepted publickey"}'
echo '{"__REALTIME_TIMESTAMP":"1700000000000002","_SYSTEMD_UNIT":"init.scope","UNIT":"comin.service","MESSAGE":[104,105,255]}'
echo '{"__REALTIME_TIMESTAMP":"1700000000000003","_SYSTEMD_UNIT":"docker.service","MESSAGE":null}'
`
	os.WriteFile(filepath.Join(bin, "journalctl"), []byte(script), 0o755)
	var a outputAnswer
	ask(t, w, "/v1/journal?after=1700000000000000000", 200, &a)
	want := []Line{{1700000000000001000, "sshd", "Accepted publickey"}, {1700000000000002000, "comin", "hi\uFFFD"}, {1700000000000003000, "docker", ""}}
	if !slices.Equal(a.Lines, want) || a.More {
		t.Errorf("%+v", a)
	}
	if args, _ := os.ReadFile(bin + "/args"); !strings.Contains(string(args), "--since=@1700000000.000000 ") || !strings.Contains(string(args), "--all") || !strings.Contains(string(args), "-u comin-prune ") {
		t.Errorf("%s", args)
	}
	ask(t, w, "/v1/journal?after=--file=/etc/shadow", 400, nil)
	// All entries with one time are kept, but not the newest: more may come.
	now := time.Now().UnixMicro()
	entry := func(at int64) string { return fmt.Sprintf("echo '{\"__REALTIME_TIMESTAMP\":\"%d\"}'\n", at) }
	os.WriteFile(filepath.Join(bin, "journalctl"), []byte("#!/bin/sh\n"+strings.Repeat(entry(now-5e6), 3)+entry(now+1e6)+entry(now-4e6)), 0o755)
	ask(t, w, "/v1/journal", 200, &a)
	if len(a.Lines) != 4 || a.Lines[3].Time != (now-4e6)*1000 {
		t.Errorf("%+v", a.Lines)
	}
	os.WriteFile(filepath.Join(bin, "journalctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	ask(t, w, "/v1/journal", 500, nil)
	// What doesn't fit comes later, and journalctl isn't waited for.
	os.WriteFile(filepath.Join(bin, "journalctl"), []byte(script+"while :; do echo '{\"__REALTIME_TIMESTAMP\":\"1700000000000003\"}'; done\n"), 0o755)
	// What has the same time as that comes with it, not half now.
	lines, more, err := journal(t.Context(), 1700000000000001000, 200)
	if len(lines) != 1 || lines[0].Unit != "comin" || !more || err != nil {
		t.Errorf("%v %v %v", lines, more, err)
	}
}

// Version 2 doesn't start, and then Docker refuses to remove it. Until that
// works the copy of the data is all there is.
func TestFailedUndoKeepsTheData(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	e, _ := w.entry("poll")
	e.op.Lock()
	var err error
	func() {
		defer e.op.Unlock()
		if err = w.update(e, func(a *App) { a.Pending = &Pending{Version: 2} }); err != nil {
			t.Fatal(err)
		}
		a := w.get(e)
		if err = w.snapshot(t.Context(), &a, 2); err != nil {
			t.Fatal(err)
		}
		if err = w.update(e, func(a *App) { a.Pending.Snapshot = true }); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(w.dataDir("poll"), "note"), []byte("wrecked"), 0o600)
		fake.set("DELETE /containers")
		if err = w.undo(t.Context(), e, w.get(e).Pending); err == nil {
			t.Fatal("undo worked")
		}
		w.forget(t.Context(), e, 2) // as a deploy does then
	}()
	if _, err := os.Stat(w.snapshotDir("poll", 2)); err != nil {
		t.Fatal("the only copy of the data is gone")
	}

	// Nothing may build on the wrecked data.
	secret := "x"
	if err := w.SetSecret(t.Context(), "poll", "KEY", &secret); err == nil {
		t.Error("a secret was set and the app started")
	}
	if err := w.Start(t.Context(), "poll"); err == nil {
		t.Error("the app was started")
	}
	if _, err := w.Rollback(t.Context(), "poll", 1); err == nil {
		t.Error("rolled back")
	}
	// Stopping is always possible, but Docker refuses that here as well.

	fake.set("")
	w.settleAll(t.Context())
	if a := w.get(e); a.Pending != nil || a.Versions[2] != nil {
		t.Errorf("not settled: %+v", a)
	}
	if got := note(t, w); got != "precious" {
		t.Errorf("the data is %q", got)
	}
	if fake.running != "one" {
		t.Errorf("%q runs", fake.running)
	}
}

// Docker refuses once to start the old version again.
func TestDeletedAppKeepsOnlyItsData(t *testing.T) {
	for name, c := range map[string]struct {
		pending *Pending
		broken  bool
		want    []string
	}{
		"an app at rest":              {want: nil},
		"the data was not copied yet": {pending: &Pending{Version: 2}, want: nil},
		// The data may be wrecked: the copy is the good one.
		"an undo that never worked": {pending: &Pending{Version: 2, Snapshot: true}, want: []string{"2"}},
		"unknown state":             {broken: true, want: []string{"1", "2"}},
	} {
		t.Run(name, func(t *testing.T) {
			w, _, _ := testWorker(t, nil)
			os.WriteFile(filepath.Join(w.dataDir("poll"), "note"), []byte("precious"), 0o600)
			e, _ := w.entry("poll")
			a := w.get(e)
			for _, version := range []int{1, 2} {
				if err := w.snapshot(t.Context(), &a, version); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.update(e, func(a *App) { a.Pending = c.pending }); err != nil {
				t.Fatal(err)
			}
			w.Delete(t.Context(), "poll") // fails at the end: there is no Caddy here
			trash, _ := filepath.Glob(filepath.Join(w.cfg.AppData, "trash", "poll-*"))
			if len(trash) != 1 {
				t.Fatal(trash)
			}
			if c.broken {
				os.WriteFile(filepath.Join(trash[0], "app.json"), []byte("{"), 0o600)
			}
			w.cfg.TrashFor.Duration = time.Hour
			for range 2 {
				w.emptyTrash()
			}
			var left []string
			copies, _ := os.ReadDir(filepath.Join(trash[0], "snapshots"))
			for _, d := range copies {
				left = append(left, d.Name())
			}
			if !slices.Equal(left, c.want) {
				t.Errorf("copies left: %v, want %v", left, c.want)
			}
			if b, _ := os.ReadFile(filepath.Join(trash[0], "data", "note")); string(b) != "precious" {
				t.Errorf("the data: %q", b)
			}
		})
	}
}

func TestAppThatShouldRunIsStartedAgain(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	e, _ := w.entry("poll")
	fake.set("/containers/create")
	e.op.Lock()
	w.switchTo(t.Context(), e, 2)
	e.op.Unlock()
	if a := w.get(e); fake.running != "" || a.Pending != nil {
		t.Fatalf("%q runs, %+v", fake.running, a)
	}
	fake.set("")
	w.settleAll(t.Context())
	if fake.running != "one" {
		t.Errorf("%q runs", fake.running)
	}
}

// After an update of gVisor, Docker can't control what the old one still runs.
func TestAppMovesToANewRuntime(t *testing.T) {
	const at, labels = `{"State":{"Running":true,"Paused":%t},"Config":{"Labels":{"apps.version":"1"%s}}}`, `,"apps.runtime":"new"`
	for name, c := range map[string]struct {
		state   string
		stopped bool
		created bool
		running string
	}{
		"on the new one":             {state: fmt.Sprintf(at, false, labels), running: "one"},
		"on an old one":              {state: fmt.Sprintf(at, false, `,"apps.runtime":"old"`), created: true, running: "one"},
		"from before there was one":  {state: fmt.Sprintf(at, false, ""), created: true, running: "one"},
		"paused, on an old one":      {state: fmt.Sprintf(at, true, ""), created: true, running: "one"},
		"stopped, but still running": {state: fmt.Sprintf(at, false, ""), stopped: true},
	} {
		t.Run(name, func(t *testing.T) {
			w, fake, _ := testWorker(t, func(a *App) { a.Stopped = c.stopped })
			w.cfg.RuntimeVersion = "new"
			fake.running, fake.state = "one", c.state
			w.settleAll(t.Context())
			if created := slices.Contains(fake.calls, "POST /containers/create"); created != c.created {
				t.Errorf("created: %v, want %v", created, c.created)
			}
			stop, remove := slices.Index(fake.calls, "POST /containers/app-poll/stop"), slices.Index(fake.calls, "DELETE /containers/app-poll")
			if c.created && (stop < 0 || stop > remove) {
				t.Errorf("not stopped before it was removed: %q", fake.calls)
			}
			if c.created && fake.labels["apps.runtime"] != "new" {
				t.Errorf("its labels: %v", fake.labels)
			}
			if fake.running != c.running {
				t.Errorf("%q runs, not %q", fake.running, c.running)
			}
			if got := note(t, w); got != "precious" {
				t.Errorf("the data is %q", got)
			}
		})
	}
}

// Docker removes a container only once all of its output has been read.
func TestRefusedImageEndsTheBuild(t *testing.T) {
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Fatal(err)
	}
	w, fake, _ := testWorker(t, nil)
	w.cfg.MaxImage, w.cfg.BuildTimeout.Duration = 1<<30, 10*time.Second
	dir := t.TempDir()
	image, started, ended := filepath.Join(dir, "image"), filepath.Join(dir, "started"), filepath.Join(dir, "ended")
	files := append(node(tar.TypeChar, 10, 229), file{name: "rest", body: strings.Repeat("x", 10<<20)})
	os.WriteFile(image, archive(files...), 0o600)
	os.WriteFile(filepath.Join(os.Getenv("PATH"), "docker"),
		[]byte("#!/bin/sh\n: > "+started+"\n"+cat+" "+image+" 2>/dev/null\n: > "+ended+"\n"), 0o755)
	exists := func(name string) bool { _, err := os.Stat(name); return err == nil }
	hung := false
	fake.before = func(call string) {
		if hung || call != "DELETE /containers/"+buildContainer || !exists(started) {
			return
		}
		for deadline := time.Now().Add(5 * time.Second); !exists(ended) && !hung; time.Sleep(10 * time.Millisecond) {
			hung = time.Now().After(deadline)
		}
	}
	_, err = w.build(t.Context(), image, io.Discard)
	if hung {
		t.Error("nobody read the rest of the build's output")
	}
	if err == nil || !strings.Contains(err.Error(), "device file") {
		t.Errorf("the build ended with: %v", err)
	}
}

// Docker starts a crashed app again, and from then on says its code is 0.
func TestExitCodeIsNotMadeUp(t *testing.T) {
	const exited = "the app exited while starting"
	for state, want := range map[string]string{
		`{"State":{"Running":false,"ExitCode":7}}`:                                   exited + ", with code 7",
		`{"RestartCount":1,"State":{"Running":true,"Restarting":true,"ExitCode":7}}`: exited + ", with code 7",
		`{"RestartCount":1,"State":{"Running":true,"ExitCode":0}}`:                   exited,
	} {
		w, fake, _ := testWorker(t, nil)
		fake.running, fake.state = "one", state
		if err := w.waitReady(t.Context(), App{Name: "poll", Port: 1}); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", state, err, want)
		}
	}
}

func TestRestoreNeedsACopy(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	e, _ := w.entry("poll")
	a := w.get(e)
	if err := w.restore(t.Context(), &a, 2); err == nil {
		t.Error("restored from nothing")
	}
	if got := note(t, w); got != "precious" {
		t.Errorf("the data is %q", got)
	}
}

// A version's limits come and go with it. The new one here allows less data
// than there is, which must not get in the way of putting it back.
func TestLimitsFollowTheVersion(t *testing.T) {
	w, _, quotas := testWorker(t, nil)
	e, _ := w.entry("poll")
	e.op.Lock()
	output, err := w.switchTo(t.Context(), e, 2)
	e.op.Unlock()
	if err == nil {
		t.Fatalf("the app that exits was accepted: %s", output)
	}
	want := "project -s -p " + w.snapshotDir("poll", 2) + " 1001001\nlimit -p bhard=100m ihard=20000 1001\nlimit -p bhard=0 ihard=0 1001\nlimit -p bhard=500m ihard=60000 1001\n"
	if got := quotas(); got != want {
		t.Errorf("quotas were\n%swant\n%s", got, want)
	}
	if got := note(t, w); got != "precious" {
		t.Errorf("the data is %q", got)
	}
	if l := w.list()[0].Limits; l.DataMB != 500 {
		t.Errorf("limits are %+v", l)
	}
}

// The disk filled up while the deploy waited for other builds.
func TestNoBuildWithoutRoom(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	e, _ := w.entry("poll")
	w.cfg.MaxImage = 1 << 60
	d := &Deployment{Version: 3, log: &lockedTail{Tail: docker.Tail{Max: 100}}}
	if err := w.buildAndSwitch(t.Context(), e, d, "/nonexistent"); !isUserError(err) {
		t.Errorf("got %v", err)
	}
}

func TestBuildTimesAreKept(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	e, _ := w.entry("poll")
	begin := time.Now().Add(-time.Minute)
	at := func(seconds int) time.Time { return begin.Add(time.Duration(seconds) * time.Second) }
	w.countBuild(e, &Deployment{accepted: begin, began: at(10), built: at(40)}, true)
	w.countBuild(e, &Deployment{accepted: begin, began: at(10), built: at(30)}, false) // it didn't start
	w.countBuild(e, &Deployment{accepted: begin, began: at(10)}, false)                // the build failed
	w.countBuild(e, &Deployment{accepted: begin}, false)                               // refused before

	metrics := func(w *Worker) string {
		rec := httptest.NewRecorder()
		w.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return rec.Body.String()
	}
	again, err := New(t.Context(), w.cfg, w.log)
	if err != nil {
		t.Fatal(err)
	}
	for when, body := range map[string]string{"now": metrics(w), "after a restart": metrics(again)} {
		for _, want := range []string{
			`apps_app_builds_total{app="poll",result="good"} 2`,
			`apps_app_builds_total{app="poll",result="failed"} 1`,
			`apps_app_build_seconds_total{app="poll"} 50`,
			`apps_app_last_deployment_seconds{app="poll",phase="wait"} 10`,
			`apps_app_last_deployment_seconds{app="poll",phase="build"} 30`,
			`apps_app_last_deployment_seconds{app="poll",phase="start"} 2`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s, there is no %s in\n%s", when, want, body)
			}
		}
	}

	// Another app has got the name since.
	w.apps["poll"] = &entry{app: App{Name: "poll"}}
	w.countBuild(e, &Deployment{accepted: begin, began: at(10), built: at(40)}, true)
	if again, err = New(t.Context(), w.cfg, w.log); err != nil || again.apps["poll"].app.Builds.Good != 2 {
		t.Errorf("a deleted app's build was counted: %v", err)
	}
}

func TestOldVersionIsRefusedBeforeTheUpload(t *testing.T) {
	w, _, _ := testWorker(t, nil)
	r := strings.NewReader("the upload")
	if err := w.Deploy(t.Context(), "poll", 2, Asked{}, r); !isUserError(err) {
		t.Errorf("got %v", err)
	}
	if r.Len() != 10 {
		t.Error("the upload was read")
	}
}

// A deploy that the worker died in the middle of has failed, however far it got.
func TestInterruptedDeployIsForgotten(t *testing.T) {
	for name, pending := range map[string]*Pending{"before the switch": nil, "during it": {Version: 2}} {
		t.Run(name, func(t *testing.T) {
			w, _, _ := testWorker(t, func(a *App) { a.Stopped, a.Pending = true, pending })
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

// Docker refuses to remove a container that ends just as it is killed.
func TestRemoveContainerThatIsEnding(t *testing.T) {
	w, fake, _ := testWorker(t, nil)
	fake.running, fake.dying = "one", 1
	if err := w.docker.Remove(t.Context(), "app-poll"); err != nil || fake.running != "" {
		t.Errorf("%q still runs: %v", fake.running, err)
	}
	fake.dying = 100
	if err := w.docker.Remove(t.Context(), "app-poll"); !docker.IsStatus(err, 500) {
		t.Errorf("a container that stays gives %v", err)
	}
}
