package registrar

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// What the login knows of the people whom the publisher asks about
// (docs/21-people-from-the-login.md). Whoever isn't there loses their apps in the
// end, so there is a whole answer or none: a login that fails, refuses or isn't
// the right one must never look like one where somebody is missing.

const (
	peoplePath = "/people"
	peopleIn   = 8 * time.Second // for all of the login's answers
	atOnce     = 8
	// MostPeople is how many one order can ask about.
	MostPeople = 500
)

// Person is somebody's account as the login has it. Without There, there is no
// account with this ID, and the rest is empty.
type Person struct {
	ID       string `json:"id"`
	There    bool   `json:"there"`
	Enabled  bool   `json:"enabled"`
	Username string `json:"username"`
	First    string `json:"first"` // this and the next are what they entered
	Last     string `json:"last"`
	Email    string `json:"email"`
	Checked  bool   `json:"checked"` // whether the login knows that the address is theirs
}

type peopleOrder struct {
	IDs []string `json:"ids"`
}

type peopleAnswer struct {
	People []Person `json:"people"` // in the order of the IDs
}

// servePeople answers an order whose key was looked at.
func (g *Registrar) servePeople(rw http.ResponseWriter, r *http.Request) {
	answer := func(status int, v any) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		rw.WriteHeader(status)
		json.NewEncoder(rw).Encode(v)
	}
	refuse := func(status int, why string) {
		status, res := g.refuse(status, why)
		answer(status, res)
	}
	if r.Method != http.MethodPost {
		refuse(http.StatusMethodNotAllowed, "only POST")
		return
	}
	var o peopleOrder
	d := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10))
	d.DisallowUnknownFields()
	good := d.Decode(&o) == nil && d.Decode(new(any)) == io.EOF && len(o.IDs) > 0 && len(o.IDs) <= MostPeople
	for _, id := range o.IDs {
		good = good && access.UserID.MatchString(id) // it becomes part of an address
	}
	if !good {
		refuse(http.StatusBadRequest, "not an order")
		return
	}
	all, err := g.people(r.Context(), o.IDs)
	if err != nil {
		g.log.Warn("nothing about people", "err", err)
		answer(http.StatusBadGateway, result{Result: failed, Why: "the login didn't tell about everyone"})
		return
	}
	missing := 0
	for _, p := range all {
		if !p.There {
			missing++
		}
	}
	g.log.Info("told about people", "asked", len(all), "missing", missing)
	answer(http.StatusOK, peopleAnswer{all})
}

func (g *Registrar) people(ctx context.Context, ids []string) ([]Person, error) {
	ctx, cancel := context.WithTimeout(ctx, g.peopleIn)
	defer cancel()
	token, err := g.tokenOf(ctx, g.cfg.PeopleClient, g.cfg.PeopleSecretFile)
	if err != nil {
		return nil, fmt.Errorf("the token: %w", err)
	}
	// The credential has an account too, which must be there. If it can't be seen,
	// nothing else that isn't there says anything.
	own, err := ownerOf(token)
	if err != nil {
		return nil, err
	}
	if p, err := g.person(ctx, token, own); err != nil {
		return nil, fmt.Errorf("the credential's own account: %w", err)
	} else if !p.There {
		return nil, errors.New("the login doesn't find the credential's own account")
	}

	all := make([]Person, len(ids))
	errs := make([]error, atOnce)
	var wg sync.WaitGroup
	for w := range atOnce {
		wg.Go(func() {
			for i := w; i < len(ids); i += atOnce {
				if all[i], errs[w] = g.person(ctx, token, ids[i]); errs[w] != nil {
					cancel() // one is enough
					return
				}
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return all, nil
}

// person asks about one. What the login says stays out of the errors.
func (g *Registrar) person(ctx context.Context, token, id string) (Person, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.URL+"/admin/realms/"+url.PathEscape(g.cfg.Realm)+"/users/"+url.PathEscape(id), nil)
	if err != nil {
		return Person{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := send(g.peopleHTTP, req)
	if err != nil {
		return Person{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Person{}, errors.New("its answer broke off")
	}
	switch resp.StatusCode {
	case http.StatusOK:
		var u struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			First    string `json:"firstName"`
			Last     string `json:"lastName"`
			Email    string `json:"email"`
			Checked  bool   `json:"emailVerified"`
			Enabled  *bool  `json:"enabled"` // must be there: without it nobody is disabled
		}
		if json.Unmarshal(body, &u) != nil || u.ID != id || u.Username == "" || u.Enabled == nil {
			return Person{}, errors.New("its answer isn't an account")
		}
		return Person{ID: id, There: true, Enabled: *u.Enabled, Username: u.Username, First: u.First, Last: u.Last, Email: u.Email, Checked: u.Checked}, nil
	case http.StatusNotFound:
		// It also answers 404 for a realm that isn't there, and so does a proxy.
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error == "User not found" {
			return Person{ID: id}, nil
		}
		return Person{}, errors.New("it answered 404, but not about the account")
	}
	return Person{}, fmt.Errorf("it answered %d", resp.StatusCode)
}

// ownerOf reads whose a token is. It comes from the login itself, so its
// signature needs no check.
func ownerOf(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("the token isn't one")
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err != nil || json.Unmarshal(b, &claims) != nil || !access.UserID.MatchString(claims.Sub) {
		return "", errors.New("the token doesn't say whose it is")
	}
	return claims.Sub, nil
}

// People asks about everyone with these IDs, at most MostPeople. It returns them
// in the same order, or an error, and never only some of them.
func (c *Client) People(ctx context.Context, ids []string) ([]Person, error) {
	key, err := readKey(c.keyFile)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(peopleOrder{ids})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.in)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+peoplePath, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := send(c.http, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the registrar answered %d", resp.StatusCode)
	}
	var a peopleAnswer
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&a) != nil || len(a.People) != len(ids) {
		return nil, errors.New("the answer isn't the registrar's")
	}
	for i, p := range a.People {
		if p.ID != ids[i] {
			return nil, errors.New("the answer isn't about those who were asked for")
		}
	}
	return a.People, nil
}
