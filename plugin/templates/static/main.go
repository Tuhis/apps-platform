// Serves the files in public, compressed where that helps. There is nothing to
// change here for an app that is only pages.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const dir = "/public"

// What is kept in memory, before compression. Files beyond it come from the disk.
const memory = 64 << 20

type file struct {
	name, kind, etag string
	body, small      []byte // small is compressed. Both can be missing
}

func main() {
	files, err := load(dir, memory)
	if err != nil {
		log.Fatal(err)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Fatal(http.ListenAndServe("0.0.0.0:"+port, serve(files)))
}

// load reads every file once, and returns them by their path in the address.
func load(dir string, room int64) (map[string]*file, error) {
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
	files := map[string]*file{}
	return files, fs.WalkDir(os.DirFS(dir), ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		f := &file{name: path.Join(dir, name), kind: mime.TypeByExtension(path.Ext(name))}
		info, err := os.Stat(f.name) // of what a link leads to
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		content, err := os.Open(f.name)
		if err != nil {
			return err
		}
		defer content.Close()
		var start, body bytes.Buffer
		hash := sha256.New()
		to := io.Writer(hash)
		if info.Size() <= room {
			room -= info.Size()
			to = io.MultiWriter(hash, &body)
		}
		if _, err := io.Copy(to, io.TeeReader(io.LimitReader(content, 512), &start)); err != nil {
			return err
		}
		if _, err := io.Copy(to, content); err != nil {
			return err
		}
		if f.kind == "" {
			f.kind = http.DetectContentType(start.Bytes())
		}
		f.etag = fmt.Sprintf("%x", hash.Sum(nil)[:12])
		if to != io.Writer(hash) {
			f.body = body.Bytes()
			f.small = compress(f.kind, f.body)
		}
		files["/"+name] = f
		if path.Base(name) == "index.html" {
			files[strings.TrimSuffix("/"+name, "index.html")] = f
		}
		return nil
	})
}

// compress returns nil if it isn't worth it, as for pictures and videos.
func compress(kind string, body []byte) []byte {
	text := false
	for _, part := range []string{"text/", "javascript", "json", "xml", "wasm", "font/ttf", "image/bmp"} {
		text = text || strings.Contains(kind, part)
	}
	if !text || len(body) < 500 {
		return nil
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Write(body)
	z.Close()
	if b.Len() > len(body)*9/10 {
		return nil
	}
	return b.Bytes()
}

func serve(files map[string]*file) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "These are only pages.", http.StatusMethodNotAllowed)
			return
		}
		f := files[r.URL.Path]
		if f == nil {
			if files[r.URL.Path+"/"] != nil {
				to := url.URL{Path: "./" + path.Base(r.URL.Path) + "/", RawQuery: r.URL.RawQuery}
				http.Redirect(w, r, to.String(), http.StatusFound)
				return
			}
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.kind)
		// The browser keeps it, and asks each time whether it is still the same. So
		// nobody sees an old version, and what hasn't changed isn't sent again.
		h.Set("Cache-Control", "no-cache")
		if f.small != nil {
			h.Set("Vary", "Accept-Encoding")
			if r.Header.Get("Range") == "" && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				h.Set("Content-Encoding", "gzip")
				h.Set("Content-Length", strconv.Itoa(len(f.small)))
				h.Set("ETag", `"`+f.etag+`-gzip"`)
				http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.small))
				return
			}
		}
		h.Set("ETag", `"`+f.etag+`"`)
		if f.body != nil {
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.body))
			return
		}
		content, err := os.Open(f.name)
		if err != nil {
			log.Print(err)
			http.Error(w, "Something went wrong.", http.StatusInternalServerError)
			return
		}
		defer content.Close()
		http.ServeContent(w, r, "", time.Time{}, content)
	})
}
