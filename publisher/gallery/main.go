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
	mux.HandleFunc("GET /gallery", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(rw, "<!doctype html><meta name=viewport content='width=device-width'><title>Gallery</title><ul>")
		for _, s := range sample.All() {
			fmt.Fprintf(rw, "<li><a href='/gallery/%[1]s'>%[1]s</a>\n", html.EscapeString(s.Name))
		}
	})
	for _, s := range sample.All() {
		// A form in a sample sends to its real address, so that shows nothing.
		mux.HandleFunc("GET /gallery/"+s.Name, func(rw http.ResponseWriter, _ *http.Request) {
			b, err := console.Render(s.Page)
			if err != nil {
				http.Error(rw, err.Error(), http.StatusInternalServerError)
				return
			}
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			rw.Header().Set("Content-Security-Policy", console.Policy(s.Page))
			rw.Write(b)
		})
	}
	return mux
}
