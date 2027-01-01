package release

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// SettingLimit bounds the settings of one workload.
const SettingLimit = 50

var (
	// quantity matches text that is nothing but one reference to a whole number that the agent supplies for the panels.
	quantity = regexp.MustCompile(`^\$\{runtime\.panel\.(?:port|memory|swap|disk|cpu|io)\}$`)

	// digits matches what such a reference becomes.
	digits = regexp.MustCompile(`^-?[0-9]+$`)
)

// Setting changes values in a live file that belongs to the application, each time Runtime is about to start it. The
// rest of the file stays as the application left it. A file that does not exist is created. A bounded wildcard path
// changes each existing regular file that matches it and creates none.
type Setting struct {
	Path string `json:"path"`

	// Format is yaml, json, toml, or properties. The file extension decides when it is empty.
	Format string `json:"format,omitempty"`

	// Patch is a semantic patch, as in a patch entry, without expectations. Text in its values may refer to variables
	// that are not secret.
	Patch json.RawMessage `json:"patch"`
}

// Expand returns a copy in which replace has rewritten every text in the values of the patch. Text that consists of one
// reference to a limit or port of the panels becomes a number, as their own parsers write it, except in a properties
// file, which holds only text.
func (setting Setting) Expand(replace func(text string) (string, error)) (Setting, error) {
	var document struct {
		Operations []map[string]json.RawMessage `json:"operations"`
	}

	if err := json.Unmarshal(setting.Patch, &document); err != nil {
		return setting, fmt.Errorf("decode setting: %w", err)
	}

	format := setting.Format

	if format == "" {
		format = strings.ToLower(strings.TrimPrefix(path.Ext(setting.Path), "."))
	}

	convert := func(text string) (any, error) {
		expanded, err := replace(text)

		if err == nil && format != "properties" && quantity.MatchString(text) && digits.MatchString(expanded) {
			return json.Number(expanded), nil
		}

		return expanded, err
	}

	for _, operation := range document.Operations {
		content, present := operation["value"]

		if !present {
			continue
		}

		expanded, err := expandValue(content, convert)

		if err != nil {
			return setting, err
		}

		operation["value"] = expanded
	}

	content, err := json.Marshal(document)

	if err != nil {
		return setting, fmt.Errorf("encode setting: %w", err)
	}

	setting.Patch = content

	return setting, nil
}

func expandValue(content json.RawMessage, replace func(text string) (any, error)) (json.RawMessage, error) {
	var value any

	decoder := json.NewDecoder(bytes.NewReader(content))

	// A number may be larger than a float can hold exactly.
	decoder.UseNumber()

	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode setting: %w", err)
	}

	value, err := expandText(value, replace)

	if err != nil {
		return nil, err
	}

	return json.Marshal(value)
}

func expandText(value any, replace func(text string) (any, error)) (any, error) {
	var err error

	switch current := value.(type) {
	case string:
		return replace(current)
	case []any:
		for index := range current {
			if current[index], err = expandText(current[index], replace); err != nil {
				return nil, err
			}
		}
	case map[string]any:
		for name := range current {
			if current[name], err = expandText(current[name], replace); err != nil {
				return nil, err
			}
		}
	}

	return value, nil
}
