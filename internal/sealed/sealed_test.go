package sealed

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The publisher's tests read the same file. It never changes: a new format gets
// a new file. The key in it is for tests only.
type vectors struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
	KeyID      string `json:"key_id"`
	Values     []struct {
		App, Name, Info, Value, Sealed string // the last three in base64
	} `json:"values"`
}

func readVectors(t *testing.T) (v vectors) {
	t.Helper()
	b, err := os.ReadFile("../worker/testdata/sealed-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSealedFormat(t *testing.T) {
	v := readVectors(t)
	private, err := ParsePrivateKey([]byte(v.PrivateKey + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	public, err := ParsePublicKey([]byte(v.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(private.PublicKey().Bytes(), public.Bytes()) || KeyID(public.Bytes()) != v.KeyID {
		t.Fatal("the keys don't belong together")
	}
	if len(v.Values) == 0 {
		t.Fatal("no values")
	}
	for _, x := range v.Values {
		value, _ := base64.StdEncoding.DecodeString(x.Value)
		sealed, _ := base64.StdEncoding.DecodeString(x.Sealed)
		if got := base64.StdEncoding.EncodeToString(sealInfo(x.App, x.Name)); got != x.Info {
			t.Errorf("%s %s: info is %s", x.App, x.Name, got)
		}
		if got, err := Unseal(private, x.App, x.Name, sealed); err != nil || !bytes.Equal(got, value) {
			t.Errorf("%s %s: %v", x.App, x.Name, err)
		}
		if len(sealed) != len(value)+Overhead {
			t.Errorf("%s %s: %d bytes for %d", x.App, x.Name, len(sealed), len(value))
		}
		for _, other := range [][2]string{{"other", x.Name}, {x.App, "OTHER"}} {
			if _, err := Unseal(private, other[0], other[1], sealed); err == nil {
				t.Errorf("%s %s opens as %v", x.App, x.Name, other)
			}
		}
		again, err := Seal(public, x.App, x.Name, value)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := Unseal(private, x.App, x.Name, again); err != nil || !bytes.Equal(got, value) {
			t.Errorf("%s %s, sealed here: %v", x.App, x.Name, err)
		}
	}
}

func TestNewKey(t *testing.T) {
	var private, public bytes.Buffer
	if err := NewKey(&private, &public); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(public.String(), strings.TrimSpace(private.String())) {
		t.Fatal("the private key is shown with the public one")
	}
	_, pub, _ := strings.Cut(public.String(), "public key: ")
	dir := t.TempDir()
	var out bytes.Buffer
	if err := CheckKey(dir, pub, &out); err == nil {
		t.Fatal("opened without a key")
	}
	if err := os.WriteFile(filepath.Join(dir, "current"), private.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckKey(dir, pub, &out); err != nil {
		t.Fatal(err)
	}
	// An error must not quote the key, not even one that is cut short.
	short := private.String()[:20]
	os.WriteFile(filepath.Join(dir, "current"), []byte(short), 0o600)
	if err := CheckKey(dir, pub, &out); err == nil || strings.Contains(err.Error(), short) {
		t.Fatal(err)
	}
}
