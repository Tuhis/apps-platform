// Of plugin/templates/static/main.go. It is here because people copy that folder.
// See .github/workflows/plugin.yml for how it runs.
package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServe(t *testing.T) {
	d := t.TempDir()
	put := func(n string, b []byte) {
		os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o755)
		os.WriteFile(filepath.Join(d, n), b, 0o644)
	}
	js := []byte(strings.Repeat("const a = 1;\n", 1000))
	put("index.html", []byte("<h1>hi"))
	put("app.js", js)
	put("sub dir/index.html", []byte("sub"))
	put("empty.txt", nil)
	put("it's.png", []byte("\x89PNG\r\n\x1a\nxxxx"))
	put("big.bin", bytes.Repeat([]byte("x"), 20000))
	put("a?b/index.html", []byte("q"))
	put("site.webmanifest", []byte("{}"))
	os.Symlink("sub dir", filepath.Join(d, "linkdir"))
	os.Symlink("app.js", filepath.Join(d, "link.js"))
	files, err := load(d, 28000) // app.js and the small ones fit, big.bin is after app.js and doesn't
	if err != nil {
		t.Fatal(err)
	}
	if files["/big.bin"].body != nil || files["/app.js"].body == nil {
		t.Error("memory")
	}
	s := httptest.NewServer(serve(files))
	defer s.Close()
	get := func(m, p string, h ...string) (int, map[string][]string, []byte, int64) {
		r := httptest.NewRequest(m, s.URL+p, nil)
		r.RequestURI = ""
		for i := 0; i < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		if r.Header.Get("Accept-Encoding") == "" {
			r.Header.Set("Accept-Encoding", "identity")
		}
		res, err := s.Client().Transport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, b, res.ContentLength
	}
	for _, c := range []struct {
		p          string
		code       int
		kind, body string
	}{
		{"/", 200, "text/html", "<h1>hi"}, {"/index.html", 200, "text/html", "<h1>hi"}, {"/sub%20dir/", 200, "text/html", "sub"},
		{"/it's.png", 200, "image/png", "\x89PNG"}, {"/big.bin", 200, "application/octet-stream", "xxx"}, {"/empty.txt", 200, "text/plain", ""},
		{"/site.webmanifest", 200, "application/manifest+json", "{}"}, {"/link.js", 200, "text/javascript", "const"}, {"/none", 404, "text/plain", ""}, {"/../etc/passwd", 404, "", ""}, {"/%2e%2e/main.go", 404, "", ""},
	} {
		code, h, b, _ := get("GET", c.p)
		if code != c.code || !strings.HasPrefix(h["Content-Type"][0], c.kind) || !strings.HasPrefix(string(b), c.body) {
			t.Errorf("%s: %d %v %.20q", c.p, code, h, b)
		}
	}
	for p, want := range map[string]string{"/sub%20dir?x=1": "/sub%20dir/?x=1", "/a%3Fb": "/a%3Fb/"} {
		if code, h, _, _ := get("GET", p); code != 302 || h["Location"][0] != want {
			t.Errorf("%s: %d %v", p, code, h["Location"])
		}
	}
	code, h, b, n := get("GET", "/app.js", "Accept-Encoding", "gzip, br")
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if plain, _ := io.ReadAll(z); code != 200 || n != int64(len(b)) || len(b) > 1000 || !bytes.Equal(plain, js) {
		t.Error(code, n, len(b), h)
	}
	for _, enc := range []string{"gzip", "identity"} {
		for _, p := range []string{"/app.js", "/big.bin"} {
			_, h, _, _ := get("GET", p, "Accept-Encoding", enc)
			if code, h2, b, _ := get("GET", p, "Accept-Encoding", enc, "If-None-Match", h["Etag"][0]); code != 304 || len(b) != 0 || h2["Content-Length"] != nil {
				t.Error(p, enc, code, h2)
			}
		}
	}
	for _, p := range []string{"/app.js", "/big.bin"} {
		if code, _, b, _ := get("GET", p, "Range", "bytes=0-9", "Accept-Encoding", "gzip"); code != 206 || len(b) != 10 {
			t.Error(p, code, len(b))
		}
	}
	if code, _, b, n := get("HEAD", "/app.js", "Accept-Encoding", "gzip"); code != 200 || len(b) != 0 || n < 10 {
		t.Error(code, n)
	}
	if code, _, _, _ := get("POST", "/"); code != 405 {
		t.Error(code)
	}
}
