package webhooks

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The headers and the signature follow the Standard Webhooks specification, so receivers can use its libraries.
const (
	headerID = "webhook-id"

	headerTimestamp = "webhook-timestamp"

	headerSignature = "webhook-signature"

	secretPrefix = "whsec_"

	secretLength = 32
)

func generateSecret() string {
	content := make([]byte, secretLength)

	// crypto/rand ends the process instead of returning an error.
	_, _ = rand.Read(content)

	return secretPrefix + base64.StdEncoding.EncodeToString(content)
}

// signMessage returns the headers of one attempt. Every secret adds a signature, so a receiver that knows any of them
// can verify the message.
func signMessage(id string, content []byte, secrets []string, now time.Time) (http.Header, error) {
	timestamp := strconv.FormatInt(now.Unix(), 10)
	signatures := make([]string, len(secrets))

	for index, secret := range secrets {
		key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, secretPrefix))

		if err != nil {
			return nil, errors.New("a signing secret is malformed")
		}

		digest := hmac.New(sha256.New, key)

		digest.Write([]byte(id + "." + timestamp + "."))
		digest.Write(content)

		signatures[index] = "v1," + base64.StdEncoding.EncodeToString(digest.Sum(nil))
	}

	header := http.Header{}

	header.Set("Content-Type", "application/json")
	header.Set(headerID, id)
	header.Set(headerTimestamp, timestamp)
	header.Set(headerSignature, strings.Join(signatures, " "))

	return header, nil
}
