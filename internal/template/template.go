// Package template describes reusable applications. A definition is data that the resolver places beneath every other
// configuration. Nothing in it runs until a release that contains it is deployed.
package template

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/protection"
)

const (
	// SizeLimit bounds an encoded definition in bytes.
	SizeLimit = 1 << 20

	fileLimit = 200

	variableLimit = 200
)

// ErrInvalid reports a definition that no version may have.
var ErrInvalid = errors.New("invalid template")

// Reference names one exact version of a template.
type Reference struct {
	ID string `json:"id"`

	Version int `json:"version"`
}

// Definition is the content of one template version, which never changes.
type Definition struct {
	// Workload has the same form as a workload entry, but cannot name another template.
	Workload json.RawMessage `json:"workload,omitempty"`

	Files []File `json:"files,omitempty"`

	Variables []Variable `json:"variables,omitempty"`

	// Protected lists data paths that delegated users cannot read or change while an application pins this version.
	// Its settings paths and volumes are protected as well; see application-templates.md.
	Protected []protection.Pattern `json:"protected,omitempty"`
}

// File becomes part of the release like a file entry. Exactly one of Text and Base64 is set.
type File struct {
	Path string `json:"path"`

	Text *string `json:"text,omitempty"`

	Base64 *string `json:"base64,omitempty"`

	Executable bool `json:"executable,omitempty"`

	Template bool `json:"template,omitempty"`
}

// Content returns the bytes of the file.
func (file File) Content() ([]byte, error) {
	if (file.Text == nil) == (file.Base64 == nil) {
		return nil, fmt.Errorf("%w: file %q needs exactly one of text and base64", ErrInvalid, file.Path)
	}

	if file.Text != nil {
		return []byte(*file.Text), nil
	}

	content, err := base64.StdEncoding.DecodeString(*file.Base64)

	if err != nil {
		return nil, fmt.Errorf("%w: file %q is not valid base64", ErrInvalid, file.Path)
	}

	return content, nil
}

// Parse decodes a definition and checks everything that does not depend on the rest of a configuration.
func Parse(content []byte) (Definition, error) {
	var definition Definition

	if len(content) > SizeLimit {
		return definition, fmt.Errorf("%w: it is larger than 1 MiB", ErrInvalid)
	}

	if !utf8.Valid(content) {
		return definition, fmt.Errorf("%w: it is not valid UTF-8", ErrInvalid)
	}

	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&definition); err != nil {
		return definition, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return definition, fmt.Errorf("%w: something follows the definition", ErrInvalid)
	}

	return definition, definition.check()
}

func (definition Definition) check() error {
	if len(definition.Files) > fileLimit || len(definition.Variables) > variableLimit ||
		len(definition.Protected) > protection.PatternLimit {
		return fmt.Errorf(
			"%w: it may have at most %d files, %d variables, and %d protected paths",
			ErrInvalid, fileLimit, variableLimit, protection.PatternLimit,
		)
	}

	for index, pattern := range definition.Protected {
		if err := protection.Validate(pattern); err != nil {
			return fmt.Errorf("%w: protected.%d: %w", ErrInvalid, index, err)
		}
	}

	for _, file := range definition.Files {
		if _, err := file.Content(); err != nil {
			return err
		}
	}

	names := make(map[string]bool, len(definition.Variables))

	for _, variable := range definition.Variables {
		if names[variable.Name] {
			return fmt.Errorf("%w: variable %q is declared twice", ErrInvalid, variable.Name)
		}

		names[variable.Name] = true

		if err := variable.Check(); err != nil {
			return fmt.Errorf("%w: variable %q: %w", ErrInvalid, variable.Name, err)
		}
	}

	return nil
}
