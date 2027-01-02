package homeworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
)

// The rule is a table of our own in nftables (docs/20-home-apps.md, D6). Its hooks
// come before Docker's and a firewall that the computer's owner has, and a drop there is
// final. It looks only at our own bridges, whose names begin with "apph-", so it
// changes nothing for what else runs on the computer.

const (
	tableName   = "apps_home"
	buildBridge = "apph-build" // not hex, so no app's
)

// bridge is the interface of an app's network. Names of interfaces are short.
func bridge(app string) string {
	sum := sha256.Sum256([]byte(app))
	return "apph-" + hex.EncodeToString(sum[:5])
}

// rule is the table's text. What apps and builds may reach is as in the VM
// (nixos/modules/firewall.nix), unless the computer's owner opened it.
func rule(c *Config, allow []Allow) string {
	var exceptions strings.Builder
	for _, a := range allow {
		// As the app asked for it: if it is a port that Docker publishes on this
		// computer, Docker has changed the address by now.
		fmt.Fprintf(&exceptions, "    iifname %q meta l4proto tcp ct original ip daddr %s ct original proto-dst %d accept\n", bridge(a.App), a.To.Addr(), a.To.Port())
	}
	rest, here := "goto internet", "drop"
	if !c.Firewall {
		rest, here = "accept", "accept"
	}
	return `table inet ` + tableName + ` {
  set private {
    type ipv4_addr
    flags interval
    elements = { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.0.0.0/24, 192.168.0.0/16, 198.18.0.0/15, 224.0.0.0/3 }
  }
  chain internet {
    ip daddr { 1.1.1.1, 9.9.9.9 } udp dport 53 accept
    ip daddr { 1.1.1.1, 9.9.9.9 } tcp dport 53 accept
    ip daddr @private drop
    meta nfproto ipv6 drop
    tcp dport { 80, 443 } accept
    udp dport 443 accept
    drop
  }
  chain forward {
    type filter hook forward priority filter - 10; policy accept;
    iifname "apph-*" oifname "apph-*" drop
    iifname "apph-*" ct state established,related accept
    oifname "apph-*" ct state established,related accept
    oifname "apph-*" drop
    iifname "` + buildBridge + `" goto internet
` + exceptions.String() + `    iifname "apph-*" ` + rest + `
  }
  chain input {
    type filter hook input priority filter - 10; policy accept;
    iifname "apph-*" ct state established,related accept
    iifname "` + buildBridge + `" drop
` + exceptions.String() + `    iifname "apph-*" ` + here + `
  }
  chain output {
    type filter hook output priority filter - 10; policy accept;
    oifname "apph-*" ct state established,related accept
    oifname "apph-*" meta skuid != 0 drop
  }
  chain mss {
    type filter hook forward priority mangle; policy accept;
    iifname "apph-*" tcp flags syn tcp option maxseg size set rt mtu
  }
}
`
}

// fence keeps the rule in place.
type fence struct {
	mu   sync.Mutex
	file string // outlives this program, so that it notices what happened meanwhile
	last loaded
	// How long one look may take.
	within time.Duration
	run    func(ctx context.Context, stdin string, args ...string) (string, error)
}

// loaded is a rule, and how nft shows it.
type loaded struct{ Text, Shown string }

func nft(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "nft", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("nft: %w: %.1000s", err, bytes.TrimSpace(problem.Bytes()))
	}
	return out.String(), nil
}

// keep sees that the rule holds which should says, asked when it is this one's turn. If
// it didn't hold for a while, apps may have opened connections that it wouldn't have let
// through. Then away is called, once it holds again or can't be made to. A process that
// ends before that leaves a file without a rule, by which the next one knows.
func (f *fence) keep(ctx context.Context, should func() string, away func()) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Whoever stops waiting hasn't removed the rule.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.within)
	defer cancel()
	text, gone := should(), false
	if f.last.Text == "" {
		err := files.ReadJSON(f.file, &f.last)
		// From another version of this program, or the owner's file was changed
		// meanwhile, or see above.
		gone = err == nil && f.last.Text != text || err != nil && !errors.Is(err, os.ErrNotExist)
	}
	if f.last.Text != "" {
		now, err := f.run(ctx, "", "list", "table", "inet", tableName)
		there := err == nil && now == f.last.Shown
		if there && f.last.Text == text {
			return nil
		}
		gone = gone || !there
	}
	f.last = loaded{}
	if gone {
		if err := files.WriteJSON(f.file, f.last); err != nil {
			away() // now, while there is a chance to note it
		}
	}
	// In one step, so that there is no moment without one.
	if _, err := f.run(ctx, "table inet "+tableName+"\ndelete table inet "+tableName+"\n"+text, "-f", "-"); err != nil {
		return fmt.Errorf("the firewall rule can't be loaded: %w", err)
	}
	shown, err := f.run(ctx, "", "list", "table", "inet", tableName)
	if err != nil {
		return fmt.Errorf("the firewall rule can't be read: %w", err)
	}
	if !strings.Contains(shown, "apph-") {
		return errors.New("the firewall rule isn't there after it was loaded")
	}
	if gone {
		away()
	}
	f.last = loaded{text, shown}
	return files.WriteJSON(f.file, f.last)
}

// lost says whether an app that had before may now reach less. Then what it has
// open must end, as the rule looks only at new connections.
func lost(app string, before, now *Config, allowBefore, allowNow []Allow) bool {
	if !before.Firewall && now.Firewall {
		return true
	}
	for _, a := range allowBefore {
		if a.App == app && !slices.Contains(allowNow, a) {
			return true
		}
	}
	return false
}
