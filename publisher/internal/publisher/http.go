package publisher

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
)

//go:embed console.css
var css []byte

// Handler serves everything the proxy sends here. What needs a login checks
// for one itself, whichever route the request came by.
func (p *Publisher) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", p.mcpHandler())
	mux.HandleFunc("GET "+metadataPath, p.metadataHandler)
	mux.HandleFunc("GET "+metadataPath+"/mcp", p.metadataHandler)
	mux.HandleFunc("PUT /uploads/{id}", p.uploadHandler)
	mux.HandleFunc("GET /downloads/{id}", p.downloadHandler)
	mux.HandleFunc("GET /console.css", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/css; charset=utf-8")
		rw.Write(css)
	})
	mux.HandleFunc(console.AssetPattern, console.ServeAsset)
	join := http.NewServeMux()
	p.joinRoutes(join)
	mux.Handle(joinPath, http.NewCrossOriginProtection().Handler(join))
	mux.Handle("/", p.console())
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h := rw.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		// A page of another site that opens this one gets no hold of its window.
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		mux.ServeHTTP(rw, r)
	})
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(v)
}

// Server has no overall timeout: uploads set their own, and a deploy call
// waits for a minute.
func Server(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
}
