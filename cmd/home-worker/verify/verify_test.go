package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
)

// GitHub's own release of its command line, 2.108.0, as GitHub signed it, and the roots
// of that time. So nothing here is only as we imagine it. It was signed while its
// certificate was good, and stays so.
var other = signer{"https://github.com/cli/cli", "212613049", ".github/workflows/deployment.yml", "refs/heads/trunk"}

const sumOfIt = "09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e"

func TestSigned(t *testing.T) {
	roots, err := root.NewTrustedRootFromPath("testdata/roots.json")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var sum [sha256.Size]byte
	hex.Decode(sum[:], []byte(sumOfIt))
	signature := read("signature.json")
	if err := other.signed(roots, sum, signature); err != nil {
		t.Fatal("the same, rightly signed:", err)
	}
	with := func(change func(*signer)) signer { s := other; change(&s); return s }
	changed := sum
	changed[0]++
	for name, c := range map[string]struct {
		by        signer
		sum       [sha256.Size]byte
		signature []byte
		want      string
	}{
		"another repo":                     {releases, sum, signature, "didn't sign"},
		"another repo, by its name":        {with(func(s *signer) { s.repo = "https://github.com/cli/cli2" }), sum, signature, "didn't sign"},
		"another repo of that name":        {with(func(s *signer) { s.number = "1" }), sum, signature, "SourceRepositoryIdentifier"},
		"another workflow":                 {with(func(s *signer) { s.workflow = ".github/workflows/deploy.yml" }), sum, signature, "deployment.yml"},
		"the beginning of its name":        {with(func(s *signer) { s.workflow = ".github/workflows/deployment" }), sum, signature, "deployment.yml"},
		"another branch":                   {with(func(s *signer) { s.branch = "refs/heads/main" }), sum, signature, "refs/heads/trunk"},
		"a tag":                            {with(func(s *signer) { s.branch = "refs/tags/trunk" }), sum, signature, "refs/heads/trunk"},
		"a changed file":                   {other, changed, signature, "digest"},
		"no signature":                     {other, sum, nil, "isn't a signature"},
		"an empty one":                     {other, sum, []byte("{}"), ""},
		"a changed one":                    {other, sum, bytes.Replace(signature, []byte(`"sig": "MEU`), []byte(`"sig": "MEQ`), 1), ""},
		"GitHub's own, not for a workflow": {other, sum, read("by-another.json"), ""},
	} {
		if name == "a changed one" && bytes.Equal(c.signature, signature) {
			t.Fatal("the test doesn't change the signature")
		}
		if err := c.by.signed(roots, c.sum, c.signature); err == nil {
			t.Errorf("%s: it was taken", name)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
}
