package console

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

func TestLogRemembersWhichLinesWereHandled(t *testing.T) {
	directory := t.TempDir()
	log := openLog(t, directory, 1<<20)
	mark := Mark{}
	// The two streams of an application are not always in order, and lines can share a time.
	for _, number := range []int{5, 5, 3, 5} {
		mark = mark.Advance(origin.Add(time.Duration(number)))
		line := protocol.Line{At: origin.Add(time.Duration(number)), Text: "line"}
		if err := log.Record(line, mark); err != nil {
			t.Fatal(err)
		}
	}
	want := Mark{At: origin.Add(5), Count: 4}
	_ = log.Close()
	log = openLog(t, directory, 1<<20)
	if log.Last() != want {
		t.Errorf("mark = %+v, want %+v", log.Last(), want)
	}
	output, err := log.Read(0)
	if err != nil || texts(output) != "line,line,line,line" || !output.Lines[2].At.Equal(origin.Add(3)) {
		t.Errorf("output = %+v, %v", output, err)
	}
	if err := log.Finish(); err != nil {
		t.Fatal(err)
	}
	_ = log.Close()
	log = openLog(t, directory, 1<<20)
	want.Ended = true
	if log.Last() != want {
		t.Errorf("mark = %+v, want %+v", log.Last(), want)
	}
	if output, err = log.Read(output.Next); err != nil || len(output.Lines) != 0 || output.Lost {
		t.Errorf("output = %+v, %v", output, err)
	}
}

func TestLogCountsALongLineOnlyOnceItIsComplete(t *testing.T) {
	directory := t.TempDir()
	log := openLog(t, directory, 1<<20)
	add(t, log, 1, "first")
	add(t, log, 2, strings.Repeat("x", LineLimit+1))
	_ = log.Close()
	// The agent stopped after the first part had been written.
	content, err := os.ReadFile(log.locate(0))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log.locate(0), content[:len(content)-2], 0o600); err != nil {
		t.Fatal(err)
	}
	log = openLog(t, directory, 1<<20)
	if want := (Mark{At: origin.Add(1), Count: 1}); log.Last() != want {
		t.Errorf("mark = %+v, want %+v", log.Last(), want)
	}
}

func TestLogReportsALossInItsPlace(t *testing.T) {
	log := openLog(t, t.TempDir(), 1<<20)
	add(t, log, 1, "before")
	if err := log.Break(origin.Add(5)); err != nil {
		t.Fatal(err)
	}
	add(t, log, 5, "after")
	first, err := log.Read(0)
	if err != nil || texts(first) != "before" || first.Lost {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := log.Read(first.Next)
	if err != nil || texts(second) != "after" || !second.Lost {
		t.Fatalf("second = %+v, %v", second, err)
	}
	newest, err := log.Search(nil, "", 10)
	if err != nil || texts(newest) != "after" || !newest.Lost || !newest.Earlier {
		t.Fatalf("newest = %+v, %v", newest, err)
	}
	older, err := log.Search(&newest.Lines[0].Position, "", 10)
	if err != nil || texts(older) != "before" || older.Lost || older.Earlier {
		t.Fatalf("older = %+v, %v", older, err)
	}
}
