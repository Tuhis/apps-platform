// Package access asks OpenFGA who may do what, and keeps people's roles there.
// The model is model.json: docs/01-roles.md and docs/02-app-access.md have it in
// OpenFGA's own language.
package access

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed model.json
var model []byte

// Question is what one can ask about a person: never what their role is. For
// whether they can open one app, see MayOpen.
type Question string

const (
	Publish  Question = "can_publish"
	OpenApps Question = "can_open_apps"
	Operate  Question = "can_operate"
)

type Role string

const (
	None    Role = "none"
	Viewer  Role = "viewer"
	Creator Role = "creator"
)

// operator is no role: who has it also is a creator or a viewer, or neither.
const operator = "operator"

const platform = "platform:apps"

// UserID is what a login's stable ID may look like. It keeps out what means
// something to OpenFGA, such as the * in user:*.
var UserID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

type Config struct {
	URL     string
	KeyFile string // read for each request, so that a new key needs no restart
	Store   string // its name, "apps" if empty
}

const (
	limit    = 2 * time.Second        // for an answer, retry included
	perTry   = 900 * time.Millisecond // so that a server that just died costs one try
	toWrite  = 5 * time.Second        // for one try of a change: see change
	written  = 8 * time.Second        // for a change, retry included
	lookEach = time.Second            // for the store and the model, until they are there
	tryEach  = 15 * time.Second       // whether OpenFGA answers
)

// Client is safe for concurrent use.
type Client struct {
	cfg    Config
	log    *slog.Logger
	http   *http.Client
	at     atomic.Pointer[place]
	ready  atomic.Bool
	up     atomic.Bool // as of the last question
	warned atomic.Int64

	allowed, refused, failed atomic.Int64
}

// place is where this program's model is.
type place struct{ store, model string }

func New(cfg Config, log *slog.Logger) *Client {
	if cfg.Store == "" {
		cfg.Store = "apps"
	}
	// A server that isn't there costs a change no more than a question.
	dial := (&net.Dialer{Timeout: perTry}).DialContext
	return &Client{cfg: cfg, log: log, http: &http.Client{
		Transport:     &http.Transport{DialContext: dial, MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Run looks for the model until it is there, and then sees now and then whether
// OpenFGA still answers, for the metrics. Without Run, May looks by itself.
func (c *Client) Run(ctx context.Context) {
	for {
		_, err := c.find(ctx)
		if err == nil {
			_, err = c.ask(ctx, "nobody", Publish)
		}
		c.note(ctx, err)
		wait := tryEach
		if c.at.Load() == nil {
			wait = lookEach
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Ready says whether the model has been found. It stays true: a copy that isn't
// ready can't tell anyone why it refuses them.
func (c *Client) Ready() bool { return c.ready.Load() }

// May asks whether someone may do something. With an error there was no answer,
// and the caller must refuse.
func (c *Client) May(ctx context.Context, user string, q Question) (bool, error) {
	if !UserID.MatchString(user) { // OpenFGA has nothing to do with that
		c.failed.Add(1)
		return false, errors.New("not a user's ID")
	}
	ok, err := c.may(ctx, user, q)
	switch {
	case err != nil && left(ctx):
	case err != nil:
		c.failed.Add(1)
	case ok:
		c.allowed.Add(1)
	default:
		c.refused.Add(1)
	}
	c.note(ctx, err)
	return ok, err
}

// Shows is May for what a page shows. A no refuses nobody anything, so it isn't
// counted as a refusal.
func (c *Client) Shows(ctx context.Context, user string, q Question) (bool, error) {
	ok, err := false, errors.New("not a user's ID")
	if UserID.MatchString(user) {
		ok, err = c.may(ctx, user, q)
	}
	if err != nil && !left(ctx) {
		c.failed.Add(1)
	}
	c.note(ctx, err)
	return ok, err
}

func (c *Client) may(ctx context.Context, user string, q Question) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return c.ask(ctx, user, q)
}

func (c *Client) ask(ctx context.Context, user string, q Question) (bool, error) {
	return c.askAbout(ctx, user, string(q), platform)
}

func (c *Client) askAbout(ctx context.Context, user, relation, object string) (bool, error) {
	at, err := c.find(ctx)
	if err != nil {
		return false, err
	}
	var answer struct {
		Allowed *bool `json:"allowed"`
	}
	if err := c.call(ctx, http.MethodPost, "/stores/"+at.store+"/check", map[string]any{
		"authorization_model_id": at.model,
		"tuple_key":              tuple{"user:" + user, relation, object},
		"consistency":            "HIGHER_CONSISTENCY", // whatever caches it may be given
	}, &answer); err != nil {
		return false, err
	}
	if answer.Allowed == nil {
		return false, errors.New("OpenFGA's answer says neither yes nor no")
	}
	return *answer.Allowed, nil
}

// left says that whoever asked didn't wait, which tells nothing about OpenFGA.
func left(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// note keeps the state for the metrics, and logs failures without a flood.
func (c *Client) note(ctx context.Context, err error) {
	if left(ctx) {
		return
	}
	was := c.up.Swap(err == nil)
	if err == nil {
		if !was {
			c.log.Info("OpenFGA answers")
		}
		return
	}
	now, last := time.Now().Unix(), c.warned.Load()
	if (was || now-last >= 10) && c.warned.CompareAndSwap(last, now) {
		c.log.Error("OpenFGA can't be asked", "err", err)
	}
}

type tuple struct {
	User     string `json:"user"`
	Relation string `json:"relation"`
	Object   string `json:"object"`
}

// SetRole replaces someone's role, in one write. It can be repeated.
func (c *Client) SetRole(ctx context.Context, user string, r Role) error {
	if !UserID.MatchString(user) {
		return errors.New("not a user's ID")
	}
	var writes, deletes []tuple
	for _, other := range []Role{Viewer, Creator} {
		t := tuple{"user:" + user, string(other), platform}
		if other == r {
			writes = append(writes, t)
		} else {
			deletes = append(deletes, t)
		}
	}
	if writes == nil && r != None {
		return fmt.Errorf("there is no role %q", r)
	}
	return c.write(ctx, writes, deletes, false)
}

// SetOperator makes someone an operator, or no longer one. It can be repeated.
func (c *Client) SetOperator(ctx context.Context, user string, on bool) error {
	if !UserID.MatchString(user) {
		return errors.New("not a user's ID")
	}
	t := []tuple{{"user:" + user, operator, platform}}
	if on {
		return c.write(ctx, t, nil, false)
	}
	return c.write(ctx, nil, t, false)
}

// SetStanding makes someone have this role and be an operator or not, in one
// write. It can be repeated.
func (c *Client) SetStanding(ctx context.Context, user string, r Role, on bool) error {
	if !UserID.MatchString(user) {
		return errors.New("not a user's ID")
	}
	var writes, deletes []tuple
	for relation, has := range map[string]bool{string(Viewer): r == Viewer, string(Creator): r == Creator, operator: on} {
		t := tuple{"user:" + user, relation, platform}
		if has {
			writes = append(writes, t)
		} else {
			deletes = append(deletes, t)
		}
	}
	return c.write(ctx, writes, deletes, false)
}

// write makes all changes or none. What is so already doesn't matter, unless
// exact is set: then it is an error, ErrChanged, and the write isn't repeated.
func (c *Client) write(ctx context.Context, writes, deletes []tuple, exact bool) error {
	at, err := c.find(ctx)
	if err != nil {
		return err
	}
	body := map[string]any{"authorization_model_id": at.model}
	part := func(name string, tuples []tuple, otherwise string) {
		if tuples == nil {
			return
		}
		keys := map[string]any{"tuple_keys": tuples}
		if !exact { // by default both are errors
			keys[otherwise] = "ignore"
		}
		body[name] = keys
	}
	part("deletes", deletes, "on_missing")
	part("writes", writes, "on_duplicate")
	err = c.change(ctx, "/stores/"+at.store+"/write", body, nil, !exact)
	var s *status
	if exact && errors.As(err, &s) && (s.code == http.StatusConflict || strings.Contains(s.text, "write_failed_due_to_invalid_input")) {
		return ErrChanged
	}
	return err
}

// AddViewer adds that role and takes none away.
func (c *Client) AddViewer(ctx context.Context, user string) error {
	if !UserID.MatchString(user) {
		return errors.New("not a user's ID")
	}
	return c.write(ctx, []tuple{{"user:" + user, string(Viewer), platform}}, nil, false)
}

// Standing is who has what. It is for showing to the operator: what someone may
// do is for May to say.
type Standing struct {
	Roles     map[string]Role
	Operators map[string]bool
}

// Knows says whether someone has anything.
func (s *Standing) Knows(user string) bool { return s.Operators[user] || s.Roles[user] != "" }

// Roles returns everyone who has a role.
func (c *Client) Roles(ctx context.Context) (map[string]Role, error) {
	s, err := c.Standing(ctx)
	if err != nil {
		return nil, err
	}
	return s.Roles, nil
}

func newStanding() *Standing {
	return &Standing{Roles: map[string]Role{}, Operators: map[string]bool{}}
}

func (c *Client) Standing(ctx context.Context) (*Standing, error) {
	all := newStanding()
	if err := c.read(ctx, map[string]string{"object": platform}, func(t tuple) { all.add(t) }); err != nil {
		return nil, err
	}
	return all, nil
}

func (s *Standing) add(t tuple) {
	user, role := strings.TrimPrefix(t.User, "user:"), Role(t.Relation)
	// Another relation is a later release's, and no role.
	if role == Creator || role == Viewer && s.Roles[user] != Creator {
		s.Roles[user] = role
	} else if role == operator {
		s.Operators[user] = true
	}
}

// Init creates the store and loads the model, each unless it is there. Only one
// may run at a time.
func (c *Client) Init(ctx context.Context) (done string, err error) {
	store, err := c.findStore(ctx)
	if errors.Is(err, errNoStore) {
		var made struct{ ID string }
		// Once: two stores would be one too many.
		if err := c.change(ctx, "/stores", map[string]string{"name": c.cfg.Store}, &made, false); err != nil {
			return "", err
		}
		store = made.ID
		done = "created the store. "
	} else if err != nil {
		return "", err
	}
	id, err := c.findModel(ctx, store)
	switch {
	case err == nil:
		return done + "the model is there already: " + id, nil
	case !errors.Is(err, errNoModel):
		return "", err
	}
	if err := c.change(ctx, "/stores/"+store+"/authorization-models", json.RawMessage(model), nil, false); err != nil {
		return "", err
	}
	// As a program that starts will look for it.
	if id, err = c.findModel(ctx, store); err != nil {
		return "", fmt.Errorf("the model was loaded, but isn't found: %w", err)
	}
	return done + "loaded the model: " + id, nil
}

var (
	errNoStore = errors.New("OpenFGA has no store for this. Run `publisher admin access-init`")
	errNoModel = errors.New("OpenFGA doesn't have this version's model. Run `publisher admin access-init` in a copy of this version")
)

func (c *Client) find(ctx context.Context) (*place, error) {
	if at := c.at.Load(); at != nil {
		return at, nil
	}
	store, err := c.findStore(ctx)
	if err != nil {
		return nil, err
	}
	id, err := c.findModel(ctx, store)
	if err != nil {
		return nil, err
	}
	at := &place{store, id}
	c.at.Store(at)
	c.ready.Store(true)
	return at, nil
}

func (c *Client) findStore(ctx context.Context) (string, error) {
	var found []string
	for token := ""; ; {
		var page struct {
			Stores []struct{ ID, Name string } `json:"stores"`
			Next   string                      `json:"continuation_token"`
		}
		if err := c.call(ctx, http.MethodGet, "/stores?"+url.Values{"name": {c.cfg.Store}, "continuation_token": {token}}.Encode(), nil, &page); err != nil {
			return "", err
		}
		for _, s := range page.Stores {
			if s.Name == c.cfg.Store {
				found = append(found, s.ID)
			}
		}
		if token = page.Next; token == "" {
			break
		}
	}
	switch len(found) {
	case 0:
		return "", errNoStore
	case 1:
		return found[0], checkID(found[0])
	}
	return "", fmt.Errorf("OpenFGA has %d stores called %s, and which is ours can't be told", len(found), c.cfg.Store)
}

func (c *Client) findModel(ctx context.Context, store string) (string, error) {
	want := canonical(model)
	for token := ""; ; {
		var page struct {
			Models []json.RawMessage `json:"authorization_models"`
			Next   string            `json:"continuation_token"`
		}
		if err := c.call(ctx, http.MethodGet, "/stores/"+store+"/authorization-models?"+url.Values{"continuation_token": {token}}.Encode(), nil, &page); err != nil {
			return "", err
		}
		for _, m := range page.Models {
			if !reflect.DeepEqual(canonical(m), want) {
				continue
			}
			var it struct{ ID string }
			if err := json.Unmarshal(m, &it); err != nil {
				return "", err
			}
			return it.ID, checkID(it.ID)
		}
		if token = page.Next; token == "" {
			return "", errNoModel
		}
	}
}

// They become part of an address.
func checkID(id string) error {
	if !UserID.MatchString(id) {
		return errors.New("OpenFGA gave an ID that isn't one")
	}
	return nil
}

// canonical is a model without its ID and without the empty fields that OpenFGA
// adds. "this" and "wildcard" (everyone) are always empty, and mean something.
func canonical(b []byte) any {
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	delete(v, "id")
	return strip(v)
}

func strip(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			if k == "this" || k == "wildcard" && e != nil {
				out[k] = true
			} else if e = strip(e); e != nil {
				out[k] = e
			}
		}
		if len(out) > 0 {
			return out
		}
		return nil
	case []any:
		var out []any
		for _, e := range v {
			out = append(out, strip(e))
		}
		if out != nil {
			return out
		}
		return nil
	case string:
		if v == "" {
			return nil
		}
	}
	return v
}

// status is an answer from OpenFGA other than success.
type status struct {
	code int
	text string
}

func (s *status) Error() string { return fmt.Sprintf("OpenFGA answered %d: %.200q", s.code, s.text) }

// change is the only way in which anything is written to OpenFGA. Its database
// answers a write only when the standby has it too, so that a failover brings no
// removed person back. That now and then takes seconds, in which giving up would
// only say that a change isn't in force when it is. again is for what can be
// repeated.
func (c *Client) change(ctx context.Context, path string, in, out any, again bool) error {
	ctx, cancel := context.WithTimeout(ctx, written)
	defer cancel()
	if again {
		return c.twice(ctx, toWrite, http.MethodPost, path, in, out)
	}
	return c.once(ctx, toWrite, http.MethodPost, path, in, out)
}

// call asks something. Nobody should wait long for that: it stands before each
// request to an app.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	return c.twice(ctx, perTry, method, path, in, out)
}

// twice makes one request, and a second one if the first didn't get through:
// one of the servers may just have gone. So it is for what can be repeated.
func (c *Client) twice(ctx context.Context, try time.Duration, method, path string, in, out any) error {
	err := c.once(ctx, try, method, path, in, out)
	var s *status
	if err == nil || ctx.Err() != nil || (errors.As(err, &s) && s.code < 500) {
		if s != nil && strings.Contains(s.text, "model_not_found") {
			c.at.Store(nil) // restored from a backup, perhaps: look again
		}
		return err
	}
	c.http.CloseIdleConnections() // they may lead to the same server
	if out != nil {
		reflect.ValueOf(out).Elem().SetZero() // a bad answer may have left something
	}
	return c.once(ctx, try, method, path, in, out)
}

func (c *Client) once(ctx context.Context, try time.Duration, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, try)
	defer cancel()
	key, err := os.ReadFile(c.cfg.KeyFile)
	if err != nil {
		return err
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return &status{resp.StatusCode, string(b)}
	}
	if out == nil {
		out = new(map[string]any) // still has to be an answer of OpenFGA's
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("OpenFGA's answer can't be read: %w", err)
	}
	return nil
}

// WriteMetrics writes them with a prefix, such as apps_publisher.
func (c *Client) WriteMetrics(w io.Writer, prefix string) {
	n := prefix + "_questions_total"
	fmt.Fprintf(w, "# HELP %s Questions to OpenFGA. Those that failed got no answer, and were refused.\n# TYPE %s counter\n", n, n)
	fmt.Fprintf(w, "%s{answer=\"allowed\"} %d\n%s{answer=\"refused\"} %d\n%s{answer=\"failed\"} %d\n", n, c.allowed.Load(), n, c.refused.Load(), n, c.failed.Load())
	up := 0
	if c.up.Load() {
		up = 1
	}
	n = prefix + "_openfga_up"
	fmt.Fprintf(w, "# HELP %s Whether OpenFGA answered the last question. It is asked every %d s.\n# TYPE %s gauge\n%s %d\n", n, int(tryEach.Seconds()), n, n, up)
}
