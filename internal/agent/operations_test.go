package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
)

func TestSessionCopiesModesAndSearches(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "x: ${password}")))
	h.connected()
	managed := func(session *protocol.Session) { session.Managed = true }
	revealed := func(session *protocol.Session) { session.Managed = true; session.Reveal = true }

	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileFolder, Path: "src"}, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileWrite, Path: "src/a.txt"}, "alpha lamp\nbeta\n", nil); err != nil {
		t.Fatal(err)
	}
	reply, _, err := h.file(protocol.FileRequest{Action: protocol.FileCopy, Path: "src", Target: "dst"}, "", nil)
	if err != nil || reply.Changed != 1 || reply.Entry == nil || reply.Entry.Kind != "folder" {
		t.Fatalf("copy reply = %+v, %v", reply, err)
	}
	if h.live("i1", "dst/a.txt") != "alpha lamp\nbeta\n" {
		t.Error("the copied folder is wrong")
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileCopy, Path: "src", Target: "dst"}, "", nil); err == nil {
		t.Error("an existing folder was replaced")
	} else {
		refused(t, files.CodeExists, err)
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileMode, Path: "src/a.txt", Mode: intPointer(0o600)}, "", nil); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(h.directory, "instances", "i1", "files", "src", "a.txt"))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, %v", info, err)
		}
	}
	_, _, err = h.file(protocol.FileRequest{Action: protocol.FileMode, Path: "app.yml", Mode: intPointer(0o600)}, "", nil)
	refused(t, files.CodeManaged, err)
	_, _, err = h.file(protocol.FileRequest{Action: protocol.FileMode, Path: "app.yml", Mode: intPointer(0o600)}, "", managed)
	refused(t, files.CodeSecret, err)
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileMode, Path: "app.yml", Mode: intPointer(0o600)}, "", revealed); err != nil {
		t.Errorf("managed mode: %v", err)
	}

	found, _, err := h.file(protocol.FileRequest{Action: protocol.FileSearch, Filter: &protocol.FileFilter{Name: "A.TXT"}}, "", nil)
	if err != nil || len(found.Matches) != 2 || found.Truncated {
		t.Errorf("name search = %+v, %v", found, err)
	}
	for _, match := range found.Matches {
		if match.Path != "src/a.txt" && match.Path != "dst/a.txt" {
			t.Errorf("unexpected match %q", match.Path)
		}
	}
	secret := protocol.FileFilter{Content: "hunter2"}
	found, _, err = h.file(protocol.FileRequest{Action: protocol.FileSearch, Filter: &secret}, "", nil)
	if err != nil || len(found.Matches) != 0 || found.Skipped != 1 {
		t.Errorf("secret content search = %+v, %v", found, err)
	}
	revealOnly := func(session *protocol.Session) { session.Reveal = true }

	_, _, err = h.file(protocol.FileRequest{Action: protocol.FileCopy, Path: "app.yml", Target: "copy.yml"}, "", nil)
	refused(t, files.CodeManaged, err)
	_, _, err = h.file(protocol.FileRequest{Action: protocol.FileCopy, Path: "app.yml", Target: "copy.yml"}, "", managed)
	refused(t, files.CodeSecret, err)
	found, _, err = h.file(protocol.FileRequest{Action: protocol.FileSearch, Filter: &secret}, "", revealOnly)
	if err != nil || len(found.Matches) != 1 || found.Matches[0].Path != "app.yml" ||
		len(found.Matches[0].Lines) != 1 || !strings.Contains(found.Matches[0].Lines[0].Text, "hunter2") {
		t.Errorf("revealed search = %+v, %v", found, err)
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileCopy, Path: "app.yml", Target: "copy.yml"}, "", revealed); err != nil {
		t.Fatalf("managed copy: %v", err)
	}
	if h.live("i1", "copy.yml") != h.live("i1", "app.yml") {
		t.Error("the managed copy differs")
	}

	if err := os.MkdirAll(h.volume("i1", "world"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileWrite, Volume: "world", Path: "data.txt"}, "lamp", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileCopy, Volume: "world", Path: "data.txt", Target: "copy.txt"}, "", nil); err != nil {
		t.Errorf("volume copy: %v", err)
	}
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileMode, Volume: "world", Path: "copy.txt", Mode: intPointer(0o640)}, "", nil); err != nil {
		t.Errorf("volume mode: %v", err)
	}
	found, _, err = h.file(protocol.FileRequest{Action: protocol.FileSearch, Volume: "world", Filter: &protocol.FileFilter{Content: "LAMP"}}, "", nil)
	if err != nil || len(found.Matches) != 2 {
		t.Errorf("volume search = %+v, %v", found, err)
	}
	if err := os.MkdirAll(h.volume("i1", "absent"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err = h.file(protocol.FileRequest{Action: protocol.FileCopy, Volume: "../i1", Path: "app.yml", Target: "x"}, "", nil)
	refused(t, codeInvalid, err)
	h.empty()
}

func intPointer(value int) *int {
	return &value
}
