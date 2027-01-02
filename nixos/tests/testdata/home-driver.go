// Stands for the publisher in home.nix, with the publisher's own client of the
// relay: it connects computers that have the code, and passes on orders that the
// test sends in plain HTTP. packages.nix builds it in the publisher's module, and so
// does cmd/home-worker/try.sh, where it is the relay too.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/relay"
)

const id = "0123456789abcdef0123456789abcdef"

func main() {
	client := relay.NewClient(os.Getenv("RELAY_URL"), os.Getenv("RELAY_KEY_FILE"), os.Getenv("ORDERS_KEY_FILE"))
	if address := os.Getenv("RELAY_ADDRESS"); strings.HasPrefix(address, "http://") {
		g := relay.New(relay.Config{Domain: "apps.test", Address: address, KeyFile: os.Getenv("RELAY_KEY_FILE")}, slog.New(slog.NewTextHandler(os.Stderr, nil)))
		for port, h := range map[string]http.Handler{"9001": g.Computers(), "9002": g.Publisher(), "9003": g.Visits()} {
			go func() { log.Fatal(relay.Server("127.0.0.1:"+port, h).ListenAndServe()) }()
		}
	}
	var mu sync.Mutex
	table := relay.Table{Computers: map[string]relay.Computer{}}
	apps := map[string]bool{}
	tell := func() {
		mu.Lock()
		defer mu.Unlock()
		if c, ok := table.Computers[id]; ok {
			c.Apps = apps
			table.Computers[id] = c
		}
		if err := client.Tell(context.Background(), table); err != nil {
			log.Println(err)
		}
	}
	go func() {
		for ; ; time.Sleep(time.Second) {
			tell()
		}
	}()
	http.HandleFunc("POST /connect-computer", func(rw http.ResponseWriter, r *http.Request) {
		var about struct {
			Code, Name, Key, System string
			Identity                []byte
		}
		if json.NewDecoder(r.Body).Decode(&about) != nil || about.Code != "good" {
			http.Error(rw, "This code doesn't work.", http.StatusBadRequest)
			return
		}
		key, err := client.PublicKey()
		if err != nil {
			log.Fatal(err)
		}
		mu.Lock()
		table.Computers[id] = relay.Computer{Identity: about.Identity}
		mu.Unlock()
		tell()
		json.NewEncoder(rw).Encode(map[string]any{"id": id, "relay": os.Getenv("RELAY_ADDRESS"), "publisher": []byte(key)})
	})
	// Which apps visits go to.
	http.HandleFunc("PUT /apps", func(_ http.ResponseWriter, r *http.Request) {
		now := map[string]bool{}
		json.NewDecoder(r.Body).Decode(&now)
		mu.Lock()
		apps = now
		mu.Unlock()
		tell()
	})
	http.HandleFunc("/orders/", func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		identity := table.Computers[id].Identity
		mu.Unlock()
		if identity == nil {
			http.Error(rw, "no computer", http.StatusServiceUnavailable)
			return
		}
		(&httputil.ReverseProxy{
			Transport: client.To(id, ed25519.PublicKey(identity)),
			Rewrite: func(p *httputil.ProxyRequest) {
				p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", "home", "home"
				p.Out.URL.Path, p.Out.URL.RawPath = strings.TrimPrefix(p.In.URL.Path, "/orders"), ""
			},
		}).ServeHTTP(rw, r)
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:9000", nil))
}
