package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"time"
)

const (
	stepSeconds = 30

	secretLength = 20

	codeModulus = 1_000_000
)

var base = base32.StdEncoding.WithPadding(base32.NoPadding)

// mint returns a key for an authenticator app. Its parameters are the only ones that every app supports.
func mint() string {
	secret := make([]byte, secretLength)

	_, _ = rand.Read(secret)

	return base.EncodeToString(secret)
}

// describe returns the address that an app reads from a QR code.
func describe(issuer string, account string, secret string) string {
	label := url.PathEscape(issuer + ":" + account)

	return "otpauth://totp/" + label + "?secret=" + secret + "&issuer=" + url.QueryEscape(issuer)
}

// match returns the time step whose code this is, or zero. It accepts one step either way because clocks differ. The
// caller must refuse a step that was already used.
func match(secret string, code string, moment time.Time) (int64, error) {
	key, err := base.DecodeString(secret)

	if err != nil {
		return 0, fmt.Errorf("decode authenticator key: %w", err)
	}

	current := moment.Unix() / stepSeconds
	found := int64(0)

	for step := current - 1; step <= current+1; step++ {
		if subtle.ConstantTimeCompare([]byte(generate(key, step)), []byte(code)) == 1 {
			found = step
		}
	}

	return found, nil
}

// generate implements RFC 6238 with SHA-1 and six digits.
func generate(key []byte, step int64) string {
	mac := hmac.New(sha1.New, key)

	_ = binary.Write(mac, binary.BigEndian, step)

	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	number := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff

	return fmt.Sprintf("%06d", number%codeModulus)
}
