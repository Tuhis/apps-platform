// Package sealed opens the secrets that the publisher has sealed for a worker.
package sealed

import (
	"bytes"
	"cmp"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The publisher seals secrets for the worker's public key, and only the worker
// can open them. The publisher has the other half of this file. What both must
// agree on is in docs/12-durable-secrets.md and in testdata/sealed-v1.json.

// Overhead is what sealing adds to a value.
const Overhead = 1136

// sealInfo binds a sealed value to its app and its name. Neither can hold a NUL.
func sealInfo(app, name string) []byte {
	return []byte("apps-platform secret v1\x00" + app + "\x00" + name)
}

// KeyID names a key pair by its public half.
func KeyID(public []byte) string {
	sum := sha256.Sum256(public)
	return hex.EncodeToString(sum[:8])
}

func Seal(public hpke.PublicKey, app, name string, value []byte) ([]byte, error) {
	return hpke.Seal(public, hpke.HKDFSHA256(), hpke.AES256GCM(), sealInfo(app, name), value)
}

func Unseal(private hpke.PrivateKey, app, name string, sealed []byte) ([]byte, error) {
	return hpke.Open(private, hpke.HKDFSHA256(), hpke.AES256GCM(), sealInfo(app, name), sealed)
}

// ParsePrivateKey never quotes what it was given.
func ParsePrivateKey(text []byte) (hpke.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(text)))
	if err != nil || len(b) != 32 {
		return nil, errors.New("not a private key: that is 32 bytes in base64")
	}
	return hpke.MLKEM768X25519().NewPrivateKey(b)
}

func ParsePublicKey(text []byte) (hpke.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(text)))
	if err != nil || len(b) != 1216 {
		return nil, errors.New("not a public key: that is 1216 bytes in base64")
	}
	return hpke.MLKEM768X25519().NewPublicKey(b)
}

// Keys reads the private keys in a directory, by ID. While a key is being replaced
// there are two. A missing directory is no keys, and a bad file keeps none of the
// others away.
func Keys(dir string) (map[string]hpke.PrivateKey, error) {
	keys := map[string]hpke.PrivateKey{}
	if dir == "" {
		return keys, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return keys, nil
	} else if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
		if readErr != nil {
			err = errors.Join(err, readErr)
			continue
		}
		key, keyErr := ParsePrivateKey(b)
		if keyErr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", e.Name(), keyErr))
			continue
		}
		keys[KeyID(key.PublicKey().Bytes())] = key
	}
	return keys, err
}

// NewKey makes a key pair. The private half goes to private and nowhere else.
func NewKey(private, public io.Writer) error {
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		return err
	}
	b, err := key.Bytes()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(private, base64.StdEncoding.EncodeToString(b)); err != nil {
		return err
	}
	pub := key.PublicKey().Bytes()
	_, err = fmt.Fprintf(public, "key ID: %s\npublic key: %s\n", KeyID(pub), base64.StdEncoding.EncodeToString(pub))
	return err
}

// CheckKey seals a value for a public key and opens it with the private keys in
// dir, as the worker would.
func CheckKey(dir, public string, out io.Writer) error {
	pub, err := ParsePublicKey([]byte(public))
	if err != nil {
		return err
	}
	keys, err := Keys(dir)
	if err != nil {
		return err
	}
	id := KeyID(pub.Bytes())
	key := keys[id]
	if key == nil {
		var have []string
		for id := range keys {
			have = append(have, id)
		}
		sort.Strings(have)
		return fmt.Errorf("no private key for %s in %s, which has %q", id, dir, have)
	}
	value := []byte(rand.Text())
	sealed, err := Seal(pub, "check", "CHECK", value)
	if err != nil {
		return err
	}
	opened, err := Unseal(key, "check", "CHECK", sealed)
	if err != nil {
		return err
	}
	if !bytes.Equal(opened, value) {
		return errors.New("the value came back changed")
	}
	_, err = fmt.Fprintf(out, "a value sealed for %s opens here\n", id)
	return err
}

const Max = 50 // of one app

// Set is all secrets of an app, as the publisher keeps them. The worker's copy is
// beside the app's data. It is opened to start a container, and to see that it
// isn't damaged.
type Set struct {
	Revision int64             `json:"revision"` // only grows
	Secrets  map[string]Secret `json:"secrets"`
}

type Secret struct {
	Key    string `json:"key"` // the ID of the key it is sealed for
	Sealed []byte `json:"sealed"`
}

func (s *Set) Equal(o *Set) bool {
	return s.Revision == o.Revision && maps.EqualFunc(s.Secrets, o.Secrets, func(a, b Secret) bool {
		return a.Key == b.Key && bytes.Equal(a.Sealed, b.Sealed)
	})
}

// Digest tells the publisher whether two sets with the same revision are the
// same. The publisher computes it too: it is part of the contract in
// docs/12-durable-secrets.md, and testdata/digest-v1.json has examples.
func (s *Set) Digest() string {
	h := sha256.New()
	fmt.Fprintf(h, "apps-platform secrets v1\x00%d\x00", s.Revision)
	for _, name := range slices.Sorted(maps.Keys(s.Secrets)) {
		sum := sha256.Sum256(s.Secrets[name].Sealed)
		fmt.Fprintf(h, "%s\x00%s\x00%s", name, s.Secrets[name].Key, sum[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Missing is the first key, by ID, that the set needs and keys doesn't have.
func (s *Set) Missing(keys map[string]hpke.PrivateKey) string {
	for _, name := range slices.Sorted(maps.Keys(s.Secrets)) {
		if id := s.Secrets[name].Key; keys[id] == nil {
			return cmp.Or(id, "none")
		}
	}
	return ""
}

// Open needs every key that the set names. An error never quotes a value.
func (s *Set) Open(app string, keys map[string]hpke.PrivateKey) (map[string]string, error) {
	values := map[string]string{}
	for name, x := range s.Secrets {
		value, err := Unseal(keys[x.Key], app, name, x.Sealed)
		if err != nil {
			return nil, fmt.Errorf("%s doesn't open: it was sealed for another app or name, or is damaged", name)
		}
		values[name] = string(value)
	}
	return values, nil
}

var nameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// BadName says whether a secret can't have this name.
func BadName(name string) bool { return !nameRE.MatchString(name) || name == "PORT" }
