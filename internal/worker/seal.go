package worker

import (
	"bytes"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The publisher seals secrets for the worker's public key, and only the worker
// can open them. The publisher has the other half of this file. What both must
// agree on is in docs/12-durable-secrets.md and in testdata/sealed-v1.json.

// sealOverhead is what sealing adds to a value.
const sealOverhead = 1136

// sealInfo binds a sealed value to its app and its name. Neither can hold a NUL.
func sealInfo(app, name string) []byte {
	return []byte("apps-platform secret v1\x00" + app + "\x00" + name)
}

// keyID names a key pair by its public half.
func keyID(public []byte) string {
	sum := sha256.Sum256(public)
	return hex.EncodeToString(sum[:8])
}

func seal(public hpke.PublicKey, app, name string, value []byte) ([]byte, error) {
	return hpke.Seal(public, hpke.HKDFSHA256(), hpke.AES256GCM(), sealInfo(app, name), value)
}

func unseal(private hpke.PrivateKey, app, name string, sealed []byte) ([]byte, error) {
	return hpke.Open(private, hpke.HKDFSHA256(), hpke.AES256GCM(), sealInfo(app, name), sealed)
}

// parsePrivateKey never quotes what it was given.
func parsePrivateKey(text []byte) (hpke.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(text)))
	if err != nil || len(b) != 32 {
		return nil, errors.New("not a private key: that is 32 bytes in base64")
	}
	return hpke.MLKEM768X25519().NewPrivateKey(b)
}

func parsePublicKey(text []byte) (hpke.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(text)))
	if err != nil || len(b) != 1216 {
		return nil, errors.New("not a public key: that is 1216 bytes in base64")
	}
	return hpke.MLKEM768X25519().NewPublicKey(b)
}

// secretKeys reads the private keys, by ID. The files are read each time, like
// the certificates, so that a new key needs no restart. While a key is being
// replaced there are two. A missing directory is no keys, and a bad file keeps
// none of the others away.
func (w *Worker) secretKeys() (map[string]hpke.PrivateKey, error) {
	return readKeys(w.cfg.SecretKeys)
}

func readKeys(dir string) (map[string]hpke.PrivateKey, error) {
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
		key, keyErr := parsePrivateKey(b)
		if keyErr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", e.Name(), keyErr))
			continue
		}
		keys[keyID(key.PublicKey().Bytes())] = key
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
	_, err = fmt.Fprintf(public, "key ID: %s\npublic key: %s\n", keyID(pub), base64.StdEncoding.EncodeToString(pub))
	return err
}

// CheckKey seals a value for a public key and opens it with the private keys in
// dir, as the worker would.
func CheckKey(dir, public string, out io.Writer) error {
	pub, err := parsePublicKey([]byte(public))
	if err != nil {
		return err
	}
	keys, err := readKeys(dir)
	if err != nil {
		return err
	}
	id := keyID(pub.Bytes())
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
	sealed, err := seal(pub, "check", "CHECK", value)
	if err != nil {
		return err
	}
	opened, err := unseal(key, "check", "CHECK", sealed)
	if err != nil {
		return err
	}
	if !bytes.Equal(opened, value) {
		return errors.New("the value came back changed")
	}
	_, err = fmt.Fprintf(out, "a value sealed for %s opens here\n", id)
	return err
}
