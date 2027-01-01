package command_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An agent that restarts has lost the parts that it had not stored yet, and asks for the lowest offsets first. Every
// worker of the command may hold a later part by then.
func TestUploadReturnsToPartsThatTheInstanceLost(test *testing.T) {
	// The command sends this many parts at a time.
	const workers = 4

	content := filling(12 * partLength)
	source := filepath.Join(test.TempDir(), "source.bin")

	if err := os.WriteFile(source, content, 0o600); err != nil {
		test.Fatal(err)
	}

	server := newDepot(test, content)
	lost := 0

	server.broken = func(offset int64) reply {
		// The server accepted the first parts, and the agent stopped before it had stored them.
		if offset < workers*partLength && server.parts[offset] == 1 {
			lost++

			return reply{body: server.describe(), status: http.StatusOK}
		}

		for wanted := int64(0); wanted < workers*partLength; wanted += partLength {
			if _, held := server.stored[wanted]; !held && offset >= workers*partLength {
				return refusal(http.StatusConflict, "part_unwanted", "The instance asks for other parts.")
			}
		}

		return reply{}
	}

	began := time.Now()
	result := server.session(test).exec("file", "upload", firstID, source, "a/b.bin")

	if result.code != 0 || !server.ended || lost != workers {
		test.Fatalf("upload: %d %s, lost %d parts", result.code, result.errors, lost)
	}

	if waited := time.Since(began); waited > 30*time.Second {
		test.Errorf("the upload took %s", waited)
	}
}
