package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDataDirectoryIsPrivate(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "identity.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Everybody may read what an earlier version left behind.
	open, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := open.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(directory, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, list, nil); err != nil {
		t.Fatal(err)
	}
	describe := func(name string) string {
		t.Helper()
		descriptor, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}

		return descriptor.String()
	}
	if !strings.Contains(describe(path), ";WD)") {
		t.Fatalf("the test did not open the file: %s", describe(path))
	}
	for range 2 {
		if err := protect(directory); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeRecord(filepath.Join(directory, "new.json"), credentials{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{directory, path, filepath.Join(directory, "new.json")} {
		if got := describe(name); strings.Count(got, "(A;") != 3 || strings.Contains(got, ";WD)") || strings.Contains(got, ";BU)") {
			t.Errorf("%s: %s", name, got)
		}
	}
	if !strings.HasPrefix(describe(directory), "D:P") {
		t.Error("the directory still inherits permissions")
	}
}
