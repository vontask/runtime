package extension_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func testKeyPair(t *testing.T, seedByte byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()

	seed := bytes.Repeat([]byte{seedByte}, ed25519.SeedSize)
	public, private, err := extension.NewKeyPair(bytes.NewReader(seed))

	if err != nil {
		t.Fatal(err)
	}

	return public, private
}

func TestKeyEncodingRoundTrips(t *testing.T) {
	public, private := testKeyPair(t, 7)

	privatePEM, err := extension.EncodePrivateKey(private)

	if err != nil {
		t.Fatal(err)
	}

	parsedPrivate, err := extension.ParsePrivateKey(privatePEM)

	if err != nil || !bytes.Equal(parsedPrivate, private) {
		t.Fatalf("private round trip: %v", err)
	}

	rawSeed, err := extension.ParsePrivateKey([]byte(base64.StdEncoding.EncodeToString(private.Seed())))

	if err != nil || !bytes.Equal(rawSeed, private) {
		t.Errorf("seed round trip: %v", err)
	}

	publicPEM, err := extension.EncodePublicKey(public)

	if err != nil {
		t.Fatal(err)
	}

	parsedPublic, err := extension.ParsePublicKey(publicPEM)

	if err != nil || !bytes.Equal(parsedPublic, public) {
		t.Fatalf("public round trip: %v", err)
	}

	rawPublic, err := extension.ParsePublicKey([]byte(base64.StdEncoding.EncodeToString(public)))

	if err != nil || !bytes.Equal(rawPublic, public) {
		t.Errorf("raw public round trip: %v", err)
	}

	otherPublic, _ := testKeyPair(t, 8)

	if len(extension.KeyID(public)) != 64 || extension.KeyID(public) == extension.KeyID(otherPublic) {
		t.Error("key id is not derived uniquely from the public key")
	}

	if _, err := extension.ParsePrivateKey([]byte("not-a-key-secret-material")); err == nil || strings.Contains(err.Error(), "not-a-key") {
		t.Errorf("bad private key error: %v", err)
	}

	if _, err := extension.ParsePublicKey([]byte("bad")); err == nil {
		t.Error("bad public key accepted")
	}
}

func TestSignatureCoversPathsAndContents(t *testing.T) {
	public, private := testKeyPair(t, 21)
	files := []extension.File{
		{Path: "b.txt", Data: []byte("beta")},
		{Path: "a.txt", Data: []byte("alpha")},
		{Path: extension.SignaturePath, Data: []byte("ignored")},
	}

	signature, err := extension.SignFiles(files, private)

	if err != nil {
		t.Fatal(err)
	}

	if signature.KeyID != extension.KeyID(public) || signature.Algorithm != "ed25519" {
		t.Errorf("signature metadata: %+v", signature)
	}

	if err := extension.VerifySignature(files, signature); err != nil {
		t.Fatalf("verify: %v", err)
	}

	reordered := []extension.File{files[1], files[0]}

	if err := extension.VerifySignature(reordered, signature); err != nil {
		t.Errorf("order changed verification: %v", err)
	}

	altered := []extension.File{{Path: "a.txt", Data: []byte("changed")}, files[0]}

	if err := extension.VerifySignature(altered, signature); err == nil {
		t.Error("altered content verified")
	}

	renamed := []extension.File{{Path: "c.txt", Data: []byte("alpha")}, files[0]}

	if err := extension.VerifySignature(renamed, signature); err == nil {
		t.Error("renamed content verified")
	}

	_, otherPrivate := testKeyPair(t, 22)
	otherSignature, err := extension.SignFiles(files, otherPrivate)

	if err != nil {
		t.Fatal(err)
	}

	otherSignature.KeyID = signature.KeyID
	otherSignature.PublicKey = signature.PublicKey

	if err := extension.VerifySignature(files, otherSignature); err == nil {
		t.Error("signature from another key verified")
	}

	if err := extension.VerifySignature(files, extension.Signature{}); err == nil {
		t.Error("empty signature verified")
	}

	payload := extension.SigningPayload(files)

	if !strings.Contains(string(payload), "  a.txt\n") || !strings.Contains(string(payload), "  b.txt\n") ||
		strings.Index(string(payload), "a.txt") > strings.Index(string(payload), "b.txt") {
		t.Errorf("payload = %q", payload)
	}

	if strings.Contains(string(payload), extension.SignaturePath) {
		t.Error("signature.json is part of its own payload")
	}

	if _, err := extension.SignFiles(files, make(ed25519.PrivateKey, 3)); err == nil {
		t.Error("short private key accepted")
	}
}

func TestSignArchiveIsDeterministicAndTrusted(t *testing.T) {
	public, private := testKeyPair(t, 33)
	otherPublic, _ := testKeyPair(t, 34)
	unsigned := signedThemeArchive(t)

	if _, err := extension.OpenArchive(unsigned); err != nil {
		t.Fatal(err)
	}

	first, err := extension.SignArchive(unsigned, private)

	if err != nil {
		t.Fatal(err)
	}

	second, err := extension.SignArchive(unsigned, private)

	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(first, second) {
		t.Error("signing is not deterministic")
	}

	archive, err := extension.OpenArchive(first)

	if err != nil {
		t.Fatal(err)
	}

	if archive.Signature == nil || archive.Signature.KeyID != extension.KeyID(public) {
		t.Fatalf("signature = %+v", archive.Signature)
	}

	if err := extension.VerifyTrusted(archive, public); err != nil {
		t.Errorf("trusted verification: %v", err)
	}

	if err := extension.VerifyTrusted(archive, otherPublic); err == nil ||
		!strings.Contains(err.Error(), extension.KeyID(otherPublic)) {
		t.Errorf("wrong trusted key: %v", err)
	}

	unsignedArchive, err := extension.OpenArchive(unsigned)

	if err != nil {
		t.Fatal(err)
	}

	if err := extension.VerifyTrusted(unsignedArchive, public); err == nil {
		t.Error("unsigned package trusted")
	}
}
