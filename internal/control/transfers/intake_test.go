package transfers

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type deadlineWriter struct {
	http.ResponseWriter
	deadlines []time.Time
}

func (writer *deadlineWriter) SetReadDeadline(deadline time.Time) error {
	writer.deadlines = append(writer.deadlines, deadline)

	return nil
}

// TestCloseAfterConsumedPartLeavesReadDeadlineAlone checks that closing an intake whose part was read, and refused for
// its digest, does not change the connection's read deadline. Once the body has ended, net/http writes that deadline
// itself and a deadline left by close cancels the next request on the reused connection.
func TestCloseAfterConsumedPartLeavesReadDeadlineAlone(t *testing.T) {
	content := []byte("damaged")
	writer := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	source := &intake{
		ctx: t.Context(), body: bytes.NewReader(content), control: http.NewResponseController(writer),
		size: int64(len(content)), remaining: int64(len(content)),
		expected: strings.Repeat("0", 64), digest: sha256.New(),
	}

	if _, err := io.Copy(io.Discard, source); err == nil {
		t.Fatal("the damaged part was accepted")
	}

	writer.deadlines = nil

	_ = source.close()

	if len(writer.deadlines) != 0 {
		t.Fatalf("close changed the read deadline %d times: %v", len(writer.deadlines), writer.deadlines)
	}
}

// TestCloseOfUnreadPartInterruptsAndRearms checks that close still stops a read that is waiting for the rest of the
// body, and leaves time for the server to read a little of what remains.
func TestCloseOfUnreadPartInterruptsAndRearms(t *testing.T) {
	writer := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	source := &intake{
		ctx: t.Context(), body: bytes.NewReader(make([]byte, 10)), control: http.NewResponseController(writer),
		size: 10, remaining: 10, expected: strings.Repeat("0", 64), digest: sha256.New(),
	}

	_ = source.close()

	if len(writer.deadlines) != 2 {
		t.Fatalf("close changed the read deadline %d times", len(writer.deadlines))
	}

	if writer.deadlines[0].After(time.Now()) || writer.deadlines[1].Before(time.Now().Add(4*time.Second)) {
		t.Fatalf("close set deadlines %v and %v", writer.deadlines[0], writer.deadlines[1])
	}
}
