package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	saltLength = 16

	keyLength = 32

	memoryKiB = 46 * 1024

	hashPasses = 1

	hashThreads = 1
)

// hashing bounds the memory that concurrent sign-ins can use.
var hashing = make(chan struct{}, 4)

// decoy gives an unknown email address the same cost as a wrong password.
const decoy = "$argon2id$v=19$m=47104,t=1,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// Hash returns an encoded argon2id hash.
func Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLength)

	_, _ = rand.Read(salt)

	key, err := derive(ctx, password, salt)

	if err != nil {
		return "", err
	}

	encoding := base64.RawStdEncoding

	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memoryKiB, hashPasses, hashThreads,
		encoding.EncodeToString(salt), encoding.EncodeToString(key),
	), nil
}

func verify(ctx context.Context, password string, encoded string) (bool, error) {
	prefix := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$", argon2.Version, memoryKiB, hashPasses, hashThreads)

	// Changing the cost needs a migration path for hashes stored with the earlier parameters.
	remainder, known := strings.CutPrefix(encoded, prefix)

	if !known {
		return false, errors.New("unsupported password hash parameters")
	}

	first, second, _ := strings.Cut(remainder, "$")
	salt, invalid := base64.RawStdEncoding.DecodeString(first)
	expected, malformed := base64.RawStdEncoding.DecodeString(second)

	if invalid != nil || malformed != nil || len(expected) != keyLength {
		return false, errors.New("malformed password hash")
	}

	actual, err := derive(ctx, password, salt)

	if err != nil {
		return false, err
	}

	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

func derive(ctx context.Context, password string, salt []byte) ([]byte, error) {
	select {
	case hashing <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	defer func() {
		<-hashing
	}()

	return argon2.IDKey([]byte(password), salt, hashPasses, memoryKiB, hashThreads, keyLength), nil
}
