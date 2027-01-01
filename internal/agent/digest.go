package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path/filepath"
)

// secret returns the key for digests of content with credentials. It never leaves the machine, so such a digest
// identifies equal content here and lets nobody confirm a guess.
func (agent *Agent) secret() ([]byte, error) {
	var key []byte

	location := filepath.Join(agent.settings.Directory, "digest.json")
	err := readRecord(location, &key)

	if err == nil && len(key) == sha256.Size {
		return key, nil
	}

	// A new key only makes the control plane treat such files as changed.
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errCorrupt) {
		return nil, err
	}

	key = make([]byte, sha256.Size)

	_, _ = rand.Read(key)

	return key, writeRecord(location, key)
}

func signContent(key []byte, content []byte) string {
	code := hmac.New(sha256.New, key)

	_, _ = code.Write(content)

	return hex.EncodeToString(code.Sum(nil))
}
