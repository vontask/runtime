package extension

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
)

const signatureAlgorithm = "ed25519"

// Signature is the signature.json document of a signed package.
type Signature struct {
	Algorithm string `json:"algorithm"`
	Signature string `json:"signature"`

	KeyID     string `json:"keyId"`
	PublicKey string `json:"publicKey"`
}

// NewKeyPair generates an Ed25519 key pair from random.
func NewKeyPair(random io.Reader) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	if random == nil {
		return nil, nil, errors.New("random source is required")
	}

	public, private, err := ed25519.GenerateKey(random)

	if err != nil {
		return nil, nil, fmt.Errorf("generate key pair: %w", err)
	}

	return public, private, nil
}

// GenerateKeyPair generates an Ed25519 key pair from the system random source.
func GenerateKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return NewKeyPair(rand.Reader)
}

// KeyID derives the key identifier from the raw 32-byte public key.
func KeyID(public ed25519.PublicKey) string {
	sum := sha256.Sum256(public)

	return hex.EncodeToString(sum[:])
}

// SigningPayload returns the canonical bytes signed by a publisher key.
// It lists every package file except signature.json in path order as "digest  path\n".
func SigningPayload(files []File) []byte {
	paths := make([]File, 0, len(files))

	for _, file := range files {
		if file.Path == SignaturePath {
			continue
		}

		paths = append(paths, file)
	}

	slices.SortFunc(paths, func(left, right File) int {
		return strings.Compare(left.Path, right.Path)
	})

	var payload bytes.Buffer

	for _, file := range paths {
		sum := sha256.Sum256(file.Data)

		payload.WriteString(hex.EncodeToString(sum[:]))
		payload.WriteString("  ")
		payload.WriteString(file.Path)
		payload.WriteString("\n")
	}

	return payload.Bytes()
}

// SignFiles signs the sorted path and digest list of files with an Ed25519 private key.
func SignFiles(files []File, private ed25519.PrivateKey) (Signature, error) {
	if len(private) != ed25519.PrivateKeySize {
		return Signature{}, errors.New("private key must be an Ed25519 private key")
	}

	public := private.Public().(ed25519.PublicKey)
	payload := SigningPayload(files)
	raw := ed25519.Sign(private, payload)

	return Signature{
		Algorithm: signatureAlgorithm,
		Signature: base64.StdEncoding.EncodeToString(raw),
		KeyID:     KeyID(public),
		PublicKey: base64.StdEncoding.EncodeToString(public),
	}, nil
}

// VerifySignature checks that signature names the key ID of its public key and signs files.
func VerifySignature(files []File, signature Signature) error {
	if signature.Algorithm != signatureAlgorithm {
		return &ValidationError{Problems: []Problem{{Path: "/signature/algorithm", Message: `must be "ed25519"`}}}
	}

	public, err := base64.StdEncoding.DecodeString(signature.PublicKey)

	if err != nil || len(public) != ed25519.PublicKeySize {
		return &ValidationError{Problems: []Problem{{Path: "/signature/publicKey", Message: "must be a base64 Ed25519 public key"}}}
	}

	raw, err := base64.StdEncoding.DecodeString(signature.Signature)

	if err != nil || len(raw) != ed25519.SignatureSize {
		return &ValidationError{Problems: []Problem{{Path: "/signature/signature", Message: "must be a base64 Ed25519 signature"}}}
	}

	if signature.KeyID != KeyID(ed25519.PublicKey(public)) {
		return &ValidationError{Problems: []Problem{{Path: "/signature/keyId", Message: "does not match the public key"}}}
	}

	if !ed25519.Verify(ed25519.PublicKey(public), SigningPayload(files), raw) {
		return &ValidationError{Problems: []Problem{{Path: "/signature/signature", Message: "does not match the package contents"}}}
	}

	return nil
}

func parseSignature(data []byte) (*Signature, error) {
	node, problems, err := parseJSON(data)

	if err != nil {
		return nil, &ValidationError{Problems: []Problem{{Path: "/signature", Message: "invalid JSON: " + err.Error()}}}
	}

	var signature Signature

	decodeNode(node, reflect.ValueOf(&signature).Elem(), "/signature", &problems)

	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}

	return &signature, nil
}

// SignArchive verifies archive, replaces any signature with a new one, and returns a deterministic signed archive.
func SignArchive(data []byte, private ed25519.PrivateKey) ([]byte, error) {
	archive, err := OpenArchive(data)

	if err != nil {
		return nil, err
	}

	files := make([]File, 0, len(archive.Files))

	for _, file := range archive.Files {
		if file.Path == SignaturePath {
			continue
		}

		files = append(files, file)
	}

	signature, err := SignFiles(files, private)

	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(signature)

	if err != nil {
		return nil, fmt.Errorf("encode signature: %w", err)
	}

	files = append(files, File{Path: SignaturePath, Data: encoded})

	return BuildArchive(files)
}

// VerifyTrusted checks that archive carries a valid signature from the given trusted public key.
func VerifyTrusted(archive *Archive, public ed25519.PublicKey) error {
	if archive.Signature == nil {
		return errors.New("the package is not signed")
	}

	raw, err := base64.StdEncoding.DecodeString(archive.Signature.PublicKey)

	if err != nil || !bytes.Equal(raw, public) {
		return fmt.Errorf("the package was signed by key %s, not by the trusted key %s", archive.Signature.KeyID, KeyID(public))
	}

	return nil
}

// EncodePrivateKey returns a PKCS #8 PEM encoding of an Ed25519 private key.
func EncodePrivateKey(private ed25519.PrivateKey) ([]byte, error) {
	if len(private) != ed25519.PrivateKeySize {
		return nil, errors.New("private key must be an Ed25519 private key")
	}

	der, err := x509.MarshalPKCS8PrivateKey(private)

	if err != nil {
		return nil, fmt.Errorf("encode private key: %w", err)
	}

	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ParsePrivateKey reads a PKCS #8 PEM private key or a base64 raw Ed25519 seed.
func ParsePrivateKey(data []byte) (ed25519.PrivateKey, error) {
	trimmed := bytes.TrimSpace(data)

	if block, _ := pem.Decode(trimmed); block != nil {
		if block.Type != "PRIVATE KEY" {
			return nil, errors.New("private key PEM block must have type PRIVATE KEY")
		}

		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)

		if err != nil {
			return nil, errors.New("private key is not a valid PKCS #8 Ed25519 key")
		}

		private, ok := parsed.(ed25519.PrivateKey)

		if !ok || len(private) != ed25519.PrivateKeySize {
			return nil, errors.New("private key is not an Ed25519 key")
		}

		return private, nil
	}

	decoded, err := base64.StdEncoding.DecodeString(string(trimmed))

	if err != nil {
		return nil, errors.New("private key must be PKCS #8 PEM or base64 raw Ed25519 key bytes")
	}

	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	default:
		return nil, errors.New("base64 private key has the wrong length")
	}
}

// EncodePublicKey returns a SubjectPublicKeyInfo PEM encoding of an Ed25519 public key.
func EncodePublicKey(public ed25519.PublicKey) ([]byte, error) {
	if len(public) != ed25519.PublicKeySize {
		return nil, errors.New("public key must be an Ed25519 public key")
	}

	der, err := x509.MarshalPKIXPublicKey(public)

	if err != nil {
		return nil, fmt.Errorf("encode public key: %w", err)
	}

	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ParsePublicKey reads a SubjectPublicKeyInfo PEM public key, a base64 raw key, or a hex key ID is not accepted.
func ParsePublicKey(data []byte) (ed25519.PublicKey, error) {
	trimmed := bytes.TrimSpace(data)

	if block, _ := pem.Decode(trimmed); block != nil {
		if block.Type != "PUBLIC KEY" {
			return nil, errors.New("public key PEM block must have type PUBLIC KEY")
		}

		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)

		if err != nil {
			return nil, errors.New("public key is not a valid PKIX Ed25519 key")
		}

		public, ok := parsed.(ed25519.PublicKey)

		if !ok || len(public) != ed25519.PublicKeySize {
			return nil, errors.New("public key is not an Ed25519 key")
		}

		return public, nil
	}

	decoded, err := base64.StdEncoding.DecodeString(string(trimmed))

	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, errors.New("public key must be PKIX PEM or a base64 raw Ed25519 public key")
	}

	return ed25519.PublicKey(decoded), nil
}
