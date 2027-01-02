package settings

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/recovery"
)

const (
	// DestinationLocal and DestinationRemote name the two destinations that an installation can have.
	DestinationLocal = "local"

	DestinationRemote = "s3"

	recoveryPrefix = "RUNTIME_RECOVERY_"

	setupVariable = "RUNTIME_SETUP_TOKEN"
)

// Recovery configures backups of the control plane. Only the operator of the server decides who can read them and where
// they go, because a backup contains the master key. Never log it.
type Recovery struct {
	// Recipients are public keys. Their private parts never reach the server.
	Recipients []string

	// Directory and Remote are independent destinations. Both may be set.
	Directory string

	Remote *asset.Access

	// Files are additional files to include, such as the settings of a reverse proxy.
	Files []string
}

// Destinations returns the names of the configured destinations.
func (settings Recovery) Destinations() []string {
	var names []string

	if settings.Directory != "" {
		names = append(names, DestinationLocal)
	}

	if settings.Remote != nil {
		names = append(names, DestinationRemote)
	}

	return names
}

// Open prepares a destination. It never creates the directory itself, because a missing one is usually a disk that was
// not mounted.
func (settings Recovery) Open(name string) (asset.Backend, error) {
	if name == DestinationRemote && settings.Remote != nil {
		return asset.NewRemote(*settings.Remote), nil
	}

	if name != DestinationLocal || settings.Directory == "" {
		return nil, fmt.Errorf("the destination %s is not configured", name)
	}

	if info, err := os.Stat(settings.Directory); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the directory for backups does not exist: %w", errors.Join(err, fs.ErrNotExist))
	}

	return asset.NewLocal(settings.Directory)
}

// LoadRecovery reads the settings for backups, which also work without those of a server.
func LoadRecovery(lookup func(string) string) (Recovery, []error) {
	settings := Recovery{
		Recipients: split(lookup(recoveryPrefix + "RECIPIENTS")),
		Directory:  strings.TrimSpace(lookup(recoveryPrefix + "DIRECTORY")),
		Files:      split(lookup(recoveryPrefix + "FILES")),
	}

	var problems []error

	if len(settings.Recipients) > 0 {
		if _, err := recovery.ParseRecipients(settings.Recipients); err != nil {
			problems = append(problems, fmt.Errorf("%sRECIPIENTS: %w", recoveryPrefix, err))
		}
	}

	if lookup(recoveryPrefix+"S3_BUCKET") != "" {
		remote, failures := loadAccess(lookup, recoveryPrefix+"S3_")

		settings.Remote = remote
		problems = append(problems, failures...)
	}

	return settings, problems
}

// LoadStorage reads only where assets are stored, for a restoration that has no other settings yet.
func LoadStorage(lookup func(string) string) (Assets, Storage, error) {
	assets, problems := loadAssets(lookup)
	storage, failures := loadStorage(lookup("RUNTIME_STORAGE_FILE"), assets)

	return assets, storage, errors.Join(append(problems, failures...)...)
}

func split(list string) []string {
	var items []string

	for _, text := range strings.Split(list, ",") {
		if text = strings.TrimSpace(text); text != "" {
			items = append(items, text)
		}
	}

	return items
}

// Separate refuses a directory for backups that shares its place with the live data.
func (settings Settings) Separate(directory string) error {
	return errors.Join(Recovery{Directory: directory}.overlap(settings.Assets, settings.Storage, "")...)
}

// overlap refuses destinations that share their place with the live data, because one fault would then destroy both.
func (settings Recovery) overlap(assets Assets, storage Storage, master string) []error {
	var problems []error

	directories := []string{assets.Directory}
	remotes := []*asset.Access{assets.Remote}

	for _, profile := range storage.Profiles {
		directories = append(directories, profile.Directory)

		for _, access := range profile.Remotes {
			remotes = append(remotes, &access)
		}
	}

	if settings.Directory != "" {
		for _, directory := range directories {
			if directory != "" && (contains(settings.Directory, directory) || contains(directory, settings.Directory)) {
				problems = append(problems, errors.New(
					"the directory for backups must not share its place with the storage of the server",
				))

				break
			}
		}

		if master != "" && contains(settings.Directory, master) {
			problems = append(problems, errors.New("the directory for backups must not contain the master key"))
		}
	}

	for _, remote := range remotes {
		if remote != nil && settings.Remote != nil && shares(*settings.Remote, *remote) {
			problems = append(problems, fmt.Errorf(
				"%sS3_BUCKET and %sS3_PREFIX must not share their place with the storage of the server",
				recoveryPrefix, recoveryPrefix,
			))

			break
		}
	}

	return problems
}

// contains reports whether a path is a directory or lies inside it, also through links.
func contains(directory string, name string) bool {
	relative, err := filepath.Rel(resolve(directory), resolve(name))

	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// resolve follows links as far as the path exists.
func resolve(name string) string {
	absolute, err := filepath.Abs(name)

	if err != nil {
		return name
	}

	if real, err := filepath.EvalSymlinks(absolute); err == nil {
		return real
	}

	parent := filepath.Dir(absolute)

	if parent == absolute {
		return absolute
	}

	return filepath.Join(resolve(parent), filepath.Base(absolute))
}

func shares(first asset.Access, second asset.Access) bool {
	if !strings.EqualFold(strings.TrimRight(first.Endpoint, "/"), strings.TrimRight(second.Endpoint, "/")) ||
		first.Bucket != second.Bucket {
		return false
	}

	return strings.HasPrefix(first.Prefix+"/", second.Prefix+"/") || strings.HasPrefix(second.Prefix+"/", first.Prefix+"/") ||
		first.Prefix == "" || second.Prefix == ""
}

// Capture collects what a new server needs to work like this one: the variables of the environment and every file that
// they name. The token for the first administrator is left out, because a restored installation has one. A file that
// cannot be read fails the whole, since a backup without it would not be complete.
func (settings Settings) Capture(environment []string) (recovery.Contents, error) {
	contents := recovery.Contents{Variables: map[string]string{}}
	files := map[string]bool{}

	for _, variable := range environment {
		name, value, _ := strings.Cut(variable, "=")

		if !strings.HasPrefix(name, "RUNTIME_") || name == setupVariable {
			continue
		}

		contents.Variables[name] = value

		if strings.HasSuffix(name, "_FILE") && value != "" {
			files[value] = true
		}
	}

	for _, profile := range settings.Storage.Profiles {
		for _, access := range profile.Remotes {
			files[access.File] = true
		}
	}

	for _, driver := range settings.Drivers {
		files[driver.File] = true
	}

	for _, name := range settings.Recovery.Files {
		files[name] = true
	}

	delete(files, "")

	for _, name := range slices.Sorted(maps.Keys(files)) {
		content, err := os.ReadFile(name)

		var failure *fs.PathError

		// The path is left out, because it may be a secret that was put in its place.
		if errors.As(err, &failure) {
			return recovery.Contents{}, fmt.Errorf("read a file that the settings name: %w", failure.Err)
		}

		if err != nil {
			return recovery.Contents{}, errors.New("a file that the settings name cannot be read")
		}

		contents.Files = append(contents.Files, recovery.File{Path: name, Content: content})
	}

	masters, err := settings.Masters()

	if err != nil {
		return recovery.Contents{}, err
	}

	for _, master := range masters {
		contents.Masters = append(contents.Masters, base64.StdEncoding.EncodeToString(master))
	}

	return contents, nil
}
