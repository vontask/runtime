package console

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

var origin = time.Unix(1_800_000_000, 0).UTC()

func openLog(t *testing.T, directory string, limit int64) *Log {
	t.Helper()
	log, err := Open(directory, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

func add(t *testing.T, log *Log, number int, text string) {
	t.Helper()
	if err := log.Append(protocol.Line{At: origin.Add(time.Duration(number)), Text: text}); err != nil {
		t.Fatal(err)
	}
}

func texts(output protocol.Output) string {
	var found []string
	for _, line := range output.Lines {
		found = append(found, line.Text)
	}
	return strings.Join(found, ",")
}

func TestLogContinuesFromAPosition(t *testing.T) {
	directory := t.TempDir()
	log := openLog(t, directory, 1<<20)
	add(t, log, 1, "one\r\n")
	add(t, log, 2, "two \xff")
	first, err := log.Read(0)
	if err != nil || texts(first) != "one,two \uFFFD" || first.Lost {
		t.Fatalf("output = %+v, %v", first, err)
	}
	if err := log.Append(protocol.Line{At: origin.Add(3), Stream: "stderr", Text: "three"}); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(protocol.Line{At: origin.Add(4), Dropped: 7}); err != nil {
		t.Fatal(err)
	}
	_ = log.Close()
	// An interruption left half a line behind.
	name := filepath.Join(directory, fmt.Sprintf("%020d.log", 0))
	file, _ := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = file.WriteString("18000000000")
	_ = file.Close()
	log = openLog(t, directory, 1<<20)
	if !log.Last().At.Equal(origin.Add(4)) {
		t.Errorf("last = %v", log.Last())
	}
	add(t, log, 5, "five")
	second, err := log.Read(first.Next)
	if err != nil || len(second.Lines) != 3 || second.Lines[0].Stream != "stderr" || second.Lines[1].Dropped != 7 ||
		second.Lines[2].Text != "five" {
		t.Fatalf("output = %+v, %v", second, err)
	}
	if beyond, _ := log.Read(second.Next + 100); !beyond.Lost || beyond.Next != second.Next {
		t.Errorf("output = %+v", beyond)
	}
	// Any number a client invents is safe.
	for position := range second.Next {
		if _, err := log.Read(position); err != nil {
			t.Fatal(err)
		}
		if _, err := log.Search(&position, "", 10); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLogStaysWithinItsLimit(t *testing.T) {
	directory := t.TempDir()
	const limit = 64 << 10
	log := openLog(t, directory, limit)
	for number := range 5000 {
		add(t, log, number, fmt.Sprintf("line %d %s", number, strings.Repeat("x", 50)))
	}
	total := int64(0)
	entries, _ := os.ReadDir(directory)
	for _, entry := range entries {
		info, _ := entry.Info()
		total += info.Size()
	}
	if total > limit || total < limit/2 {
		t.Errorf("the log occupies %d bytes", total)
	}
	output, err := log.Read(0)
	if err != nil || !output.Lost || len(output.Lines) == 0 {
		t.Fatalf("lost = %v, %v", output.Lost, err)
	}
	count := len(output.Lines)
	for {
		if output, err = log.Read(output.Next); err != nil || output.Lost {
			t.Fatal(err, output.Lost)
		}
		if len(output.Lines) == 0 {
			break
		}
		count += len(output.Lines)
	}
	found, err := log.Search(nil, "LINE 499", 100)
	if err != nil || len(found.Lines) != 10 || found.Earlier || !strings.HasPrefix(found.Lines[0].Text, "line 4990 ") {
		t.Errorf("found %d lines, %v", len(found.Lines), err)
	}
	newest, err := log.Search(nil, "", 3)
	if err != nil || !newest.Earlier || len(newest.Lines) != 3 || !strings.HasPrefix(newest.Lines[2].Text, "line 4999 ") {
		t.Errorf("newest = %+v, %v", newest, err)
	}
	older, err := log.Search(&newest.Lines[0].Position, "", count)
	if err != nil || len(older.Lines) != count-3 {
		t.Errorf("found %d of %d older lines, %v", len(older.Lines), count-3, err)
	}
}

func TestLogSplitsLongLinesAndWakesReaders(t *testing.T) {
	log := openLog(t, t.TempDir(), 1<<20)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if log.Wait(ended, 0) == nil {
		t.Error("nothing was written, and the wait ended")
	}
	waited := make(chan error, 1)
	go func() { waited <- log.Wait(t.Context(), 0) }()
	add(t, log, 1, strings.Repeat("é", LineLimit))
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
	output, err := log.Read(0)
	if err != nil || len(output.Lines) != 2 || strings.ReplaceAll(texts(output), ",", "") != strings.Repeat("é", LineLimit) {
		t.Errorf("found %d lines, %v", len(output.Lines), err)
	}
}

func TestLogForgetsOldOutput(t *testing.T) {
	log := openLog(t, t.TempDir(), 1<<20)
	add(t, log, 1, "old")
	if err := log.Expire(origin); err != nil {
		t.Fatal(err)
	}
	if output, _ := log.Read(0); texts(output) != "old" {
		t.Error("recent output was deleted")
	}
	if err := log.Expire(time.Now().Add(time.Hour * 24 * 365)); err != nil {
		t.Fatal(err)
	}
	output, _ := log.Read(0)
	if len(output.Lines) != 0 || !output.Lost {
		t.Errorf("output = %+v", output)
	}
	add(t, log, 2, "new")
	if output, _ = log.Read(output.Next); texts(output) != "new" || output.Lost {
		t.Errorf("output = %+v", output)
	}
}
