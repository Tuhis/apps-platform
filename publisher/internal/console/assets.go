package console

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
)

//go:embed styles/*.css scripts/*.js fonts/*.woff2
var assetFiles embed.FS

var types = map[string]string{".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".woff2": "font/woff2"}

// assets are the files that pages load, by name. The styles are one file, in
// the order of their names.
var assets = func() map[string][]byte {
	all := map[string][]byte{}
	for _, dir := range []string{"styles", "scripts", "fonts"} {
		files, err := fs.ReadDir(assetFiles, dir) // sorted
		if err != nil {
			panic(err)
		}
		for _, f := range files {
			b, err := assetFiles.ReadFile(dir + "/" + f.Name())
			if err != nil {
				panic(err)
			}
			if dir == "styles" {
				all["console.css"] = append(all["console.css"], b...)
			} else {
				all[f.Name()] = b
			}
		}
	}
	return all
}()

// hash is of all files together: the styles name the fonts beside them.
var hash = func() string {
	var names []string
	for name := range assets {
		names = append(names, name)
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		sum := sha256.Sum256(assets[name])
		h.Write([]byte(name))
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}()

// Asset is the address of a file.
func Asset(name string) string {
	if assets[name] == nil {
		panic("no such asset: " + name)
	}
	return "/assets/" + hash + "/" + name
}

const AssetPattern = "GET /assets/{hash}/{file}"

// ServeAsset answers without a login. During an update, a page of one release
// may ask the other one: it gets what this one has, but doesn't keep it.
func ServeAsset(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	b := assets[name]
	if b == nil {
		http.NotFound(rw, r)
		return
	}
	h := rw.Header()
	h.Set("Content-Type", types[strings.ToLower(path.Ext(name))])
	h.Set("Cache-Control", "no-store")
	if r.PathValue("hash") == hash {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	rw.Write(b)
}
