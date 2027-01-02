package publisher

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/relay"
)

// How a creator connects a computer of theirs, and cuts it off
// (docs/20-home-apps.md). The console shows a code. The computer uses it here, and
// not at the relay, so the relay can't put itself between the two. Then the
// creator confirms what they see, and only then is it a computer: see places.go.

const (
	computersPage = "/computers"

	codeMade          = "computer.code"
	computerConnected = "computer.connected"
	computerCutOff    = "computer.cutoff"
	computersSet      = "computer.max"
	computerDefault   = "computer.default" // the audit log's detail is the ID, or "cloud"

	codeLife      = 10 * time.Minute
	confirmWithin = time.Hour
	mostComputers = 10 // that an operator can allow someone
)

var maxCodes = atMost{30, 24 * time.Hour, codeMade, "codes for connecting a computer"}

// computerRE is also what an agent can say.
var computerRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,29}$`)

var (
	errCode       = &userError{status: http.StatusForbidden, text: "this code is wrong, used or too old. Make a new one in the console"}
	errNoComputer = &userError{status: http.StatusNotFound, text: "there is no such computer here. Maybe it was cut off already, or not confirmed within an hour"}
	errNoRoom     = refuse("you can't connect another computer. An operator decides how many you can have")
)

func (p *Publisher) throughRelay(id, identity string) http.RoundTripper {
	key, err := base64.StdEncoding.DecodeString(identity)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil
	}
	return p.relay.To(id, key)
}

// computerRoom is how many more computers someone can connect.
func computerRoom(ctx context.Context, q querier, user string) (room int, err error) {
	err = q.QueryRowContext(ctx, `SELECT max_computers - (SELECT count(*) FROM computers WHERE owner = users.id AND cut_off IS NULL) FROM users WHERE id = $1`, user).Scan(&room)
	return max(room, 0), err
}

// newCode makes one that works once. An older one that nobody used ends.
func (p *Publisher) newCode(ctx context.Context, u User) (code string, err error) {
	code = rand.Text()
	id, _, _ := newToken()
	return code, p.noted(ctx, u, "", inTx(ctx, p.db, func(tx *sql.Tx) error {
		if room, err := computerRoom(ctx, tx, u.ID); err != nil {
			return err
		} else if room == 0 {
			return errNoRoom
		}
		if err := maxCodes.allow(ctx, tx, u); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM computer_codes WHERE owner = $1 AND name IS NULL OR until < unixepoch()`, u.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO computer_codes (id, owner, code, until) VALUES ($1, $2, $3, $4)`, id, u.ID, hashed(code), time.Now().Add(codeLife).Unix()); err != nil {
			return err
		}
		return p.audit(ctx, tx, u, "", codeMade, "", "")
	}))
}

func hashed(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// joinComputer takes a computer that has a code, which is the only login here.
// Nothing uses that computer until its owner has confirmed it.
func (p *Publisher) joinComputer(rw http.ResponseWriter, r *http.Request) {
	id, err := p.useCode(r.Context(), rw, r)
	if err != nil {
		p.failText(rw, r, err)
		return
	}
	key, err := p.relay.PublicKey()
	if err != nil {
		p.failText(rw, r, err)
		return
	}
	writeJSON(rw, map[string]any{"id": id, "relay": p.cfg.RelayAddress, "publisher": []byte(key)})
}

func (p *Publisher) useCode(ctx context.Context, rw http.ResponseWriter, r *http.Request) (id string, err error) {
	var c struct {
		Code, Name, Key, System string
		Identity                []byte
	}
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 16<<10)).Decode(&c); err != nil {
		return "", refuse("this isn't what a computer sends")
	}
	if _, err := p.relay.PublicKey(); err != nil { // or the code would be used for nothing
		return "", err
	}
	if !computerRE.MatchString(c.Name) || c.Name == "cloud" {
		return "", refuse("the computer's name must have 1 to 30 lowercase letters, digits and hyphens, and can't be cloud")
	}
	if _, err := newSealer(c.Key); err != nil || len(c.Identity) != ed25519.PublicKeySize {
		return "", refuse("the computer's keys make no sense")
	}
	system := strings.TrimSpace(strings.ReplaceAll(clean(cut(c.System, 100)), "\n", " "))
	identity := base64.StdEncoding.EncodeToString(c.Identity)
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT id, owner FROM computer_codes WHERE code = $1 AND name IS NULL AND until > unixepoch()`, hashed(c.Code)).Scan(&id, &owner)
		if errors.Is(err, sql.ErrNoRows) {
			return errCode
		} else if err != nil {
			return err
		}
		var named, known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM computers WHERE owner = $1 AND name = $2 AND cut_off IS NULL)
				OR EXISTS (SELECT 1 FROM computer_codes WHERE owner = $1 AND name = $2 AND until > unixepoch()),
			EXISTS (SELECT 1 FROM computers WHERE identity = $3) OR EXISTS (SELECT 1 FROM computer_codes WHERE identity = $3)`, owner, c.Name, identity).Scan(&named, &known); err != nil {
			return err
		} else if named {
			return refuse("you already have a computer called %s, or one that waits to be confirmed. Choose another name, or look in the console", c.Name)
		} else if known {
			return refuse("these keys were used before. Each connection needs new ones")
		}
		_, err = tx.ExecContext(ctx, `UPDATE computer_codes SET name = $1, identity = $2, key = $3, system = $4, until = $5 WHERE id = $6`,
			c.Name, identity, c.Key, system, time.Now().Add(confirmWithin).Unix(), id)
		return err
	})
	return id, err
}

// waiting is a computer that isn't confirmed.
type waiting struct{ id, name, identity, system string }

func (p *Publisher) waitingComputers(ctx context.Context, u User) (all []waiting, err error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, name, identity, system FROM computer_codes WHERE owner = $1 AND name IS NOT NULL AND until > unixepoch() ORDER BY until`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var w waiting
		if err := rows.Scan(&w.id, &w.name, &w.identity, &w.system); err != nil {
			return nil, err
		}
		all = append(all, w)
	}
	return all, rows.Err()
}

// number is what the computer shows too: Number in internal/home/link.go.
func (w *waiting) number() string {
	identity, _ := base64.StdEncoding.DecodeString(w.identity)
	sum := sha256.Sum256(identity)
	n := binary.BigEndian.Uint32(sum[:4]) % 1e6
	return fmt.Sprintf("%03d %03d", n/1000, n%1000)
}

// confirmComputer makes it one that may run apps, and perhaps where new ones go.
func (p *Publisher) confirmComputer(ctx context.Context, u User, id string, asDefault bool) error {
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		if room, err := computerRoom(ctx, tx, u.ID); err != nil {
			return err
		} else if room == 0 {
			return errNoRoom
		}
		var name, identity, key string
		err := tx.QueryRowContext(ctx, `DELETE FROM computer_codes WHERE id = $1 AND owner = $2 AND name IS NOT NULL AND until > unixepoch() RETURNING name, identity, key`, id, u.ID).Scan(&name, &identity, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return errNoComputer
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO computers (id, owner, name, key, identity, added) VALUES ($1, $2, $3, $4, $5, unixepoch())`, id, u.ID, name, key, identity); err != nil {
			return err
		}
		if asDefault {
			if err := p.setDefaultIn(ctx, tx, u, id); err != nil {
				return err
			}
		}
		return p.audit(ctx, tx, u, "", computerConnected, id+" "+name, called(u.Name, u.ID)+" connected a computer, "+name)
	}); err != nil {
		return err
	}
	p.tellRelayNow(ctx)
	return nil
}

// declineComputer forgets one that waits.
func (p *Publisher) declineComputer(ctx context.Context, u User, id string) error {
	r, err := p.db.ExecContext(ctx, `DELETE FROM computer_codes WHERE id = $1 AND owner = $2 AND name IS NOT NULL`, id, u.ID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return errNoComputer
	}
	return nil
}

// cutOff ends a computer's connection for good, and with it the visits to its
// apps. owner is empty for an operator, who can do it to anyone's.
func (p *Publisher) cutOff(ctx context.Context, by User, owner, id string) error {
	if err := inTx(ctx, p.db, func(tx *sql.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `UPDATE computers SET cut_off = unixepoch() WHERE id = $1 AND $2 IN ('', owner) AND cut_off IS NULL RETURNING name`, id, owner).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return errNoComputer
		} else if err != nil {
			return err
		}
		return p.audit(ctx, tx, by, "", computerCutOff, id+" "+name, news(by, "cut off the computer %s", name))
	}); err != nil {
		return err
	}
	if err := p.tellRelay(ctx); err != nil {
		return &halfDone{text: "no order goes there any more, but the relay hasn't heard of it yet, so its apps may still get visits. This is tried again every 10 seconds", err: err}
	}
	return nil
}

// The relay.

// table is what the relay has to know.
func (p *Publisher) table(ctx context.Context) (relay.Table, error) {
	t := relay.Table{Computers: map[string]relay.Computer{}}
	rows, err := p.db.QueryContext(ctx, `SELECT id, identity, coalesce(apps.name, ''), coalesce(`+isStopped+`, false) FROM computers
		LEFT JOIN apps ON computer = id AND deleted IS NULL WHERE cut_off IS NULL AND identity IS NOT NULL`)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, identity, app string
		var stopped bool
		if err := rows.Scan(&id, &identity, &app, &stopped); err != nil {
			return t, err
		}
		c, ok := t.Computers[id]
		if !ok {
			key, err := base64.StdEncoding.DecodeString(identity)
			if err != nil {
				return t, fmt.Errorf("the identity of computer %s is none", id)
			}
			c = relay.Computer{Identity: key, Apps: map[string]bool{}}
			t.Computers[id] = c
		}
		if app != "" {
			c.Apps[app] = !stopped
		}
	}
	return t, rows.Err()
}

// tellRelay sends the whole table. One at a time, or an older one could arrive
// last, and let somebody in again who was cut off.
func (p *Publisher) tellRelay(ctx context.Context) error {
	if p.relay == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		unlock, err := p.tryLockIn(ctx, p.inner, "relay")
		if errors.Is(err, errLocked) && pause(ctx, 50*time.Millisecond) {
			continue
		} else if err != nil {
			return err
		}
		defer unlock()
		t, err := p.table(ctx)
		if err != nil {
			return err
		}
		return p.relay.Tell(ctx, t)
	}
}

// tellRelayNow is for a change that may also reach it with the next KeepRelay.
func (p *Publisher) tellRelayNow(ctx context.Context) {
	if err := p.tellRelay(ctx); err != nil {
		p.log.Warn("the relay doesn't know of a change yet", "err", err)
	}
}

// KeepRelay tells it every few seconds, as it forgets everything when it restarts.
func (p *Publisher) KeepRelay(ctx context.Context) {
	failed := false
	for p.relay != nil {
		err := p.tellRelay(ctx)
		if err != nil && !failed && ctx.Err() == nil {
			p.log.Warn("telling the relay which computers there are", "err", err)
		}
		failed = err != nil
		if !pause(ctx, p.relayEvery) {
			return
		}
	}
}

// The console.

// installHome puts the newest release of the home worker on a computer. What it runs is
// cmd/home-worker/install.sh in this repo.
const installHome = "curl -fsSL https://raw.githubusercontent.com/Tuhis/apps-platform/main/cmd/home-worker/install.sh | sudo sh"

func (p *Publisher) computerPages(handle func(pattern string, f func(rw http.ResponseWriter, r *http.Request, u User) error)) {
	handle("GET "+computersPage, p.showComputers)
	handle("POST "+computersPage+"/code", func(rw http.ResponseWriter, r *http.Request, u User) error {
		code, err := p.newCode(context.WithoutCancel(r.Context()), u)
		if err != nil {
			return err
		}
		f, err := p.frame(r.Context(), u, "Connect a computer", "agent")
		if err != nil {
			return err
		}
		// Shown this once, and nowhere kept.
		p.show(rw, http.StatusOK, &console.ComputerCode{Frame: f, Install: installHome, Command: "sudo apps-home connect " + p.cfg.PublicURL + " " + code})
		return nil
	})
	ask := func(page func(f console.Frame, r *http.Request, u User, id string) (console.Page, error), title string) func(rw http.ResponseWriter, r *http.Request, u User) error {
		return func(rw http.ResponseWriter, r *http.Request, u User) error {
			f, err := p.frame(r.Context(), u, title, "agent")
			if err != nil {
				return err
			}
			shown, err := page(f, r, u, r.PathValue("computer"))
			if err == nil {
				p.show(rw, http.StatusOK, shown)
			}
			return err
		}
	}
	act := func(f func(ctx context.Context, u User, r *http.Request) error) func(rw http.ResponseWriter, r *http.Request, u User) error {
		return func(rw http.ResponseWriter, r *http.Request, u User) error {
			r.Body = http.MaxBytesReader(rw, r.Body, maxActionForm)
			if err := r.ParseForm(); err != nil {
				return refuse("the form didn't arrive whole")
			}
			if err := f(context.WithoutCancel(r.Context()), u, r); err != nil {
				if half := (*halfDone)(nil); errors.As(err, &half) {
					return errors.Join(refuse("%s", half.text), err)
				}
				return err
			}
			http.Redirect(rw, r, computersPage, http.StatusSeeOther)
			return nil
		}
	}
	handle("GET "+computersPage+"/{computer}/confirm", ask(func(f console.Frame, r *http.Request, u User, id string) (console.Page, error) {
		all, err := p.waitingComputers(r.Context(), u)
		for _, w := range all {
			if w.id == id {
				return &console.ComputerConfirm{Frame: f, Computer: w.shown()}, nil
			}
		}
		if err == nil {
			err = errNoComputer
		}
		return nil, err
	}, "A new computer"))
	handle("POST "+computersPage+"/{computer}/confirm", act(func(ctx context.Context, u User, r *http.Request) error {
		return p.confirmComputer(ctx, u, r.PathValue("computer"), r.PostForm.Get("default") == "yes")
	}))
	handle("POST "+computersPage+"/{computer}/decline", act(func(ctx context.Context, u User, r *http.Request) error {
		return p.declineComputer(ctx, u, r.PathValue("computer"))
	}))
	handle("POST "+computersPage+"/default", act(func(ctx context.Context, u User, r *http.Request) error {
		// Empty is nobody's computer, or a form that lost its answer would mean the cloud.
		id := r.PostForm.Get("run")
		if id == "" {
			return refuse("choose where new apps run")
		} else if id == theCloud {
			id = ""
		}
		return p.setDefault(ctx, u, id)
	}))
	handle("GET "+computersPage+"/{computer}/cut-off", ask(func(f console.Frame, r *http.Request, u User, id string) (console.Page, error) {
		all, err := p.computers(r.Context(), "id = $1 AND owner = $2", id, u.ID)
		if err != nil {
			return nil, err
		} else if len(all) == 0 {
			return nil, errNoComputer
		}
		apps, err := p.placed(r.Context(), id)
		if err != nil {
			return nil, err
		}
		def, _, err := p.defaultOf(r.Context(), u, all)
		return &console.ComputerCutOff{Frame: f, ID: id, Name: all[0].name, Apps: len(apps), Default: def != nil}, err
	}, "Cut off a computer"))
	handle("POST "+computersPage+"/{computer}/cut-off", act(func(ctx context.Context, u User, r *http.Request) error {
		return p.cutOff(ctx, u, u.ID, r.PathValue("computer"))
	}))
}

func (w *waiting) shown() console.NewComputer {
	return console.NewComputer{ID: w.id, Name: w.name, Number: w.number(), System: w.system}
}

func (p *Publisher) showComputers(rw http.ResponseWriter, r *http.Request, u User) error {
	ctx := r.Context()
	page := &console.Computers{}
	var err error
	if page.Room, err = computerRoom(ctx, p.db, u.ID); err != nil {
		return err
	}
	new, err := p.waitingComputers(ctx, u)
	if err != nil {
		return err
	}
	for _, w := range new {
		page.New = append(page.New, w.shown())
	}
	all, err := p.computers(ctx, "owner = $1", u.ID)
	if err != nil {
		return err
	}
	slices.SortFunc(all, func(a, b *computer) int { return strings.Compare(a.name, b.name) })
	def, lost, err := p.defaultOf(ctx, u, all)
	if err != nil {
		return err
	}
	page.Lost = lost
	page.Places = []console.ComputerPlace{{Value: theCloud, Name: "The cloud", Chosen: def == nil}}
	var ids []string
	for _, c := range all {
		ids = append(ids, c.id)
		page.Places = append(page.Places, console.ComputerPlace{Value: c.id, Name: c.name, Chosen: c == def})
	}
	homes, err := p.homes(ctx, ids)
	if err != nil {
		return err
	}
	for _, c := range all {
		h := homes[c.id]
		if h == nil || h.home.cutOff { // just now
			continue
		}
		apps, err := p.placed(ctx, c.id)
		if err != nil {
			return err
		}
		page.Computers = append(page.Computers, h.shown(slices.Sorted(maps.Keys(apps))))
	}
	if page.Frame, err = p.frame(ctx, u, "Your computers", "agent"); err != nil {
		return err
	}
	p.show(rw, http.StatusOK, page)
	return nil
}

// shown is a computer as its owner sees it.
func (h *homeState) shown(apps []string) console.Computer {
	c := h.home
	shown := console.Computer{ID: c.id, Name: c.name, Here: h.err == nil, Seen: c.seen, Version: c.said.Version, Heard: c.said.Version != "", Open: c.said.Open, Waiting: c.said.Waiting}
	if c.said.Problem != "" {
		shown.Problem = console.Words{From: "The computer says", Text: c.said.Problem}
	}
	if c.said.Failed != "" {
		shown.Failed = console.Words{From: "The computer says", Text: c.said.Failed}
	}
	if each := c.said.Each; each.MemoryMB > 0 && each.MilliCPU > 0 && each.DataMB > 0 {
		shown.Limits = fmt.Sprintf("%d MB of memory, %s and %d MB of data for each app", each.MemoryMB, cores(each.MilliCPU), each.DataMB)
		if c.said.MemoryMB > 0 {
			shown.Limits += fmt.Sprintf(", and %d MB of memory for all together", c.said.MemoryMB)
		}
	}
	for _, app := range apps {
		shown.Apps = append(shown.Apps, console.ComputerApp{Name: app, Opened: c.said.Opened[app]})
	}
	return shown
}

// computersRow is the way to that page, for whoever has a computer or may have one.
func (p *Publisher) computersRow(ctx context.Context, u User) (*console.ComputersRow, error) {
	if p.relay == nil {
		return nil, nil
	}
	room, err := computerRoom(ctx, p.db, u.ID)
	if err != nil {
		return nil, err
	}
	all, err := p.computers(ctx, "owner = $1", u.ID)
	if err != nil || room == 0 && len(all) == 0 {
		return nil, err
	}
	row := &console.ComputersRow{Text: "Run your apps on a computer of your own"}
	if len(all) > 0 {
		row.Text = numbered(len(all), "computer", "computers") + " connected to your account"
	}
	return row, nil
}

// The operator's commands.

func (p *Publisher) adminComputers(ctx context.Context, rw http.ResponseWriter, _ *http.Request) error {
	rows, err := p.db.QueryContext(ctx, `SELECT users.name, users.id, max_computers, coalesce(c.id, '-'), coalesce(c.name, '-'), coalesce(c.seen, 0), (SELECT count(*) FROM apps WHERE computer = c.id AND deleted IS NULL)
		FROM users LEFT JOIN computers c ON c.owner = users.id AND cut_off IS NULL WHERE max_computers > 0 OR c.id IS NOT NULL ORDER BY users.name, users.id, c.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	w := tabwriter.NewWriter(rw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "OWNER\tID\tMAY HAVE\tCOMPUTER\tNAME\tLAST THERE\tAPPS")
	for rows.Next() {
		var owner, id, computer, name string
		var most, apps int
		var seen int64
		if err := rows.Scan(&owner, &id, &most, &computer, &name, &seen, &apps); err != nil {
			return err
		}
		last := "never"
		if seen > 0 {
			last = time.Unix(seen, 0).UTC().Format(timeFormat)
		}
		if computer == "-" {
			last = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%d\n", owner, id, most, computer, name, last, apps)
	}
	w.Flush()
	return rows.Err()
}

func (p *Publisher) adminSetComputers(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		return fmt.Errorf("say how many computers they may connect, from 0 to %d", mostComputers)
	}
	user, name, err := p.findPerson(ctx, r.PathValue("user"), nil)
	if err != nil {
		return err
	}
	before, err := p.setComputers(ctx, operator, user, name, n)
	if err == nil {
		fmt.Fprintf(rw, "%s may connect %d, was %d. Those that are connected stay\n", called(name, user), n, before)
	}
	return err
}

// setComputers says how many computers a creator may connect.
func (p *Publisher) setComputers(ctx context.Context, by User, user, name string, n int) (before int, err error) {
	if n < 0 || n > mostComputers {
		return 0, refuse("a creator can connect 0 to %d computers", mostComputers)
	}
	unlock, err := p.roleLock(ctx) // who loses the role loses this
	if err != nil {
		return 0, err
	}
	defer unlock()
	if n > 0 {
		now, err := p.standing(ctx)
		if err != nil {
			return 0, err
		} else if now.Roles[user] != access.Creator {
			return 0, refuse("only a creator can connect computers")
		}
	}
	err = inTx(ctx, p.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT max_computers FROM users WHERE id = $1`, user).Scan(&before)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse("they haven't been here yet. They can connect computers after their first visit")
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET max_computers = $1 WHERE id = $2`, n, user); err != nil {
			return err
		}
		return p.audit(ctx, tx, by, "", computersSet, fmt.Sprintf("%s %d", user, n),
			news(by, "let %s connect %d of their own computers, was %d", called(name, user), n, before))
	})
	return before, err
}

// The same on the operator's pages.

func (p *Publisher) askComputers(ctx context.Context, r *http.Request) (*console.OperatorChange, error) {
	page, err := p.asksAboutPerson(ctx, r)
	if err != nil {
		return nil, err
	}
	who := page.Who
	if who.Name == "" || who.Role != roleTexts[access.Creator] {
		return nil, refuse("only a creator who has been here can connect computers")
	}
	card, err := p.computersCard(ctx, who)
	if err != nil {
		return nil, err
	}
	value := strconv.Itoa(max(card.May, 1)) // who gets here wants to allow it
	if r.PostForm.Has("computers") {
		value = r.PostForm.Get("computers")
	}
	now := fmt.Sprintf("Now %d", card.May)
	if n := len(card.Connected); n > 0 {
		now += ", and " + numbered(n, "is", "are") + " connected"
	}
	page.Heading = []console.Phrase{phrase("How many computers may"), {Name: who.Shown(), Text: " connect?"}}
	page.Lines = [][]console.Phrase{{phrase("Their apps can run on a computer of their own then, with an address here.")}}
	page.Fields = []console.OperatorField{{Name: "computers", Label: fmt.Sprintf("Computers, 0 to %d", mostComputers), Now: now, Value: value}}
	page.Button = []console.Phrase{phrase("Save")}
	page.Facts = append(page.Facts, fact(phrase("What is connected stays, also with a smaller number.")),
		fact(phrase("They aren’t told, so tell them. They find it under Your agent.")), notified)
	return page, nil
}

// saveComputers is the form of askComputers.
func (p *Publisher) saveComputers(ctx context.Context, r *http.Request, u User) (string, error) {
	id, name, err := p.operatorsPerson(ctx, r.PathValue("id"))
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("computers")))
	if err != nil || n < 0 || n > mostComputers {
		return "", retry(fmt.Sprintf("Enter a whole number from 0 to %d.", mostComputers))
	}
	_, err = p.setComputers(ctx, u, id, name, n)
	return operatorPerson(id), err
}

// computersCard is for a person's page.
func (p *Publisher) computersCard(ctx context.Context, who *console.OperatorWho) (*console.OperatorComputers, error) {
	card := &console.OperatorComputers{Change: who.Role == roleTexts[access.Creator]}
	if err := p.db.QueryRowContext(ctx, `SELECT max_computers FROM users WHERE id = $1`, who.ID).Scan(&card.May); err != nil {
		return nil, err
	}
	all, err := p.computers(ctx, "owner = $1", who.ID)
	for _, c := range all {
		card.Connected = append(card.Connected, c.name)
	}
	return card, err
}

func (p *Publisher) adminCutOff(ctx context.Context, rw http.ResponseWriter, r *http.Request) error {
	err := p.cutOff(ctx, operator, "", r.PathValue("computer"))
	if err == nil {
		fmt.Fprintln(rw, "done")
	}
	return err
}
