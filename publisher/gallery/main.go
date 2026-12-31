// The gallery shows every page of the console with invented data. It needs no
// database, OpenFGA or worker, and isn't in the image.
//
//	go run ./gallery
package main

import (
	"flag"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/console/sample"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8090", "where to answer")
	names := flag.Bool("names", false, "only say which pages there are")
	flag.Parse()
	if *names {
		for _, s := range sample.All() {
			fmt.Println(s.Name)
		}
		return
	}
	fmt.Printf("http://%s/gallery\n", *listen)
	log.Fatal(http.ListenAndServe(*listen, handler()))
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(console.AssetPattern, console.ServeAsset)
	mux.HandleFunc("GET "+console.JoinStyles, console.ServeJoinStyles)
	mux.HandleFunc("GET /gallery", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, "<!doctype html><meta name=viewport content='width=device-width'><title>Gallery</title><ul>")
		for _, s := range sample.All() {
			fmt.Fprintf(rw, "<li><a href='/gallery/%[1]s'>%[1]s</a>\n", html.EscapeString(s.Name))
		}
	})
	// What the script asks for, which a test can change. Each test has one of
	// its own, by the page's query: /gallery/script?of=mine.
	var states sync.Map
	stateOf := func(r *http.Request) string {
		s, _ := states.Load(r.URL.Query().Get("of"))
		text, _ := s.(string)
		return text
	}
	mux.HandleFunc("GET /gallery/state", func(rw http.ResponseWriter, r *http.Request) {
		if stateOf(r) == "broken" {
			http.Error(rw, "broken", http.StatusInternalServerError)
			return
		}
		fmt.Fprint(rw, stateOf(r))
	})
	// The script's page sends its forms here. An answer takes as long as a test
	// says, and tells what was sent and how often.
	var sent sync.Map
	mux.HandleFunc("POST /gallery/slow", func(rw http.ResponseWriter, r *http.Request) {
		of := r.URL.Query().Get("of")
		n, _ := sent.LoadOrStore(of, new(atomic.Int64))
		times := n.(*atomic.Int64).Add(1)
		takes, _ := time.ParseDuration(r.URL.Query().Get("takes"))
		select {
		case <-r.Context().Done():
		case <-time.After(min(takes, time.Minute)):
		}
		fmt.Fprintf(rw, "sent %s, %d", r.FormValue("change"), times)
	})
	mux.HandleFunc("POST /gallery/state", func(_ http.ResponseWriter, r *http.Request) {
		states.Store(r.URL.Query().Get("of"), r.URL.Query().Get("is"))
	})
	for _, s := range sample.All() {
		// A form in a sample sends to its real address, so that shows nothing.
		mux.HandleFunc("GET /gallery/"+s.Name, func(rw http.ResponseWriter, r *http.Request) {
			page := s.Page
			if try, ok := page.(*console.Tryout); ok && r.URL.RawQuery != "" {
				mine := *try
				mine.Follow = console.Follow{Address: "/gallery/state?of=" + url.QueryEscape(r.URL.Query().Get("of")), State: stateOf(r), Busy: r.URL.Query().Has("busy")}
				page = &mine
			}
			b, err := console.Render(page)
			if err != nil {
				http.Error(rw, err.Error(), http.StatusInternalServerError)
				return
			}
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			rw.Header().Set("Content-Security-Policy", console.Policy(page))
			rw.Write(b)
		})
	}
	return mux
}
