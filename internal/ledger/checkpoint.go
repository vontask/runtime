package ledger

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Algorithm names the signature scheme.
const Algorithm = "Ed25519"

const (
	// PurposeHead states that a chain had a hash at a sequence.
	PurposeHead = "head"

	// PurposePrune states that Runtime removed every record up to a sequence. Only it can replace a chain's beginning.
	PurposePrune = "prune"

	// PurposeRetention states how many days, held in Sequence, an administrator chose to keep records.
	PurposeRetention = "retention"

	// PurposeExport states the digest of an export and, in Sequence, how many records it holds.
	PurposeExport = "export"

	// PurposeRestart states the digest of a chain's history and the sequence its newest segment follows.
	PurposeRestart = "restart"

	// PurposeEndorse states in Hash an earlier public key whose signatures the signing key vouches for.
	PurposeEndorse = "endorse"

	// PurposeSucceed states in Hash the public key that replaces the signing key.
	PurposeSucceed = "succeed"

	// PurposePolicy states in Hash the digest of the policy bundle whose version is Sequence, for the agent that Chain
	// names.
	PurposePolicy = "policy"
)

const (
	context = "vontask-runtime:audit:1"

	derivation = "vontask-runtime:audit-signing:1"

	// instant keeps microseconds, the precision PostgreSQL stores.
	instant = "2006-01-02T15:04:05.000000Z"
)

// Checkpoint is a signed statement. The purpose is signed too, so one kind can never stand in for another.
type Checkpoint struct {
	Purpose string `json:"purpose"`

	Chain string `json:"chain"`

	Sequence int64 `json:"sequence"`

	Hash Hash `json:"hash"`

	At time.Time `json:"at"`

	KeyID string `json:"keyId"`

	Signature []byte `json:"signature"`
}

// Link returns the position the checkpoint describes.
func (checkpoint Checkpoint) Link() Link {
	return Link{Sequence: checkpoint.Sequence, Hash: checkpoint.Hash}
}

func (checkpoint Checkpoint) message() []byte {
	return []byte(strings.Join([]string{
		context,
		checkpoint.Purpose,
		checkpoint.KeyID,
		checkpoint.Chain,
		strconv.FormatInt(checkpoint.Sequence, 10),
		checkpoint.Hash.String(),
		Format(checkpoint.At),
	}, "\n"))
}

// Format returns the canonical form of a time.
func Format(at time.Time) string {
	return at.UTC().Format(instant)
}

// Key verifies signatures.
type Key struct {
	ID string

	public ed25519.PublicKey
}

// newKey copies the key, because its argument may be part of a statement that is still being read.
func newKey(content []byte) Key {
	public := ed25519.PublicKey(bytes.Clone(content))
	digest := sha256.Sum256(public)

	return Key{ID: hex.EncodeToString(digest[:8]), public: public}
}

// Parse reads a public key encoded as base64.
func Parse(text string) (Key, error) {
	content, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))

	if err != nil || len(content) != ed25519.PublicKeySize {
		return Key{}, fmt.Errorf("the public key must be %d bytes encoded as base64", ed25519.PublicKeySize)
	}

	return newKey(content), nil
}

// Bytes returns the encoded public key.
func (key Key) Bytes() []byte {
	return key.public
}

// Accepts reports whether the key signed the checkpoint for this purpose and chain.
func (key Key) Accepts(checkpoint Checkpoint, purpose string, chain string) bool {
	return checkpoint.Purpose == purpose && checkpoint.Chain == chain && checkpoint.KeyID == key.ID &&
		ed25519.Verify(key.public, checkpoint.message(), checkpoint.Signature)
}

// Keys accepts what any one of them signed.
type Keys []Key

// Accepts reports whether one of the keys signed the checkpoint for this purpose and chain.
func (keys Keys) Accepts(checkpoint Checkpoint, purpose string, chain string) bool {
	return slices.ContainsFunc(keys, func(key Key) bool {
		return key.Accepts(checkpoint, purpose, chain)
	})
}

// Extend adds every key that one of the keys vouches for, directly or through another. The purpose decides whether that
// leads to earlier keys or later ones.
func (keys Keys) Extend(statements []Checkpoint, purpose string) Keys {
	extended := slices.Clone(keys)

	// Every pass adds a key or ends the search.
	for grown := true; grown; {
		grown = false

		for _, statement := range statements {
			named := newKey(statement.Hash[:])

			known := slices.ContainsFunc(extended, func(key Key) bool {
				return key.ID == named.ID
			})

			if !known && extended.Accepts(statement, purpose, Installation) {
				extended = append(extended, named)
				grown = true
			}
		}
	}

	return extended
}

// Signer holds the private key. It never leaves the process.
type Signer struct {
	private ed25519.PrivateKey

	key Key
}

// NewSigner derives the signing key from the installation's master key, so the database never holds it.
func NewSigner(master []byte) (*Signer, error) {
	if len(master) < ed25519.SeedSize {
		return nil, errors.New("the master key is too short to derive the audit signing key")
	}

	seed, err := hkdf.Key(sha256.New, master, nil, derivation, ed25519.SeedSize)

	if err != nil {
		return nil, fmt.Errorf("derive audit signing key: %w", err)
	}

	private := ed25519.NewKeyFromSeed(seed)

	return &Signer{private: private, key: newKey(private.Public().(ed25519.PublicKey))}, nil
}

// Key returns the public half.
func (signer *Signer) Key() Key {
	return signer.key
}

// Name makes a statement about another public key.
func (signer *Signer) Name(purpose string, key Key, at time.Time) Checkpoint {
	return signer.Sign(purpose, Installation, Link{Hash: Hash(key.public)}, at)
}

// Sign states that the link had this meaning for the chain at this time.
func (signer *Signer) Sign(purpose string, chain string, link Link, at time.Time) Checkpoint {
	checkpoint := Checkpoint{
		Purpose:  purpose,
		Chain:    chain,
		Sequence: link.Sequence,
		Hash:     link.Hash,
		At:       at.UTC().Truncate(time.Microsecond),
		KeyID:    signer.key.ID,
	}

	checkpoint.Signature = ed25519.Sign(signer.private, checkpoint.message())

	return checkpoint
}
