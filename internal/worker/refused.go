package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/Tuhis/apps-platform/internal/docker"
)

// What was refused to each app at its limits. Three parts of the VM count that,
// all outside the sandbox: nftables, Caddy, and the process that passes on the
// app's output (cmd/runsc-output). Each method here returns, by app, how many
// came since the last time, and nothing the first time.
type refused struct {
	mu                           sync.Mutex
	connections, requests, lines tally

	log       *os.File // Caddy's, open between two looks
	logReader *bufio.Reader
	partial   string
	busy      map[string]uint64 // as read from it
}

const maxConnections = 512 // as in nixos/modules/network-limits.nix

// tally remembers counters that may start again from zero, and may have run
// before the worker started.
type tally struct{ last map[string]uint64 }

func (t *tally) since(now map[string]uint64) map[string]uint64 {
	more := map[string]uint64{}
	for app, n := range now {
		before := t.last[app]
		if n < before {
			before = 0
		}
		if t.last != nil && n > before {
			more[app] = n - before
		}
	}
	t.last = now
	return more
}

// refusals is what one look finds, by kind of event and app. A part that can't
// be read doesn't hide the others.
func (w *Worker) refusals(ctx context.Context) map[string]map[string]uint64 {
	connections, err1 := w.connectionsRefused(ctx)
	requests, err2 := w.requestsRefused()
	lines, err3 := w.linesLeftOut()
	if err := errors.Join(err1, err2, err3); err != nil && ctx.Err() == nil {
		w.log.Warn("counting what was refused", "err", err)
	}
	return map[string]map[string]uint64{"connections": connections, "requests": requests, "output": lines}
}

// connectionsRefused counts the connections to the outside that were refused
// because the app had too many open.
func (w *Worker) connectionsRefused(ctx context.Context) (map[string]uint64, error) {
	b, err := exec.CommandContext(ctx, "nft", "-j", "list", "set", "inet", "apps-limits", "refused").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = errors.New("nft: " + strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, err
	}
	byBridge, err := parseRefused(b)
	if err != nil {
		return nil, err
	}
	bridges, err := bridges(ctx, w.docker)
	if err != nil {
		return nil, err
	}
	now := map[string]uint64{}
	for network, bridge := range bridges {
		if app, ok := strings.CutPrefix(network, containerName("")); ok && byBridge[bridge] > 0 {
			now[app] = byBridge[bridge]
		}
	}
	w.refused.mu.Lock()
	defer w.refused.mu.Unlock()
	return w.refused.connections.since(now), nil
}

// parseRefused reads what nft says about the set: packets by interface.
func parseRefused(b []byte) (map[string]uint64, error) {
	var out struct {
		Nftables []struct {
			Set *struct {
				Elem []struct {
					Elem struct {
						Val     string
						Counter struct{ Packets uint64 }
					}
				}
			}
		}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	n := map[string]uint64{}
	for _, o := range out.Nftables {
		if o.Set == nil {
			continue
		}
		for _, e := range o.Set.Elem {
			n[e.Elem.Val] = e.Elem.Counter.Packets
		}
	}
	return n, nil
}

// bridges returns the interface of each network, by the network's name.
func bridges(ctx context.Context, d *docker.Client) (map[string]string, error) {
	var networks []struct {
		Name string
		ID   string `json:"Id"`
	}
	if err := d.Call(ctx, "GET", "/networks", nil, &networks); err != nil {
		return nil, err
	}
	all := map[string]string{}
	for _, n := range networks {
		if len(n.ID) >= 12 {
			all[n.Name] = "br-" + n.ID[:12]
		}
	}
	return all, nil
}

// requestsRefused counts the visitors' requests that Caddy turned away because
// the app had too many already.
func (w *Worker) requestsRefused() (map[string]uint64, error) {
	r := &w.refused
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy == nil {
		r.busy = map[string]uint64{}
	}
	err := w.readBusyLog()
	return r.requests.since(maps.Clone(r.busy)), err
}

// readBusyLog reads what Caddy has added to its log of busy apps, in which every
// line is a request. When the file is full, Caddy begins a new one: what is left
// in the old one is read first.
func (w *Worker) readBusyLog() error {
	r := &w.refused
	for {
		if r.log != nil {
			for {
				s, err := r.logReader.ReadString('\n')
				r.partial += s
				if err == io.EOF {
					break
				} else if err != nil {
					return err
				}
				if app := w.busyApp(r.partial); app != "" {
					r.busy[app]++
				}
				r.partial = ""
			}
		}
		f, err := os.Open(w.cfg.CaddyBusyLog)
		if errors.Is(err, fs.ErrNotExist) { // nobody was turned away yet
			return nil
		} else if err != nil {
			return err
		}
		if r.log != nil {
			old, err1 := r.log.Stat()
			now, err2 := f.Stat()
			if err := errors.Join(err1, err2); err != nil || os.SameFile(old, now) {
				f.Close()
				return err
			}
			r.log.Close()
		}
		r.log, r.logReader, r.partial = f, bufio.NewReader(f), ""
	}
}

func (w *Worker) busyApp(line string) string {
	var entry struct {
		Request struct{ Host string }
	}
	if json.Unmarshal([]byte(line), &entry) != nil {
		return ""
	}
	host := strings.ToLower(entry.Request.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	app, ok := strings.CutSuffix(host, "."+w.cfg.Domain)
	if !ok || !appRE.MatchString(app) {
		return ""
	}
	return app
}
