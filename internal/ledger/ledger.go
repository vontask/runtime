// Package ledger defines how audit records are encoded, chained, signed, and exported. The server seals with it and the
// command-line client verifies with it, so both read the same format. +docs/audit-log.md is its specification.
package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

const (
	// Version is a member of every encoded record. A change to the members or their encoding needs a new one.
	Version = 1

	// Installation names the chain of records that belong to no workspace. Every other chain is named by workspace ID.
	Installation = "installation"
)

const (
	CodeAltered   = "record_altered"
	CodeGap       = "seal_missing"
	CodeMissing   = "record_missing"
	CodeUnsealed  = "record_unsealed"
	CodeTruncated = "chain_truncated"
	CodeSignature = "signature_invalid"
	CodeDiverged  = "checkpoint_mismatch"
	CodeKey       = "key_mismatch"
	CodeEvidence  = "damage_changed"
	CodeRestored  = "database_restored"
	CodeAbandoned = "key_abandoned"
	CodeFile      = "file_altered"
	CodePartial   = "file_incomplete"
)

// Problem is the first place where a chain or an export stops being provable.
type Problem struct {
	Code string `json:"code"`

	// Sequence is zero when the problem has no place in the chain.
	Sequence int64 `json:"sequence"`

	Message string `json:"message"`
}

// Hash is one link of a chain. Every chain starts from the zero value.
type Hash [sha256.Size]byte

func (hash Hash) String() string {
	return hex.EncodeToString(hash[:])
}

func (hash Hash) MarshalText() ([]byte, error) {
	return []byte(hash.String()), nil
}

func (hash *Hash) UnmarshalText(text []byte) error {
	content, err := hex.DecodeString(string(text))

	if err != nil || len(content) != len(hash) {
		return fmt.Errorf("a hash must be %d hexadecimal digits", 2*len(hash))
	}

	copy(hash[:], content)

	return nil
}

// Link is a position in a chain. The zero value precedes the first record.
type Link struct {
	Sequence int64 `json:"sequence"`

	Hash Hash `json:"hash"`
}

// Extend returns the link after this one.
func (link Link) Extend(record []byte) Link {
	digest := sha256.New()

	digest.Write(link.Hash[:])
	digest.Write(record)

	return Link{Sequence: link.Sequence + 1, Hash: Hash(digest.Sum(nil))}
}

// Follow checks that a stored link is the next one and that it was made from the record. It returns the next link.
func (link Link) Follow(stored Link, record []byte) (Link, *Problem) {
	next := link.Extend(record)

	if stored.Sequence != next.Sequence {
		return link, &Problem{
			Code: CodeGap, Sequence: next.Sequence, Message: "The seal of this record is missing or out of order.",
		}
	}

	if stored.Hash != next.Hash {
		return link, &Problem{
			Code: CodeAltered, Sequence: next.Sequence,
			Message: "The record does not match its sealed hash.",
		}
	}

	return next, nil
}

// Encode returns the canonical form of a record: JSON without whitespace, with the members of every object sorted by
// the bytes of their names. Strings escape only the quotation mark, the backslash, and characters below U+0020, the
// last as \u and four lowercase digits. Numbers keep the digits PostgreSQL stores. It accepts strings, booleans, int64,
// json.Number, nil, and maps and slices of these.
func Encode(value any) []byte {
	return appendValue(nil, value)
}

func appendValue(content []byte, value any) []byte {
	switch value := value.(type) {
	case nil:
		return append(content, "null"...)
	case bool:
		return strconv.AppendBool(content, value)
	case int64:
		return strconv.AppendInt(content, value, 10)
	case json.Number:
		return append(content, value...)
	case string:
		return appendString(content, value)
	case []any:
		content = append(content, '[')

		for index, item := range value {
			if index > 0 {
				content = append(content, ',')
			}

			content = appendValue(content, item)
		}

		return append(content, ']')
	case map[string]any:
		content = append(content, '{')

		for index, name := range slices.Sorted(maps.Keys(value)) {
			if index > 0 {
				content = append(content, ',')
			}

			content = append(appendString(content, name), ':')
			content = appendValue(content, value[name])
		}

		return append(content, '}')
	default:
		panic(fmt.Sprintf("a record cannot hold a %T", value))
	}
}

func appendString(content []byte, text string) []byte {
	const digits = "0123456789abcdef"

	content = append(content, '"')

	for index := range len(text) {
		symbol := text[index]

		switch {
		case symbol == '"' || symbol == '\\':
			content = append(content, '\\', symbol)
		case symbol < 0x20:
			content = append(content, '\\', 'u', '0', '0', digits[symbol>>4], digits[symbol&0xf])
		default:
			content = append(content, symbol)
		}
	}

	return append(content, '"')
}
