package homeworker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Tuhis/apps-platform/internal/files"
	"github.com/Tuhis/apps-platform/internal/home"
	"github.com/Tuhis/apps-platform/internal/sealed"
)

// Member is this computer as a part of the platform: who it is, and its connection. What
// its owner types at the command line comes here through a socket that only root
// can open.
type Member struct {
	w *Worker

	change sync.Mutex // one command at a time
	mu     sync.Mutex // guards what follows
	link   map[string]error
	end    func() // the connection's
}

func NewMember(w *Worker) *Member { return &Member{w: w, link: map[string]error{}} }

var errNotYet = errors.New("connecting")

// identity makes the key that proves who this computer is, if there is none yet.
func (h *Member) identity() (ed25519.PrivateKey, error) {
	file := h.w.path("identity")
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return nil, err
		}
		return key, files.WriteFile(file, key.Seed(), 0o600)
	}
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is damaged", file)
	}
	return ed25519.NewKeyFromSeed(b), nil
}

// secretsKey is the public half of the one that apps' secrets are sealed for.
func (h *Member) secretsKey() (string, error) {
	dir := h.w.path("keys")
	keys, err := sealed.Keys(dir)
	if err != nil {
		return "", err
	}
	for _, key := range keys {
		return base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
	}
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		return "", err
	}
	b, err := key.Bytes()
	if err != nil {
		return "", err
	}
	public := key.PublicKey().Bytes()
	err = errors.Join(os.MkdirAll(dir, 0o700), files.WriteFile(filepath.Join(dir, sealed.KeyID(public)), []byte(base64.StdEncoding.EncodeToString(b)+"\n"), 0o600))
	return base64.StdEncoding.EncodeToString(public), err
}

func (h *Member) joined() (*home.Joined, error) {
	j := &home.Joined{}
	if err := files.ReadJSON(h.w.path("joined.json"), j); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return j, nil
}

// Open keeps the connection, if this computer has been connected.
func (h *Member) Open(ctx context.Context) error {
	j, err := h.joined()
	if err != nil || j == nil {
		return err
	}
	key, err := h.identity()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	h.mu.Lock()
	h.link = map[string]error{"orders": errNotYet, "visits": errNotYet}
	h.end = func() { cancel(); <-done }
	h.mu.Unlock()
	l := &home.Link{Joined: *j, Identity: key, Orders: h.w.Orders(), Visits: h.w.Visits(), Log: h.w.log, State: func(kind string, err error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.link[kind] = err
	}}
	go func() {
		defer close(done)
		if err := l.Run(ctx); ctx.Err() == nil {
			h.w.log.Error("the connection to the platform", "err", err)
		}
	}()
	return nil
}

func (h *Member) close() {
	h.mu.Lock()
	end := h.end
	h.end, h.link = nil, map[string]error{}
	h.mu.Unlock()
	if end != nil {
		end()
	}
}

// Control answers the command line. What it prints comes as it is printed. If it
// went wrong, a zero byte follows, and then why.
func (h *Member) Control(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	handle := func(name string, f func(ctx context.Context, say func(string), args map[string]string) error) {
		mux.HandleFunc("POST /"+name, func(rw http.ResponseWriter, r *http.Request) {
			var args map[string]string
			if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&args); err != nil {
				http.Error(rw, "bad arguments", http.StatusBadRequest)
				return
			}
			rc := http.NewResponseController(rw)
			h.change.Lock()
			defer h.change.Unlock()
			err := f(r.Context(), func(line string) { fmt.Fprintln(rw, line); rc.Flush() }, args)
			answer(rw, err)
		})
	}
	handle("connect", func(r context.Context, say func(string), args map[string]string) error {
		return h.connect(ctx, r, say, args)
	})
	handle("disconnect", func(r context.Context, say func(string), _ map[string]string) error {
		return h.disconnect(context.WithoutCancel(r), say)
	})
	handle("reload", func(r context.Context, say func(string), _ map[string]string) error {
		if err := h.w.Reload(context.WithoutCancel(r)); err != nil {
			return err
		}
		say("The file holds now.")
		return nil
	})
	handle("cache-clear", func(r context.Context, say func(string), _ map[string]string) error {
		if err := h.w.ClearCache(context.WithoutCancel(r)); err != nil {
			return err
		}
		say("The cache is empty. The next build of each app takes longer.")
		return nil
	})
	handle("check", func(r context.Context, say func(string), _ map[string]string) error { return h.check(r, say) })
	// It has nothing to wait for.
	mux.HandleFunc("POST /status", func(rw http.ResponseWriter, r *http.Request) { h.status(rw) })
	mux.HandleFunc("POST /about", func(rw http.ResponseWriter, r *http.Request) { json.NewEncoder(rw).Encode(h.about()) })
	return mux
}

func answer(rw http.ResponseWriter, err error) {
	if err != nil {
		io.WriteString(rw, "\x00"+err.Error())
	}
}

func (h *Member) check(ctx context.Context, say func(string)) error {
	if err := h.w.checkComputer(ctx); err != nil {
		return err
	}
	say("Docker can hold apps to their limits, and the firewall rule is there.")
	return h.w.tryBuild(ctx, say)
}

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

func (h *Member) connect(life, ctx context.Context, say func(string), args map[string]string) error {
	if j, err := h.joined(); err != nil {
		return err
	} else if j != nil {
		return errors.New("this computer is connected already, or was: run `apps-home disconnect` first, which removes its apps")
	}
	if args["name"] == "" {
		args["name"], _ = os.Hostname()
		args["name"], _, _ = strings.Cut(strings.ToLower(args["name"]), ".")
	}
	if !nameRE.MatchString(args["name"]) {
		return fmt.Errorf("%.80q can't be the computer's name: choose one of small letters, digits and - with --name", args["name"])
	}
	if err := h.check(ctx, say); err != nil {
		return err
	}
	// The console may have taken the keys of an earlier try, although its answer didn't
	// arrive, and takes none twice. No app has used them.
	if err := h.forgetKeys(); err != nil {
		return err
	}
	key, err := h.identity()
	if err != nil {
		return err
	}
	secrets, err := h.secretsKey()
	if err != nil {
		return err
	}
	i, err := h.w.info(ctx)
	if err != nil {
		return err
	}
	public := key.Public().(ed25519.PublicKey)
	j, err := home.Join(ctx, args["console"], args["code"], home.About{Name: args["name"], Identity: public, Key: secrets, System: fmt.Sprintf("%.80s, %s", i.OperatingSystem, i.Architecture)})
	if err != nil {
		return err
	}
	if err := files.WriteJSON(h.w.path("joined.json"), j); err != nil {
		return err
	}
	if err := h.Open(life); err != nil {
		return err
	}
	say(fmt.Sprintf("Now confirm this computer in the console. It must show the same number:\n\n    %s\n", home.Number(public)))
	return nil
}

// disconnect forgets who this computer was, as a key that was connected once is never
// taken again.
func (h *Member) disconnect(ctx context.Context, say func(string)) error {
	h.close()
	for _, a := range h.w.all() {
		if err := h.w.Delete(ctx, a.Name); err != nil && !errors.Is(err, errNoApp) {
			return fmt.Errorf("removing %s: %w", a.Name, err)
		}
		say("Removed " + a.Name + ". Its data is kept for two weeks, in " + h.w.path("trash"))
	}
	h.w.endBuild(ctx, errors.New("this computer was disconnected"))
	err := errors.Join(os.RemoveAll(h.w.path("joined.json")), h.forgetKeys())
	if err == nil {
		say("This computer isn't connected any more. Remove it in the console too.")
	}
	return err
}

func (h *Member) forgetKeys() error {
	return errors.Join(os.RemoveAll(h.w.path("identity")), os.RemoveAll(h.w.path("keys")))
}

// About is what an update asks of the home worker that runs, and of the one after it. The
// two are of different versions, so what is here must keep its meaning.
type About struct {
	Version   string `json:"version"`
	Connected bool   `json:"connected"` // to the platform, for orders and visits
	Busy      bool   `json:"busy"`      // it builds or starts an app
}

func (h *Member) about() *About {
	a := &About{Version: h.w.set.Version, Busy: h.w.busy()}
	h.mu.Lock()
	defer h.mu.Unlock()
	a.Connected = len(h.link) > 0
	for _, err := range h.link {
		a.Connected = a.Connected && err == nil
	}
	return a
}

func (h *Member) status(out io.Writer) {
	w := h.w
	j, err := h.joined()
	switch {
	case err != nil:
		fmt.Fprintln(out, "Connection: ", err)
	case j == nil:
		fmt.Fprintln(out, "Connection: none. The console shows the command to connect this computer")
	default:
		h.mu.Lock()
		for _, kind := range []string{"orders", "visits"} {
			state := "connected"
			if err, open := h.link[kind]; !open {
				state = "closed. Run `apps-home disconnect` again"
			} else if err != nil {
				state = err.Error()
			}
			fmt.Fprintf(out, "Connection for %s: %s\n", kind, state)
		}
		h.mu.Unlock()
		if key, err := h.identity(); err == nil {
			fmt.Fprintln(out, "Number:", home.Number(key.Public().(ed25519.PublicKey)))
		}
	}
	s := w.state()
	c := w.owners()
	memory, processors := w.limits(c)
	w.mu.Lock()
	cache := max(0, w.cache)
	w.mu.Unlock()
	firewall := "apps reach only the internet"
	if s.Problem != "" {
		firewall = "no app runs: " + s.Problem
	} else if !s.Firewall {
		firewall = "turned off for apps in " + w.set.File
	}
	fmt.Fprintf(out, "Version: %s\nFirewall: %s\nFor all apps together: %d MB of memory, %.3g processors, %s of disk\nCache of builds: %s of %s\n",
		s.Version, firewall, memory>>20, processors, gigabytes(w.diskLimit()), gigabytes(cache), gigabytes(w.cacheLimit()))
	updates := "by itself"
	if !c.Updates {
		updates = "turned off in " + w.set.File + ". `apps-home update` installs one"
	}
	if s.Update != nil && s.Update.Waiting != "" {
		updates += ". " + s.Update.Waiting + " is waiting"
	}
	if s.Update != nil && s.Update.Problem != "" {
		updates += ". The last one failed: " + s.Update.Problem
	}
	fmt.Fprintln(out, "Updates:", updates)
	for _, a := range s.Apps {
		open := ""
		if a.Exceptions > 0 {
			open = fmt.Sprintf(", %d exceptions in the firewall", a.Exceptions)
		}
		fmt.Fprintf(out, "App %s: %s, version %d%s\n", a.Name, a.State, a.Current, open)
	}
}

// Serve listens for the command line until ctx ends.
func (h *Member) Serve(ctx context.Context, socket string) error {
	if err := errors.Join(os.MkdirAll(filepath.Dir(socket), 0o700), os.RemoveAll(socket)); err != nil {
		return err
	}
	in, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		return err
	}
	s := &http.Server{Handler: h.Control(ctx), ReadHeaderTimeout: 10 * time.Second}
	defer context.AfterFunc(ctx, func() { s.Close() })()
	if err := s.Serve(in); ctx.Err() == nil {
		return err
	}
	return nil
}

// Command sends one to the home worker that runs, and prints what it says.
func Command(ctx context.Context, socket, name string, args map[string]string, out io.Writer) error {
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	if args == nil {
		args = map[string]string{}
	}
	in, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://home/"+name, bytes.NewReader(in))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if errors.Is(err, os.ErrPermission) {
		return errors.New("only root can do this: use sudo")
	} else if err != nil {
		return fmt.Errorf("the home worker isn't running. `systemctl status apps-home` says more (%w)", err)
	}
	defer res.Body.Close()
	said := &answered{out: out}
	if _, err := io.Copy(said, res.Body); err != nil {
		return fmt.Errorf("the home worker ended meanwhile: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return errors.New("the home worker didn't understand: is it another version?")
	}
	if said.failed {
		return errors.New(said.why.String())
	}
	return nil
}

// answered passes on what a command prints, and keeps why it failed.
type answered struct {
	out    io.Writer
	failed bool
	why    strings.Builder
}

func (a *answered) Write(p []byte) (int, error) {
	n := len(p)
	if !a.failed {
		var printed []byte
		printed, p, a.failed = bytes.Cut(p, []byte{0})
		if _, err := a.out.Write(printed); err != nil {
			return 0, err
		}
	}
	a.why.Write(p)
	return n, nil
}
