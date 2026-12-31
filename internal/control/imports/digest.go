package imports

import (
	"bytes"
	"crypto/md5" //nolint:gosec // DVC names its objects by MD5. SHA-256 is what Runtime relies on.
	"encoding"
	"encoding/hex"
	"fmt"
	"hash"
)

const (
	// formatPlain and formatLegacy name how Go saves the states. A server that does not know a format starts again.
	formatPlain = "go-md5"

	formatLegacy = "go-md5-dos2unix"

	// window is the size of the pieces in which DVC 2 converted line endings. It left a pair alone that two share.
	window = 1 << 20
)

// digest calculates the MD5 of a file as DVC did. DVC 2 converted CRLF to LF in what it took for text.
type digest struct {
	plain hash.Hash

	// converted is nil unless DVC 2 may have written the pointer.
	converted hash.Hash

	// held says that a carriage return waits for what follows it.
	held bool

	offset int64
}

func newDigest(legacy bool) *digest {
	digest := &digest{plain: md5.New()} //nolint:gosec // See the import.

	if legacy {
		digest.converted = md5.New() //nolint:gosec // See the import.
	}

	return digest
}

func (digest *digest) Write(content []byte) (int, error) {
	count := len(content)

	_, _ = digest.plain.Write(content)

	if digest.converted == nil {
		digest.offset += int64(count)

		return count, nil
	}

	for len(content) > 0 {
		room := window - digest.offset%window
		piece := content[:min(int64(len(content)), room)]

		digest.offset += int64(len(piece))
		content = content[len(piece):]

		digest.convert(piece, int64(len(piece)) == room)
	}

	return count, nil
}

// convert adds a piece of one window. Last says that the window ends with it.
func (digest *digest) convert(piece []byte, last bool) {
	if digest.held && piece[0] != '\n' {
		digest.release()
	}

	digest.held = false

	if piece[len(piece)-1] == '\r' && !last {
		digest.held = true
		piece = piece[:len(piece)-1]
	}

	for {
		index := bytes.Index(piece, []byte("\r\n"))

		if index < 0 {
			break
		}

		_, _ = digest.converted.Write(piece[:index])

		piece = piece[index+1:]
	}

	_, _ = digest.converted.Write(piece)
}

func (digest *digest) release() {
	_, _ = digest.converted.Write([]byte{'\r'})
}

// matches compares the content with a pointer, and reports whether only the converted content is equal.
func (digest *digest) matches(expected string) (bool, bool) {
	if hex.EncodeToString(digest.plain.Sum(nil)) == expected {
		return true, false
	}

	if digest.converted == nil {
		return false, false
	}

	if digest.held {
		digest.release()

		digest.held = false
	}

	equal := hex.EncodeToString(digest.converted.Sum(nil)) == expected

	return equal, equal
}

// save returns the state and its format. Parts end with a window, except for the last, so nothing is held between them.
func (digest *digest) save() ([]byte, string, error) {
	state, err := digest.plain.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return nil, "", fmt.Errorf("save digest: %w", err)
	}

	if digest.converted == nil {
		return state, formatPlain, nil
	}

	second, err := digest.converted.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return nil, "", fmt.Errorf("save digest: %w", err)
	}

	state = append(state, second...)

	// The end of the file may follow a lone carriage return, which the last state must not lose.
	if digest.held {
		state = append(state, '\r')
	}

	return state, formatLegacy, nil
}

// restore continues from a saved state, or returns nil when it does not fit.
func restore(legacy bool, state []byte, format string, offset int64) *digest {
	digest := newDigest(legacy)
	digest.offset = offset
	first := state

	if legacy {
		if format != formatLegacy {
			return nil
		}

		digest.held = len(state)%2 == 1
		half := len(state) / 2
		first = state[:half]

		if digest.converted.(encoding.BinaryUnmarshaler).UnmarshalBinary(state[half:2*half]) != nil {
			return nil
		}
	} else if format != formatPlain {
		return nil
	}

	if digest.plain.(encoding.BinaryUnmarshaler).UnmarshalBinary(first) != nil {
		return nil
	}

	return digest
}
