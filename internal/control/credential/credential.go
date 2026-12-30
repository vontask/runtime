// Package credential creates opaque bearer values and the digests stored in their place.
package credential

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
)

const (
	PrefixToken = "vtr_"

	PrefixAgent = "vta_"

	PrefixEnrolment = "vte_"
)

// Generate returns a value with 256 random bits and its digest. Only the digest may be stored.
func Generate(prefix string) (string, []byte) {
	random := make([]byte, 32)

	// Read never fails: the runtime aborts when the system's random source is unavailable.
	_, _ = rand.Read(random)

	value := prefix + base64.RawURLEncoding.EncodeToString(random)

	return value, Digest(value)
}

// Digest returns the stored form. A fast hash is sufficient because the values are random.
func Digest(value string) []byte {
	sum := sha256.Sum256([]byte(value))

	return sum[:]
}
