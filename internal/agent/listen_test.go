package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/agent/console"
	"github.com/vontask/runtime/internal/protocol"
)

// replay passes on a fixed output and ends, like an engine whose application has exited.
type replay func(after time.Time, tell func(protocol.Line) error) error

func (play replay) Follow(_ context.Context, _ string, after time.Time, tell func(protocol.Line) error) error {
	return play(after, tell)
}

// faulty is a console log whose disk fails for a while.
type faulty struct {
	*console.Log
	failures int
}

func (log *faulty) Record(line protocol.Line, mark console.Mark) error {
	if log.failures > 0 {
		log.failures--
		return errors.New("the disk is full")
	}
	return log.Log.Record(line, mark)
}

func unmasked(*protocol.Line) error { return nil }

func openConsole(t *testing.T) *console.Log {
	t.Helper()
	log, err := console.Open(t.TempDir(), memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

// account returns the recorded lines, how many were counted, and whether a loss is reported.
func account(t *testing.T, log *console.Log) ([]string, int64, bool) {
	t.Helper()
	var kept []string
	dropped, lost := int64(0), false
	for output := (protocol.Output{}); ; {
		var err error
		if output, err = log.Read(output.Next); err != nil {
			t.Fatal(err)
		}
		lost = lost || output.Lost
		if len(output.Lines) == 0 {
			return kept, dropped, lost
		}
		for _, line := range output.Lines {
			if dropped += line.Dropped; line.Dropped == 0 {
				kept = append(kept, line.Text)
			}
		}
	}
}

func instant(nanoseconds int64) time.Time {
	return time.Unix(1_800_000_000, nanoseconds).UTC()
}

// engineLines returns the engine's rendition of lines, each with its own time.
func engineLines(stamps, texts []string) []byte {
	var content bytes.Buffer
	for index, text := range texts {
		message := stamps[index] + " " + text + "\n"
		header := [8]byte{0: 1}
		binary.BigEndian.PutUint32(header[4:], uint32(len(message)))
		content.Write(header[:])
		content.WriteString(message)
	}
	return content.Bytes()
}

func TestFollowKeepsTheCountUntilItIsStored(t *testing.T) {
	h := newHost(t)
	log := &faulty{Log: openConsole(t)}
	const written = 10
	flood := replay(func(after time.Time, tell func(protocol.Line) error) error {
		for index := range written {
			if at := instant(int64(index)); !at.Before(after) {
				text := fmt.Sprint("line ", index, strings.Repeat("x", 1<<20))
				if err := tell(protocol.Line{At: at, Text: text}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	failing := replay(func(after time.Time, tell func(protocol.Line) error) error {
		defer func() { log.failures = 1 }()
		return flood(after, tell)
	})
	agent := &Agent{clock: h.clock}
	if err := agent.follow(t.Context(), failing, "i1", log, unmasked); err == nil {
		t.Error("the count was not stored, and nothing reported it")
	}
	if _, dropped, _ := account(t, log.Log); dropped != 0 {
		t.Fatalf("counted %d lines although the write failed", dropped)
	}
	// Whoever follows again gets what was not stored, so that every line is recorded or counted once.
	if err := agent.follow(t.Context(), flood, "i1", log, unmasked); err != nil {
		t.Fatal(err)
	}
	kept, dropped, lost := account(t, log.Log)
	begun := 0
	for _, text := range kept {
		if strings.HasPrefix(text, "line ") {
			begun++
		}
	}
	if int64(begun)+dropped != written || lost {
		t.Errorf("kept %d and counted %d of %d lines, lost %v", begun, dropped, written, lost)
	}
}

func TestFollowReportsAFailureToStoreACount(t *testing.T) {
	h := newHost(t)
	log := &faulty{Log: openConsole(t)}
	flooded := make(chan struct{})
	// The application falls silent after it wrote more than is recorded, so only the periodic look stores the count.
	silent := streaming(func(ctx context.Context, tell func(protocol.Line) error) error {
		for index := range 3 {
			if err := tell(protocol.Line{At: instant(int64(index)), Dropped: 1}); err != nil {
				return err
			}
		}
		log.failures = 1
		close(flooded)
		<-ctx.Done()
		return ctx.Err()
	})
	done := make(chan error, 1)
	go func() { done <- (&Agent{clock: h.clock}).follow(t.Context(), silent, "i1", log, unmasked) }()
	<-flooded
	var err error
	h.until("the failure ended the recording", func() bool {
		select {
		case err = <-done:
			return true
		default:
			return false
		}
	})
	if err == nil || !strings.Contains(err.Error(), "the disk is full") {
		t.Errorf("err = %v", err)
	}
	if _, dropped, _ := account(t, log.Log); dropped != 3 {
		t.Errorf("counted %d of 3 lines", dropped)
	}
}

type streaming func(ctx context.Context, tell func(protocol.Line) error) error

func (wait streaming) Follow(ctx context.Context, _ string, _ time.Time, tell func(protocol.Line) error) error {
	return wait(ctx, tell)
}

func TestFollowCountsALineWithoutAReadableTime(t *testing.T) {
	h := newHost(t)
	log := openConsole(t)
	stamps := []string{
		"yesterday", instant(1).Format(time.RFC3339Nano),
		"2027-13-41T00:00:00Z", instant(2).Format(time.RFC3339Nano),
	}
	content := engineLines(stamps, []string{"lost", "one", "lost", "two"})
	engine := replay(func(_ time.Time, tell func(protocol.Line) error) error {
		return separateLog(bytes.NewReader(content), tell)
	})
	if err := (&Agent{clock: h.clock}).follow(t.Context(), engine, "i1", log, unmasked); err != nil {
		t.Fatal(err)
	}
	kept, dropped, _ := account(t, log)
	if strings.Join(kept, ",") != "one,two" || dropped != 2 {
		t.Errorf("kept %v and counted %d", kept, dropped)
	}
}

func TestFollowContinuesAmongLinesOfTheSameTime(t *testing.T) {
	h := newHost(t)
	// The engine stamps the two streams of an application separately, so its log is not always in order.
	times := []int64{1, 4, 4, 3, 4, 4, 5}
	for interrupted := range len(times) {
		log := openConsole(t)
		broken := errors.New("the connection broke")
		limit := interrupted
		engine := replay(func(after time.Time, tell func(protocol.Line) error) error {
			begun := false
			passed := 0
			for index, number := range times {
				// The engine skips lines only until the first one that is recent enough.
				if begun = begun || !instant(number).Before(after); !begun {
					continue
				}
				if passed == limit {
					return broken
				}
				passed++
				if err := tell(protocol.Line{At: instant(number), Text: fmt.Sprint(index)}); err != nil {
					return err
				}
			}
			return nil
		})
		agent := &Agent{clock: h.clock}
		if err := agent.follow(t.Context(), engine, "i1", log, unmasked); !errors.Is(err, broken) {
			t.Fatal(err)
		}
		limit = len(times)
		if err := agent.follow(t.Context(), engine, "i1", log, unmasked); err != nil {
			t.Fatal(err)
		}
		if kept, _, lost := account(t, log); strings.Join(kept, ",") != "0,1,2,3,4,5,6" || lost {
			t.Errorf("interrupted after %d lines: kept %v, lost %v", interrupted, kept, lost)
		}
	}
}

func TestFollowReportsOutputThatTheEngineDeleted(t *testing.T) {
	h := newHost(t)
	log := openConsole(t)
	agent := &Agent{clock: h.clock}
	from := func(numbers ...int64) replay {
		return func(_ time.Time, tell func(protocol.Line) error) error {
			for _, number := range numbers {
				if err := tell(protocol.Line{At: instant(number), Text: fmt.Sprint(number)}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	if err := agent.follow(t.Context(), from(1, 2), "i1", log, unmasked); err != nil {
		t.Fatal(err)
	}
	if err := log.Finish(); err != nil {
		t.Fatal(err)
	}
	// Another container follows one that was heard to its end, so nothing is missing.
	if err := agent.follow(t.Context(), from(5), "i1", log, unmasked); err != nil {
		t.Fatal(err)
	}
	if kept, _, lost := account(t, log); len(kept) != 3 || lost {
		t.Errorf("kept %v, lost %v", kept, lost)
	}
	// Here the line that was recorded last has gone, and others may have gone with it.
	if err := agent.follow(t.Context(), from(8, 9), "i1", log, unmasked); err != nil {
		t.Fatal(err)
	}
	if kept, _, lost := account(t, log); len(kept) != 5 || !lost {
		t.Errorf("kept %v, lost %v", kept, lost)
	}
}

// halting is an engine whose stream ends early once although the application is still running.
type halting struct {
	*speaker
	halted atomic.Bool
}

func (fake *halting) Follow(ctx context.Context, id string, after time.Time, tell func(protocol.Line) error) error {
	if fake.halted.CompareAndSwap(false, true) {
		return nil
	}
	return fake.speaker.Follow(ctx, id, after, tell)
}

func TestConsoleContinuesAfterTheEngineEndedTheStream(t *testing.T) {
	h := newHost(t)
	h.provider = &halting{speaker: h.speaker}
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "1")))
	h.speaker.say(1, "still running")
	h.until("the output is recorded", func() bool { return h.stored("still running") })
}

func TestDockerCountsWhatPrecedesTheFirstRecording(t *testing.T) {
	const surplus = 7
	stamps, texts := make([]string, earliest+surplus), make([]string, earliest+surplus)
	for index := range stamps {
		stamps[index] = instant(int64(index)).Format(time.RFC3339Nano)
		texts[index] = fmt.Sprint(index)
	}
	content := engineLines(stamps, texts)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/containers/json"):
			writer.Header().Set("Content-Type", "application/json")
			labels := map[string]string{labelInstance: "i1"}

			_ = json.NewEncoder(writer).Encode([]map[string]any{{"Id": "c1", "Labels": labels}})
		case strings.HasSuffix(request.URL.Path, "/logs"):
			if tail := request.URL.Query().Get("tail"); tail != "" && tail != "all" {
				t.Errorf("only %s lines were requested", tail)
			}
			_, _ = writer.Write(content)
		default:
			_, _ = io.WriteString(writer, "OK")
		}
	}))
	defer server.Close()
	engine, err := client.New(client.WithHost("tcp://" + strings.TrimPrefix(server.URL, "http://")))
	if err != nil {
		t.Fatal(err)
	}
	log := openConsole(t)
	h := newHost(t)
	if err := (&Agent{clock: h.clock}).follow(t.Context(), &Docker{engine: engine}, "i1", log, unmasked); err != nil {
		t.Fatal(err)
	}
	kept, dropped, _ := account(t, log)
	if len(kept) != earliest || kept[0] != fmt.Sprint(surplus) || dropped != surplus {
		t.Errorf("kept %d lines and counted %d", len(kept), dropped)
	}
}
