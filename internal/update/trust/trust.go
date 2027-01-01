// Package trust proves that a release was built by the release workflow of the official repository.
package trust

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/vontask/runtime/internal/update"
)

// The identity of the release workflow. The numeric IDs stay with the repository and its owner when a name is given up,
// so nobody can take the name over and publish a release.
const (
	Repository = update.Repository
	Workflow   = ".github/workflows/release.yml"

	repositoryID = "1518684450"
	ownerID      = "364312278"
	tokenIssuer  = "https://token.actions.githubusercontent.com"

	// renewal is how long an obtained root of trust is used before a newer one is asked for.
	renewal = 24 * time.Hour

	// sizeLimit bounds the manifest and its attestation, and answering a request for one of them.
	sizeLimit = 4 << 20
	answering = 30 * time.Second
)

//go:embed trusted_root.json
var embeddedRoot []byte

// Verifier proves that a manifest was attested by the release workflow of the official repository.
type Verifier struct {
	options []verify.VerifierOption

	// refresh obtains a newer root of trust and is nil when the verifier was given one.
	refresh func(context.Context) (root.TrustedMaterial, error)

	mutex   sync.Mutex
	trusted root.TrustedMaterial
	renewed time.Time
}

// NewVerifier trusts the public Sigstore authority. Its root is compiled in and renewed through Sigstore's own update
// protocol, whose cache is kept in a directory.
func NewVerifier(directory string) (*Verifier, error) {
	trusted, err := root.NewTrustedRootFromJSON(embeddedRoot)

	if err != nil {
		return nil, fmt.Errorf("read the compiled root of trust: %w", err)
	}

	return &Verifier{
		trusted: trusted,
		options: []verify.VerifierOption{
			verify.WithTransparencyLog(1),
			verify.WithObserverTimestamps(1),
			verify.WithSignedCertificateTimestamps(1),
		},
		refresh: func(ctx context.Context) (root.TrustedMaterial, error) {
			options := tuf.DefaultOptions().WithContext(ctx)
			options.CachePath = directory
			options.DisableLocalCache = directory == ""

			return root.FetchTrustedRootWithOptions(options)
		},
	}, nil
}

// NewTestVerifier trusts an authority that a test created. It panics in every other program, so no build that is
// installed anywhere can be made to trust another authority. Certificates of a test are in no certificate log.
func NewTestVerifier(trusted root.TrustedMaterial) *Verifier {
	if !testing.Testing() {
		panic("a test authority cannot be trusted outside a test")
	}

	return &Verifier{
		trusted: trusted,
		options: []verify.VerifierOption{verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1)},
	}
}

// Signature is what a verified attestation proves.
type Signature struct {
	Repository string `json:"repository"`

	Workflow string `json:"workflow"`

	Commit string `json:"commit"`

	VerifiedAt time.Time `json:"verifiedAt"`
}

// Verify returns the manifest only when its attestation proves that the release workflow built exactly this version.
func (verifier *Verifier) Verify(
	ctx context.Context, version string, content []byte, attestation []byte,
) (update.Manifest, Signature, error) {
	if _, err := update.ParseVersion(version); err != nil {
		return update.Manifest{}, Signature{}, fmt.Errorf("%w: %w", update.ErrUntrusted, err)
	}

	signature, err := verifier.prove(ctx, version, content, attestation)

	if err != nil {
		return update.Manifest{}, Signature{}, fmt.Errorf("%w: %w", update.ErrUntrusted, err)
	}

	manifest, err := update.DecodeManifest(content)

	if err != nil {
		return update.Manifest{}, Signature{}, fmt.Errorf("%w: %w", update.ErrUntrusted, err)
	}

	if manifest.Version != version {
		return update.Manifest{}, Signature{}, fmt.Errorf("%w: it describes version %s", update.ErrUntrusted, manifest.Version)
	}

	if manifest.Commit != signature.Commit {
		return update.Manifest{}, Signature{}, fmt.Errorf("%w: the manifest and certificate name different commits",
			update.ErrUntrusted)
	}

	return manifest, signature, nil
}

func (verifier *Verifier) prove(
	ctx context.Context, version string, content []byte, attestation []byte,
) (Signature, error) {
	var parsed bundle.Bundle

	if err := parsed.UnmarshalJSON(attestation); err != nil {
		return Signature{}, fmt.Errorf("read attestation: %w", err)
	}

	checker, err := verify.NewVerifier(verifier.material(ctx), verifier.options...)

	if err != nil {
		return Signature{}, fmt.Errorf("prepare verification: %w", err)
	}

	identity, err := expect(version)

	if err != nil {
		return Signature{}, err
	}

	digest := sha256.Sum256(content)

	result, err := checker.Verify(&parsed, verify.NewPolicy(
		verify.WithArtifactDigest("sha256", digest[:]),
		verify.WithCertificateIdentity(identity),
	))

	if err != nil {
		return Signature{}, err
	}

	if result.Signature == nil || result.Signature.Certificate == nil {
		return Signature{}, errors.New("the attestation has no certificate")
	}

	return Signature{
		Repository: Repository, Workflow: Workflow, VerifiedAt: time.Now().UTC(),
		Commit: result.Signature.Certificate.SourceRepositoryDigest,
	}, nil
}

// expect describes the only certificate that may attest a version.
func expect(version string) (verify.CertificateIdentity, error) {
	reference := "refs/tags/v" + version
	source := "https://github.com/" + Repository

	subject, err := verify.NewSANMatcher(source+"/"+Workflow+"@"+reference, "")

	if err != nil {
		return verify.CertificateIdentity{}, fmt.Errorf("prepare identity: %w", err)
	}

	issuer, err := verify.NewIssuerMatcher(tokenIssuer, "")

	if err != nil {
		return verify.CertificateIdentity{}, fmt.Errorf("prepare issuer: %w", err)
	}

	return verify.NewCertificateIdentity(subject, issuer, certificate.Extensions{
		RunnerEnvironment:               "github-hosted",
		SourceRepositoryRef:             reference,
		SourceRepositoryURI:             source,
		SourceRepositoryIdentifier:      repositoryID,
		SourceRepositoryOwnerIdentifier: ownerID,
		BuildTrigger:                    "push",
	})
}

// material returns the newest root of trust that is available. The compiled one remains when a newer one cannot be
// obtained, which an isolated machine relies on.
func (verifier *Verifier) material(ctx context.Context) root.TrustedMaterial {
	verifier.mutex.Lock()

	defer verifier.mutex.Unlock()

	if verifier.refresh == nil || time.Since(verifier.renewed) < renewal {
		return verifier.trusted
	}

	limited, cancel := context.WithTimeout(ctx, 20*time.Second)

	defer cancel()

	obtained := make(chan root.TrustedMaterial, 1)

	// The library does not observe the context in every request.
	go func() {
		trusted, err := verifier.refresh(limited)

		if err != nil {
			trusted = nil
		}

		obtained <- trusted
	}()

	select {
	case trusted := <-obtained:
		if trusted != nil {
			verifier.trusted, verifier.renewed = trusted, time.Now()
		}
	case <-limited.Done():
	}

	return verifier.trusted
}

// Obtain reads and verifies the manifest of a release.
func Obtain(ctx context.Context, source update.Source, verifier *Verifier, version string) (update.Manifest, Signature, error) {
	if _, err := update.ParseVersion(version); err != nil {
		return update.Manifest{}, Signature{}, err
	}

	content, err := readFile(ctx, source, version, update.ManifestName)

	if err != nil {
		return update.Manifest{}, Signature{}, err
	}

	attestation, err := readFile(ctx, source, version, update.BundleName)

	if err != nil {
		return update.Manifest{}, Signature{}, err
	}

	return verifier.Verify(ctx, version, content, attestation)
}

func readFile(ctx context.Context, source update.Source, version string, name string) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, answering)

	defer cancel()

	file, err := source.Open(limited, version, name)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, sizeLimit+1))

	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", update.ErrUnavailable, name, err)
	}

	if len(content) > sizeLimit {
		return nil, fmt.Errorf("%w: %s is too large", update.ErrUntrusted, name)
	}

	return content, nil
}
