package files

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

func protectedTree(t *testing.T) (*Tree, string) {
	t.Helper()

	return open(t, Options{Protected: []protection.Rule{
		{Path: "secret/config.yml", Source: "administrator rule one"},
		{Path: "private", Source: "template t version 2"},
		{Path: "plugins/*.jar", Source: "administrator rule two"},
		{Path: "data/secret.txt", Source: "administrator rule three"},
		{Path: "blocked-dir", Source: "administrator rule four"},
		{Path: "protected.zip", Source: "administrator rule five"},
	}})
}

func TestFetchIntoProtectedPathIsRefusedBeforeRequest(t *testing.T) {
	source, requests := sourceServer(t)
	tree, location := open(t, Options{
		Fetcher: permissive(),
		Protected: []protection.Rule{
			{Path: "private", Source: "template t version 1"},
			{Path: "secret/config.yml", Source: "administrator rule one"},
		},
	})
	defer tree.Close()

	put(t, location, "private/old.txt", "x")
	put(t, location, "secret/existing.txt", "x")

	for _, destination := range []string{"private/name.txt", "secret/config.yml", "private/"} {
		err := fetchInto(t, tree, source.URL+"/folder/name.txt", destination, "", 0, false)
		want(t, CodeProtected, err)
	}

	if requests.Load() != 0 {
		t.Errorf("a protected fetch contacted the source %d times", requests.Load())
	}

	if err := fetchInto(t, tree, source.URL+"/file.bin", "visible.bin", "", 0, false); err != nil {
		t.Fatalf("visible fetch: %v", err)
	}
}

func TestProtectedTreeHidesAndRefusesReads(t *testing.T) {
	tree, location := protectedTree(t)
	put(t, location, "secret/config.yml", "token=hidden\n")
	put(t, location, "secret/other.txt", "visible\n")
	put(t, location, "private/key.txt", "private\n")
	put(t, location, "plugins/server.jar", "jar\n")
	put(t, location, "plugins/readme.txt", "readme\n")
	put(t, location, "notes.txt", "needle here\n")

	entries, _, err := tree.List("")
	if err != nil {
		t.Fatal(err)
	}

	names := map[string]bool{}
	for _, entry := range entries {
		names[entry.Name] = true
	}

	if !names["secret"] || !names["plugins"] || !names["notes.txt"] {
		t.Errorf("visible folders were lost: %v", names)
	}

	if names["private"] {
		t.Error("a protected folder appeared in the root listing")
	}

	secretEntries, _, err := tree.List("secret")
	if err != nil {
		t.Fatal(err)
	}

	if len(secretEntries) != 1 || secretEntries[0].Name != "other.txt" {
		t.Errorf("protected child appeared: %+v", secretEntries)
	}

	pluginEntries, _, err := tree.List("plugins")
	if err != nil {
		t.Fatal(err)
	}

	if len(pluginEntries) != 1 || pluginEntries[0].Name != "readme.txt" {
		t.Errorf("protected wildcard child appeared: %+v", pluginEntries)
	}

	for _, name := range []string{"private", "secret/config.yml", "SECRET/Config.YML", "private/key.txt", "plugins/server.jar"} {
		_, _, err := tree.List(name)
		if name == "private" {
			want(t, CodeProtected, err)
		}

		_, _, err = tree.Read(name, 0)
		want(t, CodeProtected, err)
	}

	if file, _, err := tree.Read("secret/other.txt", 0); err != nil {
		t.Fatal(err)
	} else {
		_ = file.Close()
	}

	if err := write(tree, "secret/config.yml", "changed", true, nil); err == nil {
		t.Fatal("a protected file was written")
	} else {
		want(t, CodeProtected, err)
	}

	if err := write(tree, "private/new.txt", "new", false, nil); err == nil {
		t.Fatal("a file inside a protected folder was written")
	} else {
		want(t, CodeProtected, err)
	}

	if err := tree.Create("private/new"); err == nil {
		t.Fatal("a folder inside a protected folder was created")
	} else {
		want(t, CodeProtected, err)
	}

	if err := write(tree, "secret/new.txt", "allowed", false, nil); err != nil {
		t.Fatalf("sibling of a protected file: %v", err)
	}

	result, err := tree.Search(context.Background(), "", protocol.FileFilter{Name: "config"})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Matches) != 0 || result.Report.Skips.Protected == 0 {
		t.Errorf("search showed protected path: %+v", result)
	}

	result, err = tree.Search(context.Background(), "", protocol.FileFilter{Content: "hidden"})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Matches) != 0 || result.Report.Skips.Protected == 0 {
		t.Errorf("content search read protected file: %+v", result)
	}

	result, err = tree.Search(context.Background(), "", protocol.FileFilter{Name: "other"})
	if err != nil || len(result.Matches) != 1 {
		t.Errorf("search of a visible sibling: %+v %v", result, err)
	}

	if _, err := tree.Search(context.Background(), "private", protocol.FileFilter{Name: "key"}); err == nil {
		t.Error("a search rooted at a protected folder was allowed")
	} else {
		want(t, CodeProtected, err)
	}
}

func TestProtectedTreeRefusesRecursiveAndChangingOperations(t *testing.T) {
	tree, location := protectedTree(t)
	tree.options.Managed = true

	put(t, location, "free.txt", "free")
	put(t, location, "move.txt", "move")
	put(t, location, "folder/child.txt", "child")
	put(t, location, "folder/free.txt", "free")
	put(t, location, "private/key.txt", "private")
	put(t, location, "data/keep.txt", "keep")
	put(t, location, "data/secret.txt", "secret")

	if err := tree.Move("data/secret.txt", "elsewhere.txt", false); err == nil {
		t.Fatal("a protected file was moved")
	} else {
		want(t, CodeProtected, err)
	}

	if err := tree.Move("data", "moved", false); err == nil {
		t.Fatal("a folder containing protected data was moved")
	} else {
		want(t, CodeProtected, err)
	}

	if get(t, location, "data/secret.txt") != "secret" {
		t.Error("a refused move changed the folder")
	}

	if err := tree.Move("move.txt", "private/key.txt", true); err == nil {
		t.Fatal("a file was moved onto a protected target")
	} else {
		want(t, CodeProtected, err)
	}

	if err := tree.Move("move.txt", "moved.txt", false); err != nil {
		t.Fatalf("ordinary move: %v", err)
	}

	if err := copyFile(t, tree, "data/secret.txt", "copied.txt", false); err == nil {
		t.Fatal("a protected file was copied")
	} else {
		want(t, CodeProtected, err)
	}

	if err := copyFile(t, tree, "data", "copied", false); err == nil {
		t.Fatal("a folder containing protected data was copied")
	} else {
		want(t, CodeProtected, err)
	}

	if err := copyFile(t, tree, "free.txt", "private/copied.txt", false); err == nil {
		t.Fatal("a file was copied into a protected folder")
	} else {
		want(t, CodeProtected, err)
	}

	if err := copyFile(t, tree, "free.txt", "copied-free.txt", false); err != nil {
		t.Fatalf("ordinary copy: %v", err)
	}

	if _, _, err := tree.Delete([]string{"data/secret.txt"}); err == nil {
		t.Fatal("a protected file was deleted")
	} else {
		want(t, CodeProtected, err)
	}

	if _, _, err := tree.Delete([]string{"data"}); err == nil {
		t.Fatal("a folder containing protected data was deleted")
	} else {
		want(t, CodeProtected, err)
	}

	if get(t, location, "data/secret.txt") != "secret" {
		t.Error("a refused delete removed a protected file")
	}

	if _, erase, err := tree.Delete([]string{"free.txt"}); err != nil {
		t.Fatalf("ordinary delete: %v", err)
	} else {
		_ = erase()
	}

	if err := tree.SetMode("data/secret.txt", 0o600); err == nil {
		t.Fatal("the mode of a protected file was changed")
	} else {
		want(t, CodeProtected, err)
	}

	if err := tree.SetMode("data", 0o600); err == nil {
		t.Fatal("the mode of a folder containing protected data was changed")
	} else {
		want(t, CodeProtected, err)
	}

	if _, _, err := tree.Compress(context.Background(), []string{"data/secret.txt"}, "out.zip", roomy); err == nil {
		t.Fatal("a protected file was compressed")
	} else {
		want(t, CodeProtected, err)
	}

	if _, _, err := tree.Compress(context.Background(), []string{"data"}, "out.zip", roomy); err == nil {
		t.Fatal("a folder containing protected data was compressed")
	} else {
		want(t, CodeProtected, err)
	}

	if _, _, err := tree.Compress(context.Background(), []string{"folder"}, "protected.zip", roomy); err == nil {
		t.Fatal("an archive was written to a protected target")
	} else {
		want(t, CodeProtected, err)
	}

	if _, _, err := tree.Compress(context.Background(), []string{"folder"}, "ok.zip", roomy); err != nil {
		t.Fatalf("ordinary compress: %v", err)
	}

	var hostile bytes.Buffer
	archive := zip.NewWriter(&hostile)
	safe, _ := archive.Create("safe.txt")
	_, _ = safe.Write([]byte("safe"))
	hidden, _ := archive.Create("secret/config.yml")
	_, _ = hidden.Write([]byte("replaced"))
	_ = archive.Close()

	if err := os.WriteFile(filepath.Join(location, "hostile.zip"), hostile.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := tree.Extract(context.Background(), "hostile.zip", ".", roomy); err == nil {
		t.Fatal("an archive with a protected member was extracted")
	} else {
		want(t, CodeProtected, err)
	}

	if _, err := tree.Extract(context.Background(), "hostile.zip", "blocked-dir", roomy); err == nil {
		t.Fatal("an archive was extracted into a protected folder")
	} else {
		want(t, CodeProtected, err)
	}

	if _, err := os.Stat(filepath.Join(location, "safe.txt")); !os.IsNotExist(err) {
		t.Errorf("a refused extraction left a member behind: %v", err)
	}

	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(location, "secret", "config.yml"), filepath.Join(location, "alias.yml")); err == nil {
			_, _, err := tree.Read("alias.yml", 0)
			want(t, CodeLink, err)
		}
	}
}

func TestProtectedTreeHonoursVolumeRules(t *testing.T) {
	tree, location := open(t, Options{
		Volume: "worlds",
		Protected: []protection.Rule{
			{Volume: "worlds", Path: "level.dat", Source: "template t version 1"},
			{Volume: "other", Path: "free.txt", Source: "administrator"},
		},
	})
	put(t, location, "level.dat", "world")
	put(t, location, "free.txt", "free")

	if _, _, err := tree.Read("level.dat", 0); err == nil {
		t.Fatal("a protected volume file was read")
	} else {
		want(t, CodeProtected, err)
	}

	if file, _, err := tree.Read("free.txt", 0); err != nil {
		t.Fatalf("a rule for another volume applied: %v", err)
	} else {
		_ = file.Close()
	}

	entries, _, err := tree.List("")
	if err != nil || len(entries) != 1 || entries[0].Name != "free.txt" {
		t.Errorf("volume listing = %+v, %v", entries, err)
	}

	var message strings.Builder
	_, _, err = tree.Read("level.dat", 0)
	if err == nil || !strings.Contains(err.Error(), "template t version 1") {
		message.WriteString("missing source in error")
	}

	if message.Len() > 0 {
		t.Error(message.String())
	}
}
