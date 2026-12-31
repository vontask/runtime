package sensitive

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/resolve"
)

// longest bounds the names that this package creates, in bytes.
const longest = 180

// VariableName returns the name for the value at a key of a file. The same place always gives the same name, and
// different places may share one.
func VariableName(name string, key []string) string {
	lowered := strings.ToLower(name)

	if base := path.Base(lowered); strings.LastIndexByte(base, '.') > 0 {
		lowered = strings.TrimSuffix(lowered, path.Ext(base))
	}

	parts := append(strings.Split(lowered, "/"), key...)

	for index, part := range parts {
		parts[index] = simplify(part)
	}

	// Names below runtime belong to the agent.
	if parts[0]+"." == resolve.Prefix {
		parts[0] = "live-" + parts[0]
	}

	joined := strings.Join(parts, ".")

	if len(joined) > longest {
		return strings.TrimRight(joined[:longest], ".-") + "-" + digest(name, key, 0)
	}

	return joined
}

// simplify leaves lowercase letters, digits, and single hyphens. Text without any of the first two becomes a digest.
func simplify(part string) string {
	var builder strings.Builder

	for _, letter := range strings.ToLower(part) {
		if letter >= 'a' && letter <= 'z' || letter >= '0' && letter <= '9' {
			builder.WriteRune(letter)
		} else if text := builder.String(); text != "" && text[len(text)-1] != '-' {
			builder.WriteByte('-')
		}
	}

	if text := strings.TrimRight(builder.String(), "-"); text != "" {
		return text
	}

	return digest(part, nil, 0)
}

// digest tells places apart whose names are equal. It covers only the place, so it says nothing about the value.
func digest(name string, key []string, count int) string {
	sum := sha256.Sum256([]byte(name + "\x00" + strings.Join(key, "\x00") + "\x00" + strconv.Itoa(count)))

	return hex.EncodeToString(sum[:4])
}
