// Command manifest describes the archives and images of a release for the updaters. The release workflow runs it from the
// source of the tag, so the protocol range and the migrations are those of the programs that it built.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/update"
)

// images collects repeated -image flags.
type images []update.Image

func (images *images) String() string {
	return fmt.Sprint(*images)
}

// Set reads a repository and its digest, such as ghcr.io/vontask/runtime-agent@sha256:….
func (images *images) Set(text string) error {
	repository, digest, found := strings.Cut(text, "@")

	if !found {
		return errors.New("an image needs a digest")
	}

	*images = append(*images, update.Image{Repository: repository, Digest: digest})

	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "manifest:", err)
		os.Exit(1)
	}
}

func run(arguments []string) error {
	var pulled images

	flags := flag.NewFlagSet("manifest", flag.ContinueOnError)
	version := flags.String("version", "", "version of the release")
	commit := flags.String("commit", "", "commit that the release was built from")
	directory := flags.String("directory", "dist", "directory with the archives, which receives the manifest")

	flags.Var(&pulled, "image", "image with its digest, once for each component")

	if err := flags.Parse(arguments); err != nil {
		return err
	}

	manifest, err := describe(*version, *commit, *directory, pulled)

	if err != nil {
		return err
	}

	content, err := json.MarshalIndent(manifest, "", "  ")

	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}

	// What an updater would refuse must not be published.
	if _, err := update.DecodeManifest(content); err != nil {
		return err
	}

	return update.WriteFile(filepath.Join(*directory, update.ManifestName), append(content, '\n'), 0o644)
}

func describe(version string, commit string, directory string, pulled []update.Image) (update.Manifest, error) {
	numbers, err := database.Numbers()

	if err != nil {
		return update.Manifest{}, err
	}

	manifest := update.Manifest{
		Format: update.Format, Version: version, Commit: commit, CreatedAt: time.Now().UTC().Truncate(time.Second),
		Protocol:      update.Protocol{Minimum: protocol.Minimum, Maximum: protocol.Version},
		MinimumSource: update.MinimumSource,
		Migrations:    update.Migrations{Level: numbers[len(numbers)-1], Numbers: numbers},
		Images:        pulled,
	}

	for _, repository := range []string{update.ServerImage, update.AgentImage, update.UpdaterImage} {
		if _, err := manifest.FindImage(repository); err != nil {
			return update.Manifest{}, err
		}
	}

	for _, system := range []string{"linux", "windows", "darwin"} {
		for _, architecture := range []string{"amd64", "arm64"} {
			archive := update.Archive{
				Name: update.ArchiveName(version, system, architecture), System: system, Architecture: architecture,
			}

			content, err := os.ReadFile(filepath.Join(directory, archive.Name))

			if err != nil {
				return update.Manifest{}, fmt.Errorf("read archive: %w", err)
			}

			archive.Size, archive.SHA256 = int64(len(content)), update.Digest(content)

			manifest.Archives = append(manifest.Archives, archive)
		}
	}

	return manifest, nil
}
