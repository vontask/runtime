package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"github.com/vontask/runtime/internal/asset"
)

// ProfileAssets is the name of the profile that the RUNTIME_ASSET settings define.
const ProfileAssets = "assets"

// Storage names the places where files are kept and what each one is used for.
type Storage struct {
	Profiles map[string]Profile

	Purposes map[asset.Purpose]string
}

// Profile is a directory or a bucket. Never log it.
type Profile struct {
	// Directory is empty for a bucket.
	Directory string

	// Remotes holds the access of each purpose that has credentials. They differ only in these.
	Remotes map[asset.Purpose]asset.Access

	// Direct allows clients to upload to the bucket themselves, if the store proves able to verify what they send.
	Direct bool

	// Workspaces lists who may use the profile for imports. Nil means every workspace.
	Workspaces []uuid.UUID
}

type storageFile struct {
	Profiles map[string]profileFile `yaml:"profiles"`

	Purposes map[asset.Purpose]string `yaml:"purposes"`
}

type profileFile struct {
	Kind string `yaml:"kind"`

	Directory string `yaml:"directory"`

	Endpoint string `yaml:"endpoint"`

	Public string `yaml:"public_endpoint"`

	Region string `yaml:"region"`

	Bucket string `yaml:"bucket"`

	Prefix string `yaml:"prefix"`

	Path bool `yaml:"path_style"`

	Direct bool `yaml:"direct_uploads"`

	Credentials map[asset.Purpose]credentialFile `yaml:"credentials"`

	// Workspaces is a node, because an empty list must not mean the same as none.
	Workspaces yaml.Node `yaml:"workspaces"`
}

type credentialFile struct {
	Identifier string `yaml:"access_key_id"`

	File string `yaml:"secret_key_file"`
}

var (
	writable = []asset.Purpose{asset.PurposeAssets, asset.PurposeTransfers, asset.PurposeBackups}

	profilePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

	linePattern = regexp.MustCompile(`line \d+`)

	fieldPattern = regexp.MustCompile(`line \d+: field [A-Za-z0-9_]{1,40} not found`)
)

// loadStorage reads the file that RUNTIME_STORAGE_FILE names. Assets are the settings that define a profile of their own.
func loadStorage(path string, assets Assets) (Storage, []error) {
	if path == "" {
		return Storage{}, nil
	}

	content, err := os.ReadFile(path)

	var failure *fs.PathError

	if errors.As(err, &failure) {
		return Storage{}, []error{fmt.Errorf("RUNTIME_STORAGE_FILE cannot be read: %w", failure.Err)}
	}

	if err != nil {
		return Storage{}, []error{errors.New("RUNTIME_STORAGE_FILE cannot be read")}
	}

	var file storageFile

	decoder := yaml.NewDecoder(bytes.NewReader(content))

	decoder.KnownFields(true)

	if err := decoder.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return Storage{}, []error{describeYAML(err)}
	}

	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return Storage{}, []error{errors.New("RUNTIME_STORAGE_FILE must hold a single YAML document")}
	}

	storage, problems := convertStorage(file)

	if assets.Directory == "" && assets.Remote == nil {
		return storage, problems
	}

	if _, assigned := file.Purposes[asset.PurposeAssets]; assigned {
		problems = append(problems, errors.New(
			"RUNTIME_STORAGE_FILE assigns assets, so remove RUNTIME_ASSET_DIRECTORY and the RUNTIME_ASSET_S3 settings",
		))
	}

	if _, defined := file.Profiles[ProfileAssets]; defined {
		problems = append(problems, errors.New(
			"RUNTIME_STORAGE_FILE defines the profile assets, which RUNTIME_ASSET settings already define",
		))
	}

	return storage, problems
}

// describeYAML names the place of a mistake without the parser's text, which can quote a credential.
func describeYAML(err error) error {
	text := err.Error()

	if field := fieldPattern.FindString(text); field != "" {
		return errors.New("RUNTIME_STORAGE_FILE is not valid: " + field)
	}

	if line := linePattern.FindString(text); line != "" {
		return errors.New("RUNTIME_STORAGE_FILE is not valid at " + line)
	}

	return errors.New("RUNTIME_STORAGE_FILE is not valid YAML")
}

func convertStorage(file storageFile) (Storage, []error) {
	var problems []error

	storage := Storage{Profiles: map[string]Profile{}, Purposes: map[asset.Purpose]string{}}

	for _, name := range slices.Sorted(maps.Keys(file.Profiles)) {
		if !profilePattern.MatchString(name) {
			problems = append(problems, errors.New(
				"the name of a storage profile must consist of lowercase letters, digits, and hyphens",
			))

			continue
		}

		profile, failures := convertProfile(file.Profiles[name])

		for _, failure := range failures {
			problems = append(problems, fmt.Errorf("storage profile %s: %w", name, failure))
		}

		storage.Profiles[name] = profile
	}

	for _, purpose := range slices.Sorted(maps.Keys(file.Purposes)) {
		name := file.Purposes[purpose]

		if !slices.Contains(writable, purpose) {
			problems = append(problems, errors.New(
				"purposes in RUNTIME_STORAGE_FILE can only assign assets, transfers, and backups",
			))

			continue
		}

		profile, defined := storage.Profiles[name]

		if !defined {
			problems = append(problems, fmt.Errorf("the purpose %s names a storage profile that is not defined", purpose))

			continue
		}

		if _, permitted := profile.Remotes[purpose]; !permitted && profile.Directory == "" {
			problems = append(problems, fmt.Errorf("storage profile %s has no credentials for %s", name, purpose))
		}

		storage.Purposes[purpose] = name
	}

	return storage, problems
}

func convertProfile(file profileFile) (Profile, []error) {
	switch file.Kind {
	case "local":
		return convertDirectory(file)
	case "s3":
		return convertBucket(file)
	default:
		return Profile{}, []error{errors.New("kind must be local or s3")}
	}
}

func convertDirectory(file profileFile) (Profile, []error) {
	var problems []error

	if file.Directory == "" {
		problems = append(problems, errors.New("directory is required"))
	}

	foreign := file.Endpoint + file.Public + file.Region + file.Bucket + file.Prefix

	if foreign != "" || file.Path || file.Direct || len(file.Credentials) > 0 || !file.Workspaces.IsZero() {
		problems = append(problems, errors.New("a local profile has only a directory"))
	}

	return Profile{Directory: file.Directory}, problems
}

func convertBucket(file profileFile) (Profile, []error) {
	var problems []error

	shared := asset.Access{
		Bucket:   file.Bucket,
		Endpoint: strings.TrimRight(file.Endpoint, "/"),
		Public:   strings.TrimRight(file.Public, "/"),
		Region:   file.Region,
		Prefix:   strings.Trim(file.Prefix, "/"),
		Path:     file.Path,
	}

	if shared.Region == "" {
		shared.Region = "us-east-1"
	}

	if shared.Bucket == "" {
		problems = append(problems, errors.New("bucket is required"))
	}

	if file.Directory != "" {
		problems = append(problems, errors.New("an s3 profile has no directory"))
	}

	if shared.Endpoint != "" && !isAddress(shared.Endpoint) {
		problems = append(problems, errors.New("endpoint must be an http or https address"))
	}

	if shared.Public != "" && !isAddress(shared.Public) {
		problems = append(problems, errors.New("public_endpoint must be an http or https address"))
	}

	if namesBucket(shared.Endpoint, shared.Bucket) || namesBucket(shared.Public, shared.Bucket) {
		problems = append(problems, errors.New("an endpoint must not end with the name of the bucket"))
	}

	if len(file.Credentials) == 0 {
		problems = append(problems, errors.New("credentials are required for at least one purpose"))
	}

	profile := Profile{Remotes: map[asset.Purpose]asset.Access{}, Direct: file.Direct}

	for _, purpose := range slices.Sorted(maps.Keys(file.Credentials)) {
		if purpose != asset.PurposeImports && !slices.Contains(writable, purpose) {
			problems = append(problems, errors.New("credentials can be for assets, transfers, backups, or imports"))

			continue
		}

		credential := file.Credentials[purpose]
		access := shared

		access.Identifier = credential.Identifier
		access.File = credential.File

		if access.Identifier == "" {
			problems = append(problems, fmt.Errorf("access_key_id for %s is required", purpose))
		}

		secret, err := asset.ReadSecret(access.File)

		if err != nil {
			problems = append(problems, fmt.Errorf("secret_key_file for %s: %w", purpose, err))
		}

		access.Secret = secret
		profile.Remotes[purpose] = access
	}

	workspaces, err := convertWorkspaces(file.Workspaces)

	if err != nil {
		problems = append(problems, err)
	}

	if _, readable := profile.Remotes[asset.PurposeImports]; !readable && !file.Workspaces.IsZero() {
		problems = append(problems, errors.New("workspaces limits imports, so it needs credentials for imports"))
	}

	profile.Workspaces = workspaces

	return profile, problems
}

// convertWorkspaces returns nil only for a setting that is absent. One without an entry is a mistake, since it could
// mean nobody as well as everybody.
func convertWorkspaces(node yaml.Node) ([]uuid.UUID, error) {
	if node.IsZero() {
		return nil, nil
	}

	var texts []string

	if err := node.Decode(&texts); err != nil || len(texts) == 0 {
		return nil, errors.New("workspaces must list the ID of at least one workspace, or be left out")
	}

	workspaces := make([]uuid.UUID, len(texts))

	for index, text := range texts {
		workspace, err := uuid.Parse(text)

		if err != nil {
			return nil, errors.New("workspaces must contain only IDs of workspaces")
		}

		workspaces[index] = workspace
	}

	return workspaces, nil
}
