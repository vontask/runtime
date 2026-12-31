package agent

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"sync"

	extract "github.com/vontask/runtime/internal/capture"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
	detection "github.com/vontask/runtime/internal/sensitive"
)

const reasonCredential = "credential"

// position stands in a key for a place in a list that a patch does not number.
const position = "*"

// sealer keys the digests of files that hold protected content, so that nobody can guess a short value from one. Its
// secret never leaves the machine. After its loss, the same content merely gets another digest.
type sealer struct {
	path string

	mutex  sync.Mutex
	secret []byte
}

type keyring struct {
	Secret []byte `json:"secret"`
}

// seal returns what the control plane sees in place of a digest.
func (sealer *sealer) seal(digest string) (string, error) {
	sealer.mutex.Lock()

	defer sealer.mutex.Unlock()

	if len(sealer.secret) == 0 {
		if err := sealer.load(); err != nil {
			return "", fmt.Errorf("read the key for digests: %w", err)
		}
	}

	sum := hmac.New(sha256.New, sealer.secret)

	sum.Write([]byte(digest))

	return hex.EncodeToString(sum.Sum(nil)), nil
}

func (sealer *sealer) load() error {
	var ring keyring

	err := readRecord(sealer.path, &ring)

	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errCorrupt) {
		return err
	}

	if len(ring.Secret) != sha256.Size {
		ring.Secret = make([]byte, sha256.Size)

		// It never returns an error.
		_, _ = rand.Read(ring.Secret)

		if err := writeRecord(sealer.path, ring); err != nil {
			return err
		}
	}

	sealer.secret = ring.Secret

	return nil
}

// protect removes every credential from a captured change, and keys the digests that would help to guess one.
func (view *view) protect(
	change protocol.Change,
	body captured,
	source extract.Source,
	live []byte,
) (protocol.Change, captured, error) {
	report := view.mandate.detector.Inspect(change.Path, live)

	unknown := source.Withheld != ""

	guarded := unknown || len(report.Findings) > 0 || discloses(source.Secrets, live) ||
		slices.ContainsFunc(change.Withheld, func(item protocol.Withholding) bool {
			return item.Reason == extract.SecretChanged || item.Reason == extract.SecretPresent
		})

	var err error

	if guarded {
		change.Digest, err = view.agent.sealer.seal(change.Digest)
	}

	if err == nil && (unknown || discloses(source.Secrets, source.Rendered)) {
		change.Baseline, err = view.agent.sealer.seal(change.Baseline)
	}

	if err != nil {
		return change, captured{}, err
	}

	shield := &shield{path: change.Path, detector: view.mandate.detector, known: report.Findings}

	for index := range change.Withheld {
		if shield.betrays(change.Withheld[index].Key) {
			change.Withheld[index].Key = nil
		}
	}

	switch change.Form {
	case protocol.FormPatch:
		change, body = shield.amend(change, body)
	case protocol.FormContent:
		change, body = shield.rewrite(change, body)
	}

	return change, body, nil
}

func discloses(secrets [][]byte, content []byte) bool {
	return slices.ContainsFunc(secrets, func(secret []byte) bool {
		return len(secret) > 0 && bytes.Contains(content, secret)
	})
}

// shield replaces the credentials of one change by references. The references are those of the live file, because a
// request for a value names one of them.
type shield struct {
	path     string
	detector *detection.Detector
	known    []detection.Finding

	// escaping is true when text that looks like a reference must be escaped, since the change becomes a template.
	escaping bool

	findings []protocol.Finding
}

// conceal leaves nothing of a change but the fact that it exists.
func (shield *shield) conceal(change protocol.Change, findings []detection.Finding) (protocol.Change, captured) {
	change.Form = protocol.FormWithheld
	change.Findings = nil

	for _, finding := range findings {
		change.Findings = append(change.Findings, finding.Finding)
	}

	change.Withheld = append(change.Withheld, protocol.Withholding{Reason: reasonCredential})

	return change, captured{}
}

// rewrite protects whole text.
func (shield *shield) rewrite(change protocol.Change, body captured) (protocol.Change, captured) {
	report := shield.detector.Inspect(shield.path, body.Content)

	if len(report.Findings) == 0 {
		return change, body
	}

	unknown := slices.ContainsFunc(report.Findings, func(finding detection.Finding) bool {
		return !shield.names(finding.Reference)
	})

	if report.Whole || unknown {
		return shield.conceal(change, report.Findings)
	}

	if !change.Template {
		masked, findings, separable := report.Mask(body.Content)

		if !separable {
			return shield.conceal(change, report.Findings)
		}

		change.Template = true
		change.Findings = findings

		return change, captured{Content: masked}
	}

	var masked []byte

	cursor := 0

	// The text is a template already, so its references and escapes stay as they are.
	for _, finding := range report.Findings {
		if finding.Start < cursor || finding.End > len(body.Content) {
			return shield.conceal(change, report.Findings)
		}

		masked = append(masked, body.Content[cursor:finding.Start]...)
		masked = append(masked, "${"+finding.Reference+"}"...)
		cursor = finding.End

		change.Findings = append(change.Findings, finding.Finding)
	}

	return change, captured{Content: append(masked, body.Content[cursor:]...)}
}

func (shield *shield) names(reference string) bool {
	return reference != "" && slices.ContainsFunc(shield.known, func(finding detection.Finding) bool {
		return finding.Reference == reference
	})
}

// amend protects a patch, one operation at a time. An operation whose credential has no reference is left out.
func (shield *shield) amend(change protocol.Change, body captured) (protocol.Change, captured) {
	derived, err := patch.ParsePatch(body.Patch)

	if err != nil {
		return shield.conceal(change, nil)
	}

	operations, withheld := shield.filter(derived.Operations, change.Template)

	if len(shield.findings) > 0 && !change.Template {
		shield.findings = nil
		shield.escaping = true
		operations, withheld = shield.filter(derived.Operations, false)
		change.Template = true
	}

	change.Findings = shield.findings
	change.Withheld = append(change.Withheld, withheld...)

	if len(operations) == 0 {
		change.Form = protocol.FormWithheld

		return change, captured{}
	}

	content, err := json.Marshal(patch.Patch{Operations: operations})

	if err != nil {
		return shield.conceal(change, nil)
	}

	return change, captured{Patch: content}
}

func (shield *shield) filter(
	operations []patch.Operation,
	template bool,
) ([]patch.Operation, []protocol.Withholding) {
	kept := make([]patch.Operation, 0, len(operations))

	var withheld []protocol.Withholding

	for _, operation := range operations {
		key, clean := shield.address(operation)

		if !clean {
			withheld = append(withheld, protocol.Withholding{Reason: reasonCredential})

			continue
		}

		// What the release had there is known to the control plane, and an old credential is still one.
		if len(operation.Expect) > 0 && len(shield.detector.Value(shield.path, key, operation.Expect)) > 0 {
			operation.Expect = nil
		}

		if len(operation.Value) == 0 {
			kept = append(kept, operation)

			continue
		}

		count := len(shield.findings)
		value, separable := shield.mask(key, operation.Value, template)

		if !separable {
			shield.findings = shield.findings[:count]
			withheld = append(withheld, protocol.Withholding{Reason: reasonCredential, Key: key})

			continue
		}

		operation.Value = value
		kept = append(kept, operation)
	}

	return kept, withheld
}

// address returns the key of an operation. It is not clean when a name or a selector within it is a credential itself.
func (shield *shield) address(operation patch.Operation) ([]string, bool) {
	key := make([]string, 0, len(operation.Path)+1)

	for _, segment := range operation.Path {
		if segment.Match == nil {
			key = append(key, segment.Key)

			continue
		}

		key = append(key, position)

		for name, value := range segment.Match {
			if len(shield.detector.Value(shield.path, append(slices.Clone(key), name), value)) > 0 {
				return nil, false
			}
		}
	}

	if operation.Action == patch.ActionAppend {
		key = append(key, position)
	}

	return key, !shield.betrays(key)
}

// betrays reports whether a name within a key is a credential itself.
func (shield *shield) betrays(key []string) bool {
	return slices.ContainsFunc(key, func(name string) bool {
		return len(shield.detector.Value("", nil, name)) > 0
	})
}

// mask returns the value of an operation with references in place of credentials.
func (shield *shield) mask(key []string, content json.RawMessage, template bool) (json.RawMessage, bool) {
	var value any

	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.UseNumber()

	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}

	found := make(map[string]bool)

	for _, finding := range shield.detector.Value(shield.path, key, content) {
		// Without a key, one of the names in the value is the credential.
		if len(finding.Key) == 0 && len(key) > 0 {
			return nil, false
		}

		found[strings.Join(finding.Key, "\x00")] = true
	}

	masked, separable := shield.replace(key, value, found, template)

	if !separable {
		return nil, false
	}

	encoded, err := json.Marshal(masked)

	return encoded, err == nil
}

func (shield *shield) replace(key []string, value any, found map[string]bool, template bool) (any, bool) {
	if value == nil {
		return nil, true
	}

	if found[strings.Join(key, "\x00")] {
		return shield.refer(key, value)
	}

	switch value := value.(type) {
	case map[string]any:
		masked := make(map[string]any, len(value))

		for name, item := range value {
			replaced, separable := shield.replace(append(slices.Clone(key), name), item, found, template)

			if !separable {
				return nil, false
			}

			masked[shield.escape(name)] = replaced
		}

		return masked, true
	case []any:
		masked := make([]any, len(value))

		for index, item := range value {
			replaced, separable := shield.replace(
				append(slices.Clone(key), strconv.Itoa(index)), item, found, template,
			)

			if !separable {
				return nil, false
			}

			masked[index] = replaced
		}

		return masked, true
	case string:
		// The live file shows more than the patch, but a value that already refers to a secret holds none itself.
		if shield.locate(key) != nil && (!template || len(resolve.Scan([]byte(value))) == 0) {
			return shield.refer(key, value)
		}

		return shield.escape(value), true
	default:
		if shield.locate(key) != nil {
			return shield.refer(key, value)
		}

		return value, true
	}
}

// refer returns the reference for a credential, if the live file gives it one.
func (shield *shield) refer(key []string, value any) (any, bool) {
	finding := shield.locate(key)

	if finding == nil || finding.Reference == "" {
		return nil, false
	}

	format, err := patch.DetectFormat(shield.path)

	// A reference is text, which only YAML can turn back into a number.
	if _, text := value.(string); !text && (err != nil || format != patch.FormatYAML) {
		return nil, false
	}

	shield.findings = append(shield.findings, finding.Finding)

	return "${" + finding.Reference + "}", true
}

// locate returns the only finding of the live file at a key, or nil.
func (shield *shield) locate(key []string) *detection.Finding {
	var located *detection.Finding

	for index := range shield.known {
		finding := &shield.known[index]

		matching := len(key) > 0 && slices.EqualFunc(key, finding.Key, func(wanted, actual string) bool {
			if wanted != position {
				return wanted == actual
			}

			_, err := strconv.Atoi(actual)

			return err == nil
		})

		if !matching {
			continue
		}

		if located != nil {
			return nil
		}

		located = finding
	}

	return located
}

func (shield *shield) escape(text string) string {
	if !shield.escaping {
		return text
	}

	return string(resolve.Escape([]byte(text)))
}
