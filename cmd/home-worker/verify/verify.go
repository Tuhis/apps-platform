package main

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

const github = "https://token.actions.githubusercontent.com"

// signer is who GitHub has to say that it signed for.
type signer struct{ repo, number, workflow, branch string }

// signed returns nil if the signature is for a file with this sum, and by the signer.
func (s signer) signed(roots root.TrustedMaterial, sum [sha256.Size]byte, signature []byte) error {
	b := &bundle.Bundle{}
	if err := b.UnmarshalJSON(signature); err != nil {
		return fmt.Errorf("this isn't a signature: %w", err)
	}
	// Its certificate was good for minutes. The public log says that it was used then.
	v, err := verify.NewVerifier(roots, verify.WithSignedCertificateTimestamps(1), verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return err
	}
	workflow := s.repo + "/" + s.workflow + "@" + s.branch
	// The workflow's file, and the repo that ran it: another could run a workflow of ours.
	san, err := verify.NewSANMatcher(workflow, "")
	if err != nil {
		return err
	}
	issuer, err := verify.NewIssuerMatcher(github, "")
	if err != nil {
		return err
	}
	who, err := verify.NewCertificateIdentity(san, issuer, certificate.Extensions{
		BuildSignerURI: workflow, SourceRepositoryURI: s.repo, SourceRepositoryIdentifier: s.number, SourceRepositoryRef: s.branch, RunnerEnvironment: "github-hosted",
	})
	if err != nil {
		return err
	}
	result, err := v.Verify(b, verify.NewPolicy(verify.WithArtifactDigest("sha256", sum[:]), verify.WithCertificateIdentity(who)))
	if err != nil {
		return fmt.Errorf("GitHub didn't sign this for %s: %w", workflow, err)
	}
	if result.Statement == nil || result.Statement.PredicateType != "https://slsa.dev/provenance/v1" {
		return errors.New("the signature doesn't say where the file was built")
	}
	return nil
}
