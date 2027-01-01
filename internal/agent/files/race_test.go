//go:build unix

package files

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// contend keeps swapping a path between something harmless and something hostile while a test uses it.
func contend(t *testing.T, target string, harmless func() error, hostile func() error, use func()) {
	t.Helper()
	done := make(chan struct{})
	var swapping sync.WaitGroup
	swapping.Go(func() {
		for {
			for _, place := range []func() error{hostile, harmless} {
				select {
				case <-done:
					return
				default:
				}
				_ = os.RemoveAll(target)
				_ = place()
			}
		}
	})
	limit := time.Now().Add(2 * time.Second)
	rounds := 0
	for time.Now().Before(limit) {
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			use()
		}()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Fatal("an access never returned")
		}
		rounds++
	}
	close(done)
	swapping.Wait()
	t.Logf("%d attempts", rounds)
}

func TestSwappedLinksNeverLeadOutside(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, "file", "OUTSIDE")
	tree, location := open(t, Options{Claims: owning(map[string]bool{"secret/file": true})})
	put(t, location, "secret/file", "SECRET")
	folder := filepath.Join(location, "folder")
	for name, hostile := range map[string]func() error{
		"outside": func() error { return os.Symlink(outside, folder) },
		"secret":  func() error { return os.Symlink("secret", folder) },
		"pipe":    func() error { return syscall.Mkfifo(folder, 0o666) },
	} {
		t.Run(name, func(t *testing.T) {
			contend(t, folder, func() error { return os.MkdirAll(folder, 0o755) }, hostile, func() {
				_ = os.WriteFile(filepath.Join(location, "source"), []byte("moved"), 0o644)
				if file, entry, err := tree.Read("folder/file", 0); err == nil {
					content, _ := io.ReadAll(io.LimitReader(file, entry.Size))
					_ = file.Close()
					if string(content) == "OUTSIDE" || string(content) == "SECRET" {
						t.Errorf("read %q", content)
					}
				}
				_ = write(tree, "folder/file", "written", true, nil)
				_ = tree.Move("source", "folder/file", true)
				_ = tree.Create("folder/new")
				if _, erase, _ := tree.Delete([]string{"folder/file"}); erase != nil {
					_ = erase()
				}
				_, _, _ = tree.List("folder")
				if original, err := tree.Original("folder/file"); err == nil {
					content, _ := io.ReadAll(io.NewSectionReader(original, 0, original.Size()))
					_ = original.Close()
					if string(content) == "OUTSIDE" || string(content) == "SECRET" {
						t.Errorf("sent %q", content)
					}
				}
				if copied, err := tree.Copy(context.Background(), "folder/file", "folder/copy", 1<<30, 100); err == nil {
					_ = copied.Commit(true)
					copied.Discard()
				}
				_ = tree.SetMode("folder/file", 0o600)
				if found, err := tree.Search(context.Background(), "folder", protocol.FileFilter{Name: "file"}); err == nil {
					for _, match := range found.Matches {
						if strings.Contains(match.Path, "OUTSIDE") || strings.Contains(match.Path, "SECRET") {
							t.Errorf("found %q", match.Path)
						}
					}
				}
				if partial, err := tree.Partial("folder/file", "id", 7, false); err == nil {
					_, _ = partial.WriteAt([]byte("written"), 0)
					_ = partial.Commit(true, nil)
					_ = partial.Close()
				}
			})
			if get(t, outside, "file") != "OUTSIDE" || get(t, location, "secret/file") != "SECRET" {
				t.Fatal("a protected file changed")
			}
			for _, directory := range []string{outside, filepath.Join(location, "secret")} {
				if entries, _ := os.ReadDir(directory); len(entries) != 1 {
					t.Fatalf("%s holds %v", directory, entries)
				}
			}
		})
	}
}

func TestSwappedFilesNeverBlockOrLeak(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, "file", "OUTSIDE")
	tree, location := open(t, Options{Claims: owning(map[string]bool{"secret": true})})
	put(t, location, "secret", "SECRET")
	target := filepath.Join(location, "file")
	harmless := func() error { return os.WriteFile(target, []byte("inside"), 0o644) }
	for name, hostile := range map[string]func() error{
		"outside":   func() error { return os.Symlink(filepath.Join(outside, "file"), target) },
		"secret":    func() error { return os.Symlink("secret", target) },
		"hard link": func() error { return os.Link(filepath.Join(location, "secret"), target) },
		"pipe":      func() error { return syscall.Mkfifo(target, 0o666) },
	} {
		t.Run(name, func(t *testing.T) {
			contend(t, target, harmless, hostile, func() {
				if copied, err := tree.Copy(context.Background(), "file", "copied", 1<<30, 100); err == nil {
					_ = copied.Commit(true)
					copied.Discard()
					if content := get(t, location, "copied"); strings.Contains("OUTSIDE SECRET", content) && content != "" {
						t.Errorf("copied %q", content)
					}
				}
				_ = tree.SetMode("file", 0o600)
				if found, err := tree.Search(context.Background(), ".", protocol.FileFilter{Content: "OUTSIDE"}); err == nil {
					for _, match := range found.Matches {
						for _, line := range match.Lines {
							if strings.Contains("OUTSIDE SECRET", line.Text) {
								t.Errorf("found %q", line.Text)
							}
						}
					}
				}
				file, entry, err := tree.Read("file", 0)
				if err != nil {
					return
				}
				defer file.Close()
				content, _ := io.ReadAll(io.LimitReader(file, entry.Size))
				if strings.Contains("OUTSIDE SECRET", string(content)) && len(content) > 0 {
					t.Errorf("read %q", content)
				}
			})
		})
	}
}

func TestLinksAndSpecialFilesAreNamed(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, "file", "OUTSIDE")
	tree, location := open(t, Options{})
	put(t, location, "data/file", "inside")
	if err := os.Symlink(outside, filepath.Join(location, "data", "away")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(location, "data", "near")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(location, "data", "pipe"), 0o666); err != nil {
		t.Fatal(err)
	}
	for name, code := range map[string]string{
		"data/away/file": CodeLink, "data/away": CodeLink, "data/near": CodeLink, "data/pipe": CodeSpecial,
	} {
		_, _, err := tree.Read(name, 0)
		want(t, code, err)
		if err := write(tree, name, "x", true, nil); err == nil {
			t.Errorf("%s was written", name)
		}
	}
	staged, skipped, err := tree.Compress(t.Context(), []string{"data"}, "all.zip", roomy)
	if err != nil {
		t.Fatal(err)
	}
	staged.Discard()
	if skipped != 3 {
		t.Errorf("%d entries were left out", skipped)
	}
	count, erase, err := tree.Delete([]string{"data/away", "data/pipe"})
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if err := erase(); err != nil {
		t.Fatal(err)
	}
	if get(t, outside, "file") != "OUTSIDE" {
		t.Error("deleting a link followed it")
	}
}

func TestNewFilesBelongToTheFolder(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give files away")
	}
	tree, location := open(t, Options{})
	folder := filepath.Join(location, "data")
	if err := os.Mkdir(folder, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(folder, 1234, 1235); err != nil {
		t.Fatal(err)
	}
	if err := write(tree, "data/file", "x", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := tree.Create("data/sub"); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"file": 0o640, "sub": 0o750} {
		info, err := os.Stat(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		status := info.Sys().(*syscall.Stat_t)
		if status.Uid != 1234 || status.Gid != 1235 || info.Mode().Perm() != mode {
			t.Errorf("%s belongs to %d:%d with mode %v", name, status.Uid, status.Gid, info.Mode())
		}
	}
}
