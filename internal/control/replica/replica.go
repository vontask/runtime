// Package replica proves to one server of an installation that a request comes from another.
package replica

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
)

const (
	// Header carries the time, a nonce, two identifiers, and one signature for each master key.
	Header = "Runtime-Replica"

	// validity allows for clocks that differ.
	validity = 30 * time.Second
)

// Signer signs requests with keys that belong to one purpose, so that a proof for another is worthless.
type Signer struct {
	purpose string

	masters func() ([][]byte, error)

	mutex sync.Mutex

	// spent holds the signatures accepted recently, so that none works twice.
	spent map[string]time.Time
}

// NewSigner takes a purpose that no other signer has.
func NewSigner(purpose string, masters func() ([][]byte, error)) *Signer {
	return &Signer{purpose: purpose, masters: masters, spent: map[string]time.Time{}}
}

// Sign returns a proof that names two identifiers and works once.
func (signer *Signer) Sign(first uuid.UUID, second uuid.UUID) (string, error) {
	keys, err := signer.derive()

	if err != nil {
		return "", err
	}

	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	content := strings.Join([]string{stamp, rand.Text(), first.String(), second.String()}, " ")
	proof := content

	// While a key is being replaced, the servers may not hold the same ones yet.
	for _, key := range keys {
		proof += " " + hex.EncodeToString(seal(key, content))
	}

	return proof, nil
}

// Verify returns the identifiers that a valid proof names.
func (signer *Signer) Verify(proof string) (uuid.UUID, uuid.UUID, error) {
	const signed = 4

	refused := fault.New(http.StatusUnauthorized, "unauthenticated", "The server's signature is not valid.")
	parts := strings.Split(proof, " ")

	if len(parts) <= signed || len(parts) > signed+16 {
		return uuid.Nil, uuid.Nil, refused
	}

	seconds, err := strconv.ParseInt(parts[0], 10, 64)

	if err != nil || time.Since(time.Unix(seconds, 0)).Abs() > validity {
		return uuid.Nil, uuid.Nil, refused
	}

	keys, err := signer.derive()

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	content := strings.Join(parts[:signed], " ")
	valid := false

	for _, key := range keys {
		for _, signature := range parts[signed:] {
			decoded, err := hex.DecodeString(signature)

			valid = valid || (err == nil && hmac.Equal(decoded, seal(key, content)))
		}
	}

	first, failure := uuid.Parse(parts[2])
	second, err := uuid.Parse(parts[3])

	if !valid || failure != nil || err != nil || !signer.spend(content) {
		return uuid.Nil, uuid.Nil, refused
	}

	return first, second, nil
}

// spend returns false for a signature that was used before. Only valid ones are remembered, and only while they last.
func (signer *Signer) spend(content string) bool {
	signer.mutex.Lock()

	defer signer.mutex.Unlock()

	now := time.Now()

	for known, until := range signer.spent {
		if now.After(until) {
			delete(signer.spent, known)
		}
	}

	if _, used := signer.spent[content]; used {
		return false
	}

	signer.spent[content] = now.Add(2 * validity)

	return true
}

// derive returns a key for this purpose from each master key.
func (signer *Signer) derive() ([][]byte, error) {
	masters, err := signer.masters()

	if err != nil {
		return nil, fmt.Errorf("read master keys: %w", err)
	}

	keys := make([][]byte, len(masters))

	for index, master := range masters {
		keys[index] = seal(master, signer.purpose)
	}

	return keys, nil
}

func seal(key []byte, content string) []byte {
	hash := hmac.New(sha256.New, key)

	hash.Write([]byte(content))

	return hash.Sum(nil)
}
