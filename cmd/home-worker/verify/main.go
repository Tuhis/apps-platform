// apps-home-verify says whether GitHub signed a file for this repo's release workflow
// (docs/20-home-apps.md, "Signed releases"). apps-home runs it before it installs
// anything. It is a program and a module of its own, as it needs many libraries, and
// apps-home none.
package main

import (
	"crypto/sha256"
	"fmt"
	"os"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
)

// releases is what an installed program accepts: what this repo's main built with
// its workflow for releases, on a computer of GitHub's. The number stays the same if the
// repo is renamed, and nobody else gets it with the name.
var releases = signer{
	repo:     "https://github.com/Tuhis/apps-platform",
	number:   "1516876530",
	workflow: ".github/workflows/release-home.yml",
	branch:   "refs/heads/main",
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: apps-home-verify <file> <signature>")
	}
	file, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	signature, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	// Each set of roots is signed by the one before. The program has one of them, from
	// when it was built, so it finds its way to today's also after years. Nothing is kept:
	// a release comes seldom.
	dir, err := os.MkdirTemp("", "apps-home-roots-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	roots, err := root.FetchTrustedRootWithOptions(tuf.DefaultOptions().WithCachePath(dir))
	if err != nil {
		return fmt.Errorf("getting what signatures are checked against: %w", err)
	}
	return releases.signed(roots, sha256.Sum256(file), signature)
}
