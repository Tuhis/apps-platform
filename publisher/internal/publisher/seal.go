package publisher

import (
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Secrets are sealed here for the worker's public key, and only the worker can
// open them. The worker has the other half of this file. What both must agree on
// is in docs/12-durable-secrets.md and in the worker's testdata.

// sealOverhead is what sealing adds to a value.
const sealOverhead = 1136

// sealer has a public key, and its ID.
type sealer struct {
	key hpke.PublicKey
	id  string
}

// newSealer never quotes what it was given: it could be the private key, by
// mistake.
func newSealer(text string) (*sealer, error) {
	bad := errors.New("SECRETS_PUBLIC_KEY is not a public key: that is 1216 bytes in base64")
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(b) != 1216 {
		return nil, bad
	}
	key, err := hpke.MLKEM768X25519().NewPublicKey(b)
	if err != nil {
		return nil, bad
	}
	sum := sha256.Sum256(b)
	return &sealer{key, hex.EncodeToString(sum[:8])}, nil
}

// sealInfo binds a sealed value to its app and its name. Neither can hold a NUL.
func sealInfo(app, name string) []byte {
	return []byte("apps-platform secret v1\x00" + app + "\x00" + name)
}

// savedSet is an app's set in the database, without the sealed values.
type savedSet struct {
	Revision int64
	Secrets  map[string]savedSecret

	unconfirmed bool // see sendBack
	resealing   bool // the worker may have the same values sealed for another key: see rekey.go
}

type savedSecret struct {
	Key string // the ID of the one it is sealed for
	Sum string // the SHA-256 of the sealed value
}

// digest is what the worker says about its set, as secrets_digest.
func (s *savedSet) digest() string {
	h := sha256.New()
	fmt.Fprintf(h, "apps-platform secrets v1\x00%d\x00", s.Revision)
	for _, name := range s.names() {
		fmt.Fprintf(h, "%s\x00%s\x00%s", name, s.Secrets[name].Key, s.Secrets[name].Sum)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *savedSet) names() []string { return slices.Sorted(maps.Keys(s.Secrets)) }

// saved is a set as it would be in the database.
func (s *secretSet) saved() *savedSet {
	saved := &savedSet{Revision: s.Revision, Secrets: map[string]savedSecret{}}
	for name, x := range s.Secrets {
		sum := sha256.Sum256(x.Sealed)
		saved.Secrets[name] = savedSecret{x.Key, string(sum[:])}
	}
	return saved
}

func (s *sealer) seal(app, name, value string) (sealedSecret, error) {
	b, err := hpke.Seal(s.key, hpke.HKDFSHA256(), hpke.AES256GCM(), sealInfo(app, name), []byte(value))
	return sealedSecret{Key: s.id, Sealed: b}, err
}
