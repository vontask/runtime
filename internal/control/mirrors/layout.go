package mirrors

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// The names of the files and directories of format 1. Changing what one of them means needs another format.
const (
	formatVersion = 1

	fileMirror       = "mirror.json"
	fileReadme       = "README.md"
	fileAttributes   = ".gitattributes"
	fileEnvironments = "environments.json"
	fileSecrets      = "secrets.json"
	fileAssets       = "assets.json"
	fileDatastores   = "datastores.json"
	fileTemplate     = "template.json"
	fileScope        = "scope.json"
	fileEntries      = "entries.json"
	fileVariables    = "variables.json"
	fileWorkload     = "workload.json"

	folderTemplates    = "templates"
	folderScopes       = "scopes"
	folderGeneral      = "general"
	folderEnvironments = "environments"
	folderChildren     = "children"
	folderFiles        = "files"
	folderPatches      = "patches"

	// folderMoved holds content whose own path another entry of the same place needs as a directory.
	folderMoved = "content"
)

const attributes = "* -text\n"

const readme = `# Configuration mirror

Vontask Runtime writes this branch. It is a one-way copy of the published configuration of a workspace, for recovery
when the installation itself is lost. Runtime never reads configuration back from here, so a change made in this
repository has no effect there and stops the mirror until somebody has looked at it.

- Each published revision is one commit, and ` + "`git log`" + ` on a directory shows the history of an application, group, or workspace.
- ` + "`scopes/`" + ` holds groups and applications as they are nested. ` + "`general/`" + ` applies to every environment.
- Secrets appear by name and version only, and assets by digest. Their content is not here.
- An entry with ` + "`withheld`" + ` in ` + "`entries.json`" + ` holds a credential, so its content is left out.

Keep this repository private. To rebuild a workspace, create a mirror with this address in a new workspace and start a
recovery from it.
`

// The types below are the JSON files. Their members are written in alphabetical order, whatever their order is here.

type header struct {
	Format int `json:"format"`

	Workspace place `json:"workspace"`

	Revision edition `json:"revision"`
}

type place struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Slug string `json:"slug"`
}

// edition is the revision that a commit shows. Number is zero before the first one.
type edition struct {
	Number int64 `json:"number"`

	Author *author `json:"author,omitempty"`

	PublishedAt time.Time `json:"publishedAt"`

	Move *move `json:"move,omitempty"`
}

type author struct {
	Kind string `json:"kind"`

	ID *uuid.UUID `json:"id,omitempty"`

	Name string `json:"name"`
}

type move struct {
	Scope uuid.UUID `json:"scopeId"`

	Former uuid.UUID `json:"formerParentId"`

	Parent uuid.UUID `json:"parentId"`
}

type environmentFile struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Slug string `json:"slug"`

	Archived bool `json:"archived"`
}

type scopeFile struct {
	ID uuid.UUID `json:"id"`

	Kind string `json:"kind"`

	Name string `json:"name"`

	Slug string `json:"slug"`

	Archived bool `json:"archived"`
}

type secretFile struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Scope uuid.UUID `json:"scopeId"`

	Environment *uuid.UUID `json:"environmentId,omitempty"`

	Version int `json:"version"`
}

type assetFile struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Scope uuid.UUID `json:"scopeId"`

	Archived bool `json:"archived"`

	Versions []assetVersion `json:"versions"`
}

type assetVersion struct {
	Version int `json:"version"`

	Digest string `json:"digest"`

	Size int64 `json:"size"`
}

type datastoreFile struct {
	ID uuid.UUID `json:"id"`

	Datastore string `json:"datastore"`

	Scope uuid.UUID `json:"scopeId"`

	Environment *uuid.UUID `json:"environmentId,omitempty"`

	Outputs []string `json:"outputs"`
}

type templateFile struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Description string `json:"description"`

	Scope uuid.UUID `json:"scopeId"`

	Archived bool `json:"archived"`

	Versions []templateVersion `json:"versions"`
}

// templateVersion names the digest of the file beside it, or says why it is missing.
type templateVersion struct {
	Version int `json:"version"`

	Digest string `json:"digest,omitempty"`

	Note string `json:"note,omitempty"`

	Withheld string `json:"withheld,omitempty"`

	// Allowed is set where somebody allowed the content to hold a credential.
	Allowed bool `json:"allowed,omitempty"`
}

// entryFile describes one entry. The content is in the named file, and its digest is that of the file as it is. The
// digest of a variable is that of its value.
type entryFile struct {
	ID uuid.UUID `json:"id"`

	Kind string `json:"kind"`

	Path string `json:"path"`

	Revision int64 `json:"revision"`

	Mandatory bool `json:"mandatory,omitempty"`

	Include []uuid.UUID `json:"include,omitempty"`

	Exclude []uuid.UUID `json:"exclude,omitempty"`

	Executable bool `json:"executable,omitempty"`

	Template bool `json:"template,omitempty"`

	File string `json:"file,omitempty"`

	Digest string `json:"digest,omitempty"`

	Size *int64 `json:"size,omitempty"`

	Asset *assetUse `json:"asset,omitempty"`

	Withheld string `json:"withheld,omitempty"`

	Allowed bool `json:"allowed,omitempty"`
}

type assetUse struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Version int `json:"version"`

	Digest string `json:"digest"`
}

type variableFile struct {
	Literal *string `json:"literal,omitempty"`

	Secret *secretUse `json:"secret,omitempty"`
}

// secretUse names a secret. Without a version the newest one applies.
type secretUse struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Version *int `json:"version,omitempty"`
}

// encode writes a value with sorted members and an indentation of two spaces.
func encode(value any) ([]byte, error) {
	compact, err := json.Marshal(value)

	if err != nil {
		return nil, fmt.Errorf("encode mirror file: %w", err)
	}

	var sorted any

	decoder := json.NewDecoder(bytes.NewReader(compact))

	decoder.UseNumber()

	if err := decoder.Decode(&sorted); err != nil {
		return nil, fmt.Errorf("encode mirror file: %w", err)
	}

	var output bytes.Buffer

	encoder := json.NewEncoder(&output)

	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(sorted); err != nil {
		return nil, fmt.Errorf("encode mirror file: %w", err)
	}

	return output.Bytes(), nil
}

// indent lays out a document that people wrote. The order of its members stays, because a patch inserts them in it.
func indent(document []byte) ([]byte, error) {
	var output bytes.Buffer

	if err := json.Indent(&output, bytes.TrimSpace(document), "", "  "); err != nil {
		return nil, fmt.Errorf("lay out document: %w", err)
	}

	output.WriteByte('\n')

	return output.Bytes(), nil
}

// escapePath encodes the segments that Git refuses or gives a meaning to.
func escapePath(path string) string {
	segments := strings.Split(path, "/")

	for index, segment := range segments {
		segments[index] = escapeSegment(segment)
	}

	return strings.Join(segments, "/")
}

func escapeSegment(segment string) string {
	escaped := strings.ReplaceAll(segment, "%", "%25")

	if !reserved(segment) {
		return escaped
	}

	first := string([]rune(escaped)[:1])

	var output strings.Builder

	for _, part := range []byte(first) {
		fmt.Fprintf(&output, "%%%02X", part)
	}

	return output.String() + escaped[len(first):]
}

// reserved reports whether a filesystem could take the name for one that Git uses. Some ignore invisible letters, and
// some give a file a second, shorter name.
func reserved(segment string) bool {
	plain := strings.ToLower(strings.Map(func(letter rune) rune {
		if unicode.Is(unicode.Cf, letter) {
			return -1
		}

		return letter
	}, segment))

	if strings.HasPrefix(plain, ".git") || strings.HasPrefix(plain, "git~") {
		return true
	}

	// The short names of .gitmodules and similar files begin with gi and four digits of a hash.
	return len(plain) > 6 && strings.HasPrefix(plain, "gi") && plain[6] == '~'
}

// slugify makes a directory name of a name that people chose.
func slugify(name string) string {
	slug := strings.Join(strings.FieldsFunc(strings.ToLower(name), func(letter rune) bool {
		return (letter < 'a' || letter > 'z') && (letter < '0' || letter > '9')
	}), "-")

	if slug == "" {
		return "template"
	}

	return slug[:min(len(slug), 60)]
}

// distinguish returns the name, or one with the end of the ID where something else already has it.
func distinguish(taken map[string]bool, name string, id uuid.UUID) string {
	chosen := name

	if taken[chosen] {
		chosen += "-" + id.String()[24:]
	}

	taken[chosen] = true

	return chosen
}
