// Package recovery defines the backups of the control plane itself: their layout, encryption, and verification. It needs
// no running control plane, so a backup can be read on a machine that has nothing but this program.
package recovery

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// Format is the version of the layout that this program writes and the newest that it reads.
	Format = 1

	// SeedSize is the length of the secret from which a Signer derives its keys.
	SeedSize = 32

	// domain separates these signatures from any other use of the key.
	domain = "vontask-runtime-recovery-manifest-1\n"
)

// Kind says what an object of a backup holds.
type Kind string

const (
	KindDatabase Kind = "database"

	KindContents Kind = "contents"

	KindAsset Kind = "asset"
)

var (
	// ErrSignature reports a manifest that was altered, or that another installation signed.
	ErrSignature = errors.New("the manifest of the backup is not authentic")

	// ErrFormat reports a backup that this version cannot read.
	ErrFormat = errors.New("the backup has a newer format than this version reads")

	manifestPattern = regexp.MustCompile(`^([0-9a-f-]{36})/backups/([0-9a-f-]{36})\.json$`)
)

// Object is one encrypted file. Size and Digest describe the encrypted bytes, so that anybody can check them.
type Object struct {
	Key string `json:"key"`

	Kind Kind `json:"kind"`

	Size int64 `json:"size"`

	// Digest is a SHA-256 digest in hexadecimal.
	Digest string `json:"digest"`
}

// Manifest lists everything that belongs to a backup. It is written last, so a backup without one never finished.
type Manifest struct {
	Format int `json:"format"`

	ID uuid.UUID `json:"id"`

	Installation uuid.UUID `json:"installation"`

	CreatedAt time.Time `json:"createdAt"`

	// Version is that of the server that made the backup.
	Version string `json:"version"`

	// Migrations are those that the database had.
	Migrations []int64 `json:"migrations"`

	Recipients []string `json:"recipients"`

	Objects []Object `json:"objects"`

	// Signer is the key that vouched for the manifest. It is set when a manifest is read and is not part of it.
	Signer string `json:"-"`
}

// signed is the stored form. The manifest stays encoded, so that the signature covers exact bytes.
type signed struct {
	Manifest []byte `json:"manifest"`

	Signer string `json:"signer"`

	Signature []byte `json:"signature"`
}

// Size returns the space that all objects of the backup take, including those it shares with others.
func (manifest Manifest) Size() int64 {
	var size int64

	for _, object := range manifest.Objects {
		size += object.Size
	}

	return size
}

// Find returns the only object of a kind.
func (manifest Manifest) Find(kind Kind) (Object, error) {
	for _, object := range manifest.Objects {
		if object.Kind == kind {
			return object, nil
		}
	}

	return Object{}, fmt.Errorf("the backup has no %s", kind)
}

// Signer vouches for manifests and names objects. Its keys never leave the server, except inside an encrypted backup.
type Signer struct {
	private ed25519.PrivateKey

	naming []byte
}

// NewSigner derives the keys from a random seed of SeedSize bytes.
func NewSigner(seed []byte) (*Signer, error) {
	if len(seed) != SeedSize {
		return nil, fmt.Errorf("the seed of a signer has %d bytes, expected %d", len(seed), SeedSize)
	}

	return &Signer{private: ed25519.NewKeyFromSeed(derive(seed, "signing")), naming: derive(seed, "naming")}, nil
}

func derive(secret []byte, purpose string) []byte {
	mac := hmac.New(sha256.New, secret)

	mac.Write([]byte(purpose))

	return mac.Sum(nil)
}

// Public returns the key that checks this signer's manifests.
func (signer *Signer) Public() string {
	return hex.EncodeToString(signer.private.Public().(ed25519.PublicKey))
}

// Name returns what identifies content at a destination without revealing its digest. It depends on the recipients,
// because content that was encrypted for others cannot be reused.
func (signer *Signer) Name(digest string, recipients []string) string {
	sorted := slices.Sorted(slices.Values(recipients))

	return hex.EncodeToString(derive(signer.naming, strings.Join(sorted, ",")+"\n"+digest))
}

// Sign returns the stored form of a manifest.
func (signer *Signer) Sign(manifest Manifest) ([]byte, error) {
	encoded, err := json.Marshal(manifest)

	if err != nil {
		return nil, fmt.Errorf("encode manifest: %w", err)
	}

	stored, err := json.Marshal(signed{
		Manifest: encoded, Signer: signer.Public(), Signature: ed25519.Sign(signer.private, append([]byte(domain), encoded...)),
	})

	if err != nil {
		return nil, fmt.Errorf("encode manifest: %w", err)
	}

	return stored, nil
}

// Parse checks the stored form of the manifest at a key. An empty trusted key accepts any signer, whose key the caller
// then has to compare.
func Parse(key string, content []byte, trusted string) (Manifest, error) {
	var stored signed
	var manifest Manifest

	if err := json.Unmarshal(content, &stored); err != nil {
		return Manifest{}, ErrSignature
	}

	public, err := hex.DecodeString(stored.Signer)

	if err != nil || len(public) != ed25519.PublicKeySize || (trusted != "" && !strings.EqualFold(trusted, stored.Signer)) {
		return Manifest{}, ErrSignature
	}

	if !ed25519.Verify(public, append([]byte(domain), stored.Manifest...), stored.Signature) {
		return Manifest{}, ErrSignature
	}

	if err := json.Unmarshal(stored.Manifest, &manifest); err != nil {
		return Manifest{}, ErrSignature
	}

	if manifest.Format > Format {
		return Manifest{}, ErrFormat
	}

	if key != ManifestKey(manifest.Installation, manifest.ID) {
		return Manifest{}, ErrSignature
	}

	// Retention deletes what a manifest names, so none may name anything outside its own installation.
	for _, object := range manifest.Objects {
		if path.Clean(object.Key) != object.Key || !strings.HasPrefix(object.Key, manifest.Installation.String()+"/") {
			return Manifest{}, ErrSignature
		}
	}

	manifest.Signer = strings.ToLower(stored.Signer)

	return manifest, nil
}

// ManifestKey returns the key of a manifest.
func ManifestKey(installation uuid.UUID, backup uuid.UUID) string {
	return backupKey(installation, backup, ".json")
}

// DatabaseKey returns the key of the encrypted copy of the database.
func DatabaseKey(installation uuid.UUID, backup uuid.UUID) string {
	return backupKey(installation, backup, ".database.age")
}

// ContentsKey returns the key of the encrypted Contents.
func ContentsKey(installation uuid.UUID, backup uuid.UUID) string {
	return backupKey(installation, backup, ".contents.age")
}

// The last element of every key is unique, because a store may stage an upload under it alone.
func backupKey(installation uuid.UUID, backup uuid.UUID, suffix string) string {
	return path.Join(installation.String(), "backups", backup.String()+suffix)
}

// AssetKey returns a new key for content with a name. A later upload of the same content gets another key, so that it
// never replaces an object that an older backup refers to.
func AssetKey(installation uuid.UUID, name string) (string, error) {
	id, err := uuid.NewV7()

	if err != nil {
		return "", fmt.Errorf("create object ID: %w", err)
	}

	return path.Join(installation.String(), "assets", name[:2], name+"."+id.String()), nil
}

// NameOf returns the name inside an asset's key.
func NameOf(key string) string {
	name, _, _ := strings.Cut(path.Base(key), ".")

	return name
}
