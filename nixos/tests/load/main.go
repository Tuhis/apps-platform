// load is both apps of limits.nix and network-limits.nix, the quiet one and the loud one, and the
// client that times the quiet one. The loud one takes its orders over HTTP.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

var kept [][]byte

// What runs until its time is over, or until /calm.
var (
	loads sync.WaitGroup
	calm  atomic.Int64 // how often there was one
)

func main() {
	switch {
	case len(os.Args) < 2:
		serve()
	case os.Args[1] == "sleep":
		time.Sleep(time.Hour)
	case os.Args[1] == "probe":
		probe(os.Args[2], os.Args[3], os.Args[4], len(os.Args) > 5)
	case os.Args[1] == "peer":
		peer()
	case os.Args[1] == "stay":
		stay(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
	}
}

func serve() {
	if _, err := os.Stat("/data/die"); err == nil {
		fmt.Println("dying, as told")
		time.Sleep(200 * time.Millisecond)
		os.Exit(4)
	}
	n := func(r *http.Request) int { n, _ := strconv.Atoi(r.FormValue("n")); return n }
	order := func(path string, f func(r *http.Request) any) {
		http.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, f(r)) })
	}
	order("/", func(*http.Request) any { return "ok" })
	order("/cpu", func(*http.Request) any {
		x := 0
		for i := range 20_000_000 {
			x += i * i
		}
		return x
	})
	order("/sync", func(*http.Request) any { return write("/data/quiet", make([]byte, 4096), 1, true) })
	order("/note", func(*http.Request) any { b, _ := os.ReadFile("/data/note"); return string(b) })
	order("/keep", func(r *http.Request) any { return os.WriteFile("/data/note", []byte(r.FormValue("text")), 0o600) })

	order("/doom", func(*http.Request) any { os.WriteFile("/data/die", nil, 0o600); os.Exit(4); return nil })

	order("/burn", func(r *http.Request) any { // n threads, for s seconds
		s, _ := strconv.Atoi(r.FormValue("s"))
		for range n(r) {
			forSeconds(s, func() {})
		}
		return "burning"
	})
	order("/hold", func(r *http.Request) any { // n MB of memory
		b := make([]byte, n(r)<<20)
		for i := range b {
			b[i] = byte(i * 7)
		}
		kept = append(kept, b)
		return "held"
	})
	order("/fork", func(r *http.Request) any {
		for i := range n(r) {
			if err := exec.Command("/load", "sleep").Start(); err != nil {
				return fmt.Sprint(i, err)
			}
		}
		return "forked"
	})
	order("/fill", func(r *http.Request) any { return write("/data/fill", make([]byte, 1<<20), n(r), true) })
	order("/write", func(r *http.Request) any { // files of 32 MB, synced, for n seconds
		forSeconds(n(r), func() { write("/data/big", make([]byte, 1<<20), 32, true) })
		return "writing"
	})
	order("/syncs", func(r *http.Request) any { // small ones, by 8 at a time
		for i := range 8 {
			forSeconds(n(r), func() { write(fmt.Sprint("/data/small", i), make([]byte, 4096), 1, true) })
		}
		return "syncing"
	})
	order("/read", func(r *http.Request) any { // what /fill wrote: more than fits in its memory
		forSeconds(n(r), func() {
			f, err := os.Open("/data/fill")
			if err == nil {
				io.CopyBuffer(struct{ io.Writer }{io.Discard}, struct{ io.Reader }{f}, make([]byte, 1<<20))
				f.Close()
			}
		})
		return "reading"
	})
	order("/calm", func(*http.Request) any { calm.Add(1); loads.Wait(); return "calm" })
	order("/exit", func(r *http.Request) any { os.Exit(n(r)); return nil })
	order("/print", func(r *http.Request) any { fmt.Println(r.FormValue("text")); return "printed" })
	networkOrders()
	fmt.Println(http.ListenAndServe(":8080", nil))
}

func forSeconds(n int, f func()) {
	begin, turn := time.Now(), calm.Load()
	loads.Go(func() {
		for time.Since(begin) < time.Duration(n)*time.Second && calm.Load() == turn {
			f()
		}
	})
}

func write(name string, b []byte, times int, sync bool) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer f.Close()
	for range times {
		if _, err := f.Write(b); err != nil {
			return err
		}
	}
	if sync {
		return f.Sync()
	}
	return nil
}

// probe asks an app again and again and prints how long it took, in ms. With
// fresh, each time on a new connection.
func probe(url, host, seconds string, fresh bool) {
	s, _ := strconv.Atoi(seconds)
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: fresh}}
	var times []float64
	failed := 0
	for begin := time.Now(); time.Since(begin) < time.Duration(s)*time.Second; time.Sleep(10 * time.Millisecond) {
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			panic(err)
		}
		req.Host = host
		t := time.Now()
		res, err := client.Do(req)
		if err == nil {
			_, err = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		if err != nil || res.StatusCode != 200 {
			failed++
			continue
		}
		times = append(times, float64(time.Since(t).Microseconds())/1000)
	}
	sort.Float64s(times)
	at := func(p int) float64 {
		if len(times) == 0 {
			return 0
		}
		return times[len(times)*p/100]
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{"n": len(times), "failed": failed, "p50": at(50), "p95": at(95), "max": at(99)})
}
