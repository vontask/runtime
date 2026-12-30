package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

const keyLength = 32

// errSealed hides which check failed. It never carries key material or a value.
var errSealed = errors.New("the stored secret cannot be decrypted with this master key")

// Master wraps the data key of each secret version. An implementation may call an external key service.
type Master interface {
	// Wrap encrypts a data key and authenticates the associated data with it.
	Wrap(ctx context.Context, key []byte, associated []byte) (wrapped []byte, nonce []byte, err error)

	// Unwrap fails unless it receives the associated data that Wrap received.
	Unwrap(ctx context.Context, wrapped []byte, nonce []byte, associated []byte) ([]byte, error)
}

type localMaster struct {
	cipher cipher.AEAD
}

// NewLocal returns a master key held in memory. The key must be 32 bytes.
func NewLocal(key []byte) (Master, error) {
	if len(key) != keyLength {
		return nil, fmt.Errorf("the master key must be %d bytes", keyLength)
	}

	cipher, err := newCipher(key)

	if err != nil {
		return nil, err
	}

	return &localMaster{cipher: cipher}, nil
}

func (master *localMaster) Wrap(_ context.Context, key []byte, associated []byte) ([]byte, []byte, error) {
	nonce := newNonce(master.cipher)

	return master.cipher.Seal(nil, nonce, key, associated), nonce, nil
}

func (master *localMaster) Unwrap(
	_ context.Context,
	wrapped []byte,
	nonce []byte,
	associated []byte,
) ([]byte, error) {
	return openSealed(master.cipher, wrapped, nonce, associated)
}

// envelope is the stored form of one version.
type envelope struct {
	ciphertext []byte

	nonce []byte

	wrapped []byte

	binding []byte
}

// identity places a version where its ciphertext belongs. Moving a row to another place makes it unreadable.
type identity struct {
	workspace uuid.UUID

	secret uuid.UUID

	version int
}

func (identity identity) associate(purpose string) []byte {
	associated := []byte("vontask-runtime:" + purpose + ":")

	associated = append(associated, identity.workspace[:]...)
	associated = append(associated, identity.secret[:]...)

	return binary.BigEndian.AppendUint64(associated, uint64(identity.version))
}

func sealValue(ctx context.Context, master Master, identity identity, value string) (envelope, error) {
	key := make([]byte, keyLength)

	_, _ = rand.Read(key)

	cipher, err := newCipher(key)

	if err != nil {
		return envelope{}, err
	}

	nonce := newNonce(cipher)
	ciphertext := cipher.Seal(nil, nonce, []byte(value), identity.associate("value"))

	wrapped, wrapping, err := master.Wrap(ctx, key, identity.associate("key"))

	if err != nil {
		return envelope{}, fmt.Errorf("wrap data key: %w", err)
	}

	return envelope{ciphertext: ciphertext, nonce: nonce, wrapped: wrapped, binding: wrapping}, nil
}

func openValue(ctx context.Context, master Master, identity identity, sealed envelope) (string, error) {
	key, err := master.Unwrap(ctx, sealed.wrapped, sealed.binding, identity.associate("key"))

	if err != nil {
		return "", fmt.Errorf("unwrap data key: %w", err)
	}

	cipher, err := newCipher(key)

	if err != nil {
		return "", err
	}

	value, err := openSealed(cipher, sealed.ciphertext, sealed.nonce, identity.associate("value"))

	if err != nil {
		return "", err
	}

	return string(value), nil
}

func newCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)

	if err != nil {
		return nil, fmt.Errorf("prepare cipher: %w", err)
	}

	sealer, err := cipher.NewGCM(block)

	if err != nil {
		return nil, fmt.Errorf("prepare cipher: %w", err)
	}

	return sealer, nil
}

func newNonce(cipher cipher.AEAD) []byte {
	nonce := make([]byte, cipher.NonceSize())

	// Read never fails: the runtime stops the process when the system has no randomness.
	_, _ = rand.Read(nonce)

	return nonce
}

// openSealed checks the nonce first because the cipher panics on a wrong length.
func openSealed(cipher cipher.AEAD, sealed []byte, nonce []byte, associated []byte) ([]byte, error) {
	if len(nonce) != cipher.NonceSize() {
		return nil, errSealed
	}

	content, err := cipher.Open(nil, nonce, sealed, associated)

	if err != nil {
		return nil, errSealed
	}

	return content, nil
}
