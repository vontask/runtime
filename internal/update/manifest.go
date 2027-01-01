package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"
)

const (
	// Format is the only format of a manifest that this build reads.
	Format = 1

	// Repository is where releases are published.
	Repository = "vontask/runtime"

	// ManifestName and BundleName are the files of a release that describe and prove it.
	ManifestName = "release.json"
	BundleName   = "release.json.sigstore.json"

	// ServerImage, AgentImage, and UpdaterImage are the only repositories that an update takes an image from.
	ServerImage  = "ghcr.io/vontask/runtime-server"
	AgentImage   = "ghcr.io/vontask/runtime-agent"
	UpdaterImage = "ghcr.io/vontask/runtime-updater"

	// MinimumSource is the lowest version that can move directly to this source. Raise it when a release can no longer
	// continue from what an earlier one left.
	MinimumSource = "0.0.1-alpha.1"

	// manifestLimit bounds the manifest and its attestation.
	manifestLimit = 4 << 20

	// archiveLimit bounds one archive.
	archiveLimit = 2 << 30
)

var (
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

	imagePattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// Manifest describes one release. The release workflow derives it from the source that it builds.
type Manifest struct {
	Format int `json:"format"`

	Version string `json:"version"`

	Commit string `json:"commit"`

	CreatedAt time.Time `json:"createdAt"`

	Protocol Protocol `json:"protocol"`

	// MinimumSource is the lowest version that can move directly to this one.
	MinimumSource string `json:"minimumSource"`

	Migrations Migrations `json:"migrations"`

	Archives []Archive `json:"archives"`

	Images []Image `json:"images"`
}

// Protocol is the range of agent protocols that the server of a release accepts. Its agent speaks the maximum.
type Protocol struct {
	Minimum int `json:"minimum"`

	Maximum int `json:"maximum"`
}

// Migrations lists what the server of a release contains. Branches number them in separate ranges, so the level alone
// would hide one that is missing below it.
type Migrations struct {
	Level int64 `json:"level"`

	Numbers []int64 `json:"numbers"`
}

// Archive holds the programs for one system.
type Archive struct {
	Name string `json:"name"`

	System string `json:"system"`

	Architecture string `json:"architecture"`

	Size int64 `json:"size"`

	SHA256 string `json:"sha256"`
}

// Image is a container image that covers every supported architecture.
type Image struct {
	Repository string `json:"repository"`

	Digest string `json:"digest"`
}

// DecodeManifest checks everything that needs no comparison with the installation.
func DecodeManifest(content []byte) (Manifest, error) {
	var manifest Manifest

	// The format decides whether the other members can be understood.
	var envelope struct {
		Format int `json:"format"`
	}

	if err := json.Unmarshal(content, &envelope); err != nil {
		return Manifest{}, fmt.Errorf("read release manifest: %w", err)
	}

	if envelope.Format != Format {
		return Manifest{}, fmt.Errorf("the release manifest has format %d, and this build reads %d",
			envelope.Format, Format)
	}

	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("read release manifest: %w", err)
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Manifest{}, errors.New("the release manifest is followed by other content")
	}

	return manifest, manifest.check()
}

func (manifest Manifest) check() error {
	version, err := ParseVersion(manifest.Version)

	if err != nil {
		return err
	}

	source, err := ParseVersion(manifest.MinimumSource)

	if err != nil {
		return fmt.Errorf("minimum source: %w", err)
	}

	if source.Compare(version) > 0 {
		return errors.New("the release requires a newer version than itself")
	}

	if !commitPattern.MatchString(manifest.Commit) {
		return errors.New("the release names no commit")
	}

	if manifest.Protocol.Minimum < 1 || manifest.Protocol.Maximum < manifest.Protocol.Minimum {
		return errors.New("the release has no valid range of agent protocols")
	}

	numbers := manifest.Migrations.Numbers

	if len(numbers) == 0 || !slices.IsSorted(numbers) || numbers[len(numbers)-1] != manifest.Migrations.Level {
		return errors.New("the release lists its migrations incorrectly")
	}

	for _, archive := range manifest.Archives {
		if archive.Name != ArchiveName(manifest.Version, archive.System, archive.Architecture) {
			return fmt.Errorf("the release names an unexpected archive %q", archive.Name)
		}

		if archive.Size < 1 || archive.Size > archiveLimit || !digestPattern.MatchString(archive.SHA256) {
			return fmt.Errorf("the size or digest of %s is not valid", archive.Name)
		}
	}

	for _, image := range manifest.Images {
		if !slices.Contains([]string{ServerImage, AgentImage, UpdaterImage}, image.Repository) ||
			!imagePattern.MatchString(image.Digest) {
			return fmt.Errorf("the release names an unexpected image %q", image.Repository)
		}
	}

	return nil
}

// ArchiveName is the name under which the release workflow publishes an archive.
func ArchiveName(version string, system string, architecture string) string {
	suffix := ".tar.gz"

	if system == "windows" {
		suffix = ".zip"
	}

	return "runtime_" + version + "_" + system + "_" + architecture + suffix
}

// FindArchive returns the archive for a system.
func (manifest Manifest) FindArchive(system string, architecture string) (Archive, error) {
	for _, archive := range manifest.Archives {
		if archive.System == system && archive.Architecture == architecture {
			return archive, nil
		}
	}

	return Archive{}, fmt.Errorf("release %s has no archive for %s/%s", manifest.Version, system, architecture)
}

// FindImage returns the image in a repository by its digest.
func (manifest Manifest) FindImage(repository string) (Image, error) {
	for _, image := range manifest.Images {
		if image.Repository == repository {
			return image, nil
		}
	}

	return Image{}, fmt.Errorf("release %s has no image %s", manifest.Version, repository)
}

// Pending returns the migrations of the release that are not among those applied.
func (manifest Manifest) Pending(applied []int64) []int64 {
	known := make(map[int64]struct{}, len(applied))

	for _, number := range applied {
		known[number] = struct{}{}
	}

	pending := []int64{}

	for _, number := range manifest.Migrations.Numbers {
		if _, exists := known[number]; !exists {
			pending = append(pending, number)
		}
	}

	return pending
}

// ErrUntrusted wraps every reason for which a release is not proved to be genuine.
var ErrUntrusted = errors.New("the release could not be verified")

// ErrOlder and ErrSource say why a genuine release does not fit an installation.
var (
	ErrOlder = errors.New("the release is not above the installed version")

	ErrSource = errors.New("the release needs an intermediate version first")
)

// Fits checks that an installation can move from a version to the release directly.
func (manifest Manifest) Fits(installed string) error {
	target, err := ParseVersion(manifest.Version)

	if err != nil {
		return err
	}

	current, err := ParseVersion(installed)

	if err != nil {
		return fmt.Errorf("the installed version cannot be updated: %w", err)
	}

	if target.Compare(current) <= 0 {
		return fmt.Errorf("%w: %s is installed", ErrOlder, installed)
	}

	minimum, err := ParseVersion(manifest.MinimumSource)

	if err != nil {
		return err
	}

	if current.Compare(minimum) < 0 {
		return fmt.Errorf("%w: update to %s or later before %s", ErrSource, manifest.MinimumSource, manifest.Version)
	}

	return nil
}

// Digest returns the lowercase hexadecimal SHA-256 digest of content.
func Digest(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}
