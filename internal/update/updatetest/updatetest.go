// Package updatetest creates an authority and releases that only tests trust.
package updatetest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/secure-systems-lab/go-securesystemslib/dsse"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	protodsse "github.com/sigstore/protobuf-specs/gen/pb-go/dsse"
	protorekor "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/tlog"
	"github.com/sigstore/sigstore/pkg/signature"
	sigdsse "github.com/sigstore/sigstore/pkg/signature/dsse"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
)

// Commit is the source of every release that a test creates.
const Commit = "0123456789abcdef0123456789abcdef01234567"

// Identity is what the certificate of an attestation says about its workflow.
type Identity struct {
	Subject string

	Issuer string

	Commit string

	Reference string

	Repository string

	Owner string

	Runner string

	Trigger string
}

// Genuine returns the identity of the release workflow for a version.
func Genuine(version string) Identity {
	return Identity{
		Subject: "https://github.com/vontask/runtime/.github/workflows/release.yml@refs/tags/v" + version,
		Issuer:  "https://token.actions.githubusercontent.com", Commit: Commit, Reference: "refs/tags/v" + version,
		Repository: "1518684450", Owner: "364312278", Runner: "github-hosted", Trigger: "push",
	}
}

// Authority signs attestations. Nothing outside the test trusts it.
type Authority struct {
	*ca.VirtualSigstore

	anchor       *x509.Certificate
	intermediate *x509.Certificate
	key          *ecdsa.PrivateKey
}

// NewAuthority creates a certificate authority and a transparency log.
func NewAuthority(t testing.TB) *Authority {
	t.Helper()

	log, err := ca.NewVirtualSigstore()

	check(t, err)

	anchor, first, err := ca.GenerateRootCa()

	check(t, err)

	intermediate, key, err := ca.GenerateFulcioIntermediate(anchor, first)

	check(t, err)

	return &Authority{VirtualSigstore: log, anchor: anchor, intermediate: intermediate, key: key}
}

// FulcioCertificateAuthorities replaces the authority of the library, whose certificates cannot name a workflow.
func (authority *Authority) FulcioCertificateAuthorities() []root.CertificateAuthority {
	return []root.CertificateAuthority{&root.FulcioCertificateAuthority{
		Root: authority.anchor, Intermediates: []*x509.Certificate{authority.intermediate},
		ValidityPeriodStart: time.Now().Add(-time.Hour), ValidityPeriodEnd: time.Now().Add(time.Hour),
	}}
}

// Verifier trusts this authority alone.
func (authority *Authority) Verifier() *trust.Verifier {
	return trust.NewTestVerifier(authority)
}

// Attest signs the statement that a workflow produced content.
func (authority *Authority) Attest(t testing.TB, identity Identity, content []byte) []byte {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	check(t, err)

	certificate := authority.certify(t, identity, key)
	digest := sha256.Sum256(content)

	statement, err := json.Marshal(map[string]any{
		"_type":         "https://in-toto.io/Statement/v1",
		"predicateType": "https://slsa.dev/provenance/v1",
		"predicate":     map[string]any{},
		"subject": []any{map[string]any{
			"name": update.ManifestName, "digest": map[string]string{"sha256": hex.EncodeToString(digest[:])},
		}},
	})

	check(t, err)

	signer, err := signature.LoadDefaultSigner(key)

	check(t, err)

	sealer, err := dsse.NewEnvelopeSigner(&sigdsse.SignerAdapter{SignatureSigner: signer, Pub: key.Public()})

	check(t, err)

	const media = "application/vnd.in-toto+json"

	envelope, err := sealer.SignPayload(context.Background(), media, statement)

	check(t, err)

	proof, err := base64.StdEncoding.DecodeString(envelope.Signatures[0].Sig)

	check(t, err)

	entry, err := authority.GenerateTlogEntry(certificate, envelope, proof, time.Now().Unix(), true)

	check(t, err)

	record := entry.TransparencyLogEntry()

	promise, err := authority.RekorSignPayload(tlog.RekorPayload{
		Body: base64.StdEncoding.EncodeToString(record.CanonicalizedBody), IntegratedTime: record.IntegratedTime,
		LogIndex: record.LogIndex, LogID: hex.EncodeToString(record.LogId.KeyId),
	})

	check(t, err)

	// The library leaves out what only a stored bundle needs.
	record.KindVersion = &protorekor.KindVersion{Kind: "dsse", Version: "0.0.1"}
	record.InclusionPromise = &protorekor.InclusionPromise{SignedEntryTimestamp: promise}

	encoded, err := protojson.Marshal(&protobundle.Bundle{
		MediaType: "application/vnd.dev.sigstore.bundle.v0.3+json",
		VerificationMaterial: &protobundle.VerificationMaterial{
			Content: &protobundle.VerificationMaterial_Certificate{
				Certificate: &protocommon.X509Certificate{RawBytes: certificate.Raw},
			},
			TlogEntries: []*protorekor.TransparencyLogEntry{record},
		},
		Content: &protobundle.Bundle_DsseEnvelope{DsseEnvelope: &protodsse.Envelope{
			Payload: statement, PayloadType: media, Signatures: []*protodsse.Signature{{Sig: proof}},
		}},
	})

	check(t, err)

	return encoded
}

func (authority *Authority) certify(t testing.TB, identity Identity, key *ecdsa.PrivateKey) *x509.Certificate {
	t.Helper()

	subject, err := url.Parse(identity.Subject)

	check(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), URIs: []*url.URL{subject},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(9 * time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}

	for number, value := range map[int]string{
		8: identity.Issuer, 11: identity.Runner, 12: "https://github.com/vontask/runtime", 13: identity.Commit,
		14: identity.Reference, 15: identity.Repository, 17: identity.Owner, 20: identity.Trigger,
	} {
		encoded, err := asn1.MarshalWithParams(value, "utf8")

		check(t, err)

		template.ExtraExtensions = append(template.ExtraExtensions, pkix.Extension{
			Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, number}, Value: encoded,
		})
	}

	raw, err := x509.CreateCertificate(rand.Reader, template, authority.intermediate, key.Public(), authority.key)

	check(t, err)

	certificate, err := x509.ParseCertificate(raw)

	check(t, err)

	return certificate
}

// Describe returns a valid manifest without archives or images.
func Describe(version string) update.Manifest {
	return update.Manifest{
		Format: update.Format, Version: version, Commit: Commit, CreatedAt: time.Now().UTC().Truncate(time.Second),
		Protocol: update.Protocol{Minimum: 3, Maximum: 3}, MinimumSource: "0.0.1-alpha.1",
		Migrations: update.Migrations{Level: 1, Numbers: []int64{1}},
		Archives:   []update.Archive{}, Images: []update.Image{},
	}
}

// Publish writes the manifest and attestation of a genuine release to a directory that update.Folder reads.
func (authority *Authority) Publish(t testing.TB, folder string, manifest update.Manifest) {
	t.Helper()

	directory := filepath.Join(folder, manifest.Version)
	content, err := json.Marshal(manifest)

	check(t, err)
	check(t, os.MkdirAll(directory, 0o755))

	attestation := authority.Attest(t, Genuine(manifest.Version), content)

	check(t, os.WriteFile(filepath.Join(directory, update.ManifestName), content, 0o600))
	check(t, os.WriteFile(filepath.Join(directory, update.BundleName), attestation, 0o600))
}

// Pack writes an archive of programs for one system and adds it to the manifest.
func Pack(t testing.TB, folder string, manifest *update.Manifest, system, machine string, files map[string][]byte) {
	t.Helper()

	name := update.ArchiveName(manifest.Version, system, machine)
	parent := strings.TrimSuffix(strings.TrimSuffix(name, ".zip"), ".tar.gz")
	directory := filepath.Join(folder, manifest.Version)

	content := compress(t, parent, files, system == "windows")

	check(t, os.MkdirAll(directory, 0o755))
	check(t, os.WriteFile(filepath.Join(directory, name), content, 0o600))

	manifest.Archives = append(manifest.Archives, update.Archive{
		Name: name, System: system, Architecture: machine, Size: int64(len(content)), SHA256: update.Digest(content),
	})
}

func compress(t testing.TB, parent string, files map[string][]byte, zipped bool) []byte {
	t.Helper()

	var buffer bytes.Buffer

	if zipped {
		writer := zip.NewWriter(&buffer)

		for _, name := range slices.Sorted(maps.Keys(files)) {
			target, err := writer.Create(parent + "/" + name)

			check(t, err)

			_, err = target.Write(files[name])

			check(t, err)
		}

		check(t, writer.Close())

		return buffer.Bytes()
	}

	stream := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(stream)

	for _, name := range slices.Sorted(maps.Keys(files)) {
		check(t, writer.WriteHeader(&tar.Header{
			Name: parent + "/" + name, Mode: 0o755, Size: int64(len(files[name])), Typeflag: tar.TypeReg,
		}))

		_, err := writer.Write(files[name])

		check(t, err)
	}

	check(t, writer.Close())
	check(t, stream.Close())

	return buffer.Bytes()
}

func check(t testing.TB, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
