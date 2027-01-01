package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/update"
)

func TestManifestDescribesTheBuiltSource(t *testing.T) {
	const version = "1.2.3-rc.1"

	directory := t.TempDir()

	arguments := []string{
		"-version", version, "-commit", strings.Repeat("a", 40), "-directory", directory,
		"-image", update.ServerImage + "@sha256:" + strings.Repeat("1", 64),
		"-image", update.AgentImage + "@sha256:" + strings.Repeat("2", 64),
	}

	if err := run(arguments); err == nil {
		t.Fatal("a release without an updater image was described")
	}

	arguments = append(arguments, "-image", update.UpdaterImage+"@sha256:"+strings.Repeat("3", 64))

	if err := run(arguments); err == nil {
		t.Fatal("a release without archives was described")
	}

	for _, system := range []string{"linux", "windows", "darwin"} {
		for _, architecture := range []string{"amd64", "arm64"} {
			path := filepath.Join(directory, update.ArchiveName(version, system, architecture))

			if err := os.WriteFile(path, []byte(system+architecture), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := run(arguments); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(filepath.Join(directory, update.ManifestName))

	if err != nil {
		t.Fatal(err)
	}

	manifest, err := update.DecodeManifest(content)

	if err != nil {
		t.Fatal(err)
	}

	if manifest.Protocol.Maximum != protocol.Version || manifest.Protocol.Minimum != protocol.Minimum ||
		manifest.Migrations.Level < 215 || len(manifest.Archives) != 6 || len(manifest.Images) != 3 {
		t.Fatalf("manifest: %+v", manifest)
	}
}
