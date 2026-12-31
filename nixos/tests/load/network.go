package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// What network-limits.nix needs: more orders for the loud app, a server on the
// internet ("load peer"), and visitors that stay ("load stay").

var zeros = make([]byte, 64<<10)

func number(r *http.Request, name string) int {
	n, _ := strconv.Atoi(r.FormValue(name))
	return n
}

func networkOrders() {
	// Bytes to a visitor.
	http.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		for range number(r, "mb") * 16 {
			if _, err := w.Write(zeros); err != nil {
				return
			}
		}
	})
	// A request that isn't over until the visitor goes: like server-sent events,
	// or with Upgrade like a WebSocket.
	http.HandleFunc("/stay", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: 1\n\n")
			http.NewResponseController(w).Flush()
			<-r.Context().Done()
			return
		}
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		io.Copy(io.Discard, c)
	})
	// Bytes to or from the internet, over n connections, for some seconds or until
	// the caller goes.
	http.HandleFunc("/transfer", func(w http.ResponseWriter, r *http.Request) {
		end := time.Now().Add(time.Duration(number(r, "seconds")) * time.Second)
		var all sync.WaitGroup
		for range number(r, "n") {
			all.Go(func() {
				c, err := net.DialTimeout("tcp", r.FormValue("to"), 5*time.Second)
				if err != nil {
					return
				}
				defer c.Close()
				defer context.AfterFunc(r.Context(), func() { c.Close() })()
				c.SetDeadline(end)
				io.WriteString(c, r.FormValue("what")+"\n")
				if r.FormValue("what") == "take" {
					for {
						if _, err := c.Write(zeros); err != nil {
							return
						}
					}
				}
				io.Copy(io.Discard, c)
			})
		}
		all.Wait()
	})
	// Headers of this many bytes in all, as many as fit, and a body that comes
	// when the visitor has gone.
	http.HandleFunc("/heavy", func(w http.ResponseWriter, r *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		// Of this type, the proxy passes the headers on at once.
		var out strings.Builder // 100 at a time, with one core
		out.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n")
		n := number(r, "n")
		for i := 0; ; i++ {
			line := strconv.FormatInt(int64(i), 36) + ":\r\n"
			if out.Len()+len(line)+2 > n {
				break
			}
			out.WriteString(line)
		}
		out.WriteString("\r\n")
		io.WriteString(c, out.String())
		io.Copy(io.Discard, c)
	})
	// A page with this many bytes of headers, in lines of 1 KB, or without a
	// number, headers that don't end.
	http.HandleFunc("/headers", func(w http.ResponseWriter, r *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		out := bufio.NewWriter(c)
		io.WriteString(out, "HTTP/1.1 200 OK\r\nConnection: close\r\n")
		n := number(r, "n")
		for i := 0; n == 0 || i < n>>10; i++ {
			value := ""
			if n > 0 {
				value = strings.Repeat("x", 1000)
			}
			if _, err := fmt.Fprintf(out, "X-%d: %s\r\n", i, value); err != nil {
				return
			}
		}
		io.WriteString(out, "\r\nok\n")
		out.Flush()
	})
	// Connections that stay open.
	var mu sync.Mutex
	var open []net.Conn
	http.HandleFunc("/connect", func(w http.ResponseWriter, r *http.Request) {
		var all sync.WaitGroup
		turns := make(chan bool, 50)
		for range number(r, "n") {
			turns <- true
			all.Go(func() {
				defer func() { <-turns }()
				c, err := net.DialTimeout("tcp", r.FormValue("to"), 4*time.Second)
				if err != nil {
					return
				}
				io.WriteString(c, "echo\n")
				mu.Lock()
				open = append(open, c)
				mu.Unlock()
			})
		}
		all.Wait()
		fmt.Fprintln(w, len(open))
	})
	// How many of them still carry something.
	http.HandleFunc("/alive", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var alive atomic.Int64
		var all sync.WaitGroup
		for _, c := range open {
			all.Go(func() {
				c.SetDeadline(time.Now().Add(5 * time.Second))
				b := []byte("x")
				if _, err := c.Write(b); err != nil {
					return
				}
				if _, err := io.ReadFull(c, b); err == nil {
					alive.Add(1)
				}
			})
		}
		all.Wait()
		fmt.Fprintln(w, alive.Load())
	})
	http.HandleFunc("/disconnect", func(http.ResponseWriter, *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range open {
			c.Close()
		}
		open = nil
	})
	// Lines of a size, as fast as they go, for n seconds.
	http.HandleFunc("/flood", func(_ http.ResponseWriter, r *http.Request) {
		size, n := number(r, "size"), number(r, "n")
		lines := []byte(strings.Repeat(strings.Repeat("x", size)+"\n", 1+16000/(1+size)))
		go forSeconds(n, func() { os.Stdout.Write(lines) })
	})
}

// peer listens where apps may connect to. The first line of a connection says
// what it is for. Port 9000 tells how many bytes went each way.
func peer() {
	var taken, given, open atomic.Int64
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]int64{"taken": taken.Load(), "given": given.Load(), "open": open.Load()})
	})
	go func() { log.Fatal(http.ListenAndServe(":9000", nil)) }()
	l, err := net.Listen("tcp", ":80")
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			defer c.Close()
			open.Add(1)
			defer open.Add(-1)
			in := bufio.NewReader(c)
			what, _ := in.ReadString('\n')
			switch strings.TrimSpace(what) {
			case "take":
				b := make([]byte, 64<<10)
				for {
					n, err := in.Read(b)
					taken.Add(int64(n))
					if err != nil {
						return
					}
				}
			case "give":
				for {
					n, err := c.Write(zeros)
					given.Add(int64(n))
					if err != nil {
						return
					}
				}
			case "echo":
				io.Copy(c, in)
			}
		}()
	}
}

// stay opens n requests that stay, plain, upgraded or with 16 KB of headers, and
// prints how many of each status came back.
func stay(addr, host, count, kind string) {
	n, _ := strconv.Atoi(count)
	var mu sync.Mutex
	got := map[string]int{}
	var open []net.Conn // or they would be closed as garbage
	var all sync.WaitGroup
	for range n {
		all.Go(func() {
			status := func() string {
				c, err := net.DialTimeout("tcp", addr, 5*time.Second)
				if err != nil {
					return "none"
				}
				path, upgrade := "/stay", ""
				if kind == "headers" {
					path = "/heavy?n=16384"
				}
				if kind == "websocket" {
					upgrade = "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\n"
				}
				fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", path, host, upgrade)
				c.SetReadDeadline(time.Now().Add(10 * time.Second))
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return "none"
				}
				status := strings.Fields(line)[1]
				if status[0] != '1' && status[0] != '2' {
					c.Close() // turned away
					return status
				}
				mu.Lock()
				defer mu.Unlock()
				open = append(open, c)
				return status
			}()
			mu.Lock()
			got[status]++
			mu.Unlock()
		})
		time.Sleep(2 * time.Millisecond)
	}
	all.Wait()
	json.NewEncoder(os.Stdout).Encode(got)
	time.Sleep(time.Hour)
	runtime.KeepAlive(open)
}
