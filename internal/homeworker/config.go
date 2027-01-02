package homeworker

import (
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// Config is what the computer's owner decides, in a file there. No order changes
// it, and no order can ask for more.
type Config struct {
	// For all apps and builds together. 0 is a default: see limits.
	MemoryMB   int64
	Processors float64
	DiskMB     int64

	// For one app.
	AppMemoryMB int64
	AppDataMB   int64

	Firewall bool // false: apps reach all that the computer does. Builds never do
	Allow    []Allow

	Updates bool // false: a newer version of this program is only told of
}

// Allow lets one app reach one port of one device.
type Allow struct {
	App string
	To  netip.AddrPort
}

// Example is the file as it is installed.
const Example = `# What apps on this computer may use and reach. After a change: apps-home reload
# Only what is in this file counts. Neither the platform nor an agent can change it.

[limits]
memory_mb = 0        # for all apps and builds together. 0: half of the computer's
processors = 0       # the same. 0: all but one
disk_gb = 0          # apps, their data and the builds' cache. 0: a quarter of the disk
app_memory_mb = 512  # for one app
app_data_mb = 1024   # for the data of one app

[updates]
enabled = true       # false: install them yourself, with: apps-home update

[firewall]
enabled = true       # false: apps reach all that this computer does, such as your home network

# To let one app reach one device, take the # away:
# [[firewall.allow]]
# app = "print-queue"
# to = "192.0.2.10:631"
`

var appRE = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`) // as the publisher's

// ReadConfig reads the file. Without one, the defaults hold.
func ReadConfig(path string) (*Config, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return ParseConfig("")
	} else if err != nil {
		return nil, err
	}
	// Who can write it decides what apps reach.
	if s, ok := info.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Geteuid() || info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("%s must belong to root, and nobody else may write it", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := ParseConfig(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s, %w", path, err)
	}
	return c, nil
}

// ParseConfig reads the little of TOML that the file needs: tables, and keys with a
// number, a yes or no, or a text in double quotes. Anything else is a mistake, as
// is a name that it doesn't know: a line that does nothing could look as if it did.
func ParseConfig(text string) (*Config, error) {
	c := &Config{AppMemoryMB: 512, AppDataMB: 1024, Firewall: true, Updates: true}
	var diskGB int64
	table, seen := "", map[string]bool{}
	type missing struct{ app, to bool }
	var allow []missing
	for i, line := range strings.Split(text, "\n") {
		wrong := func(format string, args ...any) error {
			return fmt.Errorf("line %d: "+format, append([]any{i + 1}, args...)...)
		}
		line = strings.TrimSpace(withoutComment(line))
		switch {
		case line == "":
			continue
		case line == "[[firewall.allow]]":
			table = line
			c.Allow, allow = append(c.Allow, Allow{}), append(allow, missing{true, true})
			seen[table+"app"], seen[table+"to"] = false, false
			continue
		case line == "[limits]" || line == "[firewall]" || line == "[updates]":
			if seen[line] {
				return nil, wrong("%s is there twice", line)
			}
			table, seen[line] = line, true
			continue
		case strings.HasPrefix(line, "["):
			return nil, wrong("there is no %.80s here", line)
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || value == "" {
			return nil, wrong("this should be: name = value")
		}
		if seen[table+key] {
			return nil, wrong("%.80s is there twice", key)
		}
		seen[table+key] = true
		whole := func(to *int64, least, most int64) error {
			n, err := strconv.ParseInt(strings.ReplaceAll(value, "_", ""), 10, 64)
			if err != nil || n != 0 && n < least || n < 0 || n > most || n == 0 && least == 1 {
				return wrong("%s must be a whole number from %d to %d", key, least, most)
			}
			*to = n
			return nil
		}
		var err error
		switch table + key {
		case "[limits]memory_mb":
			err = whole(&c.MemoryMB, 128, 1<<24)
		case "[limits]disk_gb":
			err = whole(&diskGB, 2, 1<<20)
			c.DiskMB = diskGB << 10
		case "[limits]app_memory_mb":
			if err = whole(&c.AppMemoryMB, 64, 1<<24); err == nil && c.AppMemoryMB == 0 {
				err = wrong("app_memory_mb can't be 0")
			}
		case "[limits]app_data_mb":
			err = whole(&c.AppDataMB, 1, 1<<24)
		case "[limits]processors":
			n, bad := strconv.ParseFloat(value, 64)
			if bad != nil || !(n >= 0 && n <= 1024) || n > 0 && n < 0.1 {
				err = wrong("processors must be a number, such as 2 or 1.5")
			}
			c.Processors = n
		case "[firewall]enabled", "[updates]enabled":
			if value != "true" && value != "false" {
				err = wrong("enabled must be true or false")
			}
			if table == "[updates]" {
				c.Updates = value == "true"
			} else {
				c.Firewall = value == "true"
			}
		case "[[firewall.allow]]app", "[[firewall.allow]]to":
			s, bad := strconv.Unquote(value)
			if bad != nil || value[0] != '"' {
				return nil, wrong("%s needs double quotes around its value", key)
			}
			now, rest := &c.Allow[len(c.Allow)-1], &allow[len(allow)-1]
			if key == "app" {
				if now.App, rest.app = s, false; !appRE.MatchString(s) {
					err = wrong("%.80q isn't the name of an app", s)
				}
				break
			}
			rest.to = false
			if now.To, bad = netip.ParseAddrPort(s); bad != nil || !now.To.Addr().Is4() || now.To.Port() == 0 || now.To.Addr().IsUnspecified() {
				err = wrong("%.80q isn't an IPv4 address with a port, such as 192.0.2.10:631", s)
			}
		default:
			err = wrong("there is no setting %.80q here", key)
		}
		if err != nil {
			return nil, err
		}
	}
	for i, a := range allow {
		if a.app || a.to {
			return nil, fmt.Errorf("[[firewall.allow]] number %d needs both app and to", i+1)
		}
	}
	return c, nil
}

// withoutComment cuts at the first # that isn't in quotes.
func withoutComment(line string) string {
	quoted := false
	for i := 0; i < len(line); i++ {
		switch {
		case quoted && line[i] == '\\':
			i++
		case line[i] == '"':
			quoted = !quoted
		case line[i] == '#' && !quoted:
			return line[:i]
		}
	}
	return line
}
