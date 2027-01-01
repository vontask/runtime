// Package sensitive recognises credentials in configuration, for the agent, the control plane, and the CLI. Findings
// name places and never repeat what stands there.
package sensitive

import (
	"cmp"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

// Kinds name the strongest evidence of a finding.
const (
	KindName = "name"

	KindSection = "section"

	KindAddress = "address"

	KindFormat = "format"

	KindFile = "file"

	KindRandom = "random"

	KindRule = "rule"
)

// The confidence of a finding says how strong its evidence is.
const (
	Certain = "certain"

	Likely = "likely"

	Possible = "possible"
)

// Kinds lists every kind.
func Kinds() []string {
	return []string{KindName, KindSection, KindAddress, KindFormat, KindFile, KindRandom, KindRule}
}

// Confidences lists every confidence, from the strongest.
func Confidences() []string {
	return []string{Certain, Likely, Possible}
}

// Finding is a credential in some content.
type Finding struct {
	protocol.Finding

	// Start and End bound the value in the content that was inspected. Both are -1 when it has no range of its own, and
	// for a value that was not read from a file. They are never sent.
	Start, End int

	// label is the name beside a value in text without structure. References are built from it.
	label []string
}

// Report is the result of inspecting one file.
type Report struct {
	// Findings are ordered by their place in the content.
	Findings []Finding

	// Whole is true when some finding cannot be separated from the text, so that nothing of the text may be shown.
	Whole bool
}

// Detector combines the built-in detection with the rules of one place. It is safe for concurrent use.
type Detector struct {
	rules []protocol.DetectionRule
}

// NewDetector takes the rules in order. The last one that matches decides, except that nothing undoes a mandatory one.
func NewDetector(rules []protocol.DetectionRule) *Detector {
	return &Detector{rules: slices.Clone(rules)}
}

// Name judges a file by its path alone. Such a file need not be read to know that it must be protected.
func (detector *Detector) Name(path string) (Finding, bool) {
	var evidence proof

	if namesCredentials(path) {
		evidence = proof{kind: KindFile, confidence: Likely}
	}

	return detector.decide(path, nil, evidence)
}

// Inspect examines the text of a file. Formats with semantic patches are examined value by value.
func (detector *Detector) Inspect(path string, content []byte) Report {
	whole, protected := detector.Name(path)

	if protected && (whole.Kind != KindFile || !holdsCertificates(content)) {
		whole.Line = 1

		return Report{Findings: []Finding{whole}, Whole: true}
	}

	return detector.Read(path, content)
}

// Read examines a file like Inspect but does not judge it by its name. Use it for a template whose name suggests
// credentials, because references may already have taken their place.
func (detector *Detector) Read(path string, content []byte) Report {
	inspection := inspection{detector: detector, path: path, content: content}

	inspection.examine()

	return inspection.report()
}

// Value examines one value of a patch, and everything within it. Its keys follow the given one.
func (detector *Detector) Value(path string, key []string, value any) []Finding {
	if finding, protected := detector.Name(path); protected {
		finding.Key = slices.Clone(key)
		finding.Reference = VariableName(path, key)

		return []Finding{finding}
	}

	inspection := inspection{detector: detector, path: path}

	inspection.judge(flatten(value, key))

	return inspection.report().Findings
}

// Mask returns a template in which references stand for the values. Other text that looks like a reference is escaped,
// so that the values give back exactly the content. It returns no text when a finding covers all of it.
func (report Report) Mask(content []byte) ([]byte, []protocol.Finding, bool) {
	findings := make([]protocol.Finding, 0, len(report.Findings))

	for _, finding := range report.Findings {
		findings = append(findings, finding.Finding)
	}

	if report.Whole {
		return nil, findings, false
	}

	masked := make([]byte, 0, len(content))
	cursor := 0

	for _, finding := range report.Findings {
		if finding.Start < cursor || finding.End > len(content) {
			return nil, findings, false
		}

		masked = append(masked, resolve.Escape(content[cursor:finding.Start])...)
		masked = append(masked, "${"+finding.Reference+"}"...)
		cursor = finding.End
	}

	return append(masked, resolve.Escape(content[cursor:])...), findings, true
}

// proof is what one layer says about a value. It is empty without evidence.
type proof struct {
	kind, confidence string
}

func (proof proof) weight() int {
	return slices.Index([]string{"", Possible, Likely, Certain}, proof.confidence)
}

func stronger(first proof, second proof) proof {
	if second.weight() > first.weight() {
		return second
	}

	return first
}

// decide applies the rules to what the built-in layers found. An exception for a certain finding must name its place.
func (detector *Detector) decide(path string, key []string, evidence proof) (Finding, bool) {
	finding := Finding{
		Finding: protocol.Finding{Kind: evidence.kind, Confidence: evidence.confidence}, Start: -1, End: -1,
	}
	protected := evidence.confidence != ""
	mandatory := false

	for _, rule := range detector.rules {
		if !covers(rule, path, key) {
			continue
		}

		exact := !strings.ContainsAny(rule.Pattern+strings.Join(rule.Key, ""), "*?[")

		switch {
		case !rule.Ordinary:
			finding.Kind, finding.Confidence, finding.Reference = KindRule, Certain, ""
			protected, mandatory = true, mandatory || rule.Mandatory

			if resolve.ValidVariableName(rule.Variable) {
				finding.Reference = rule.Variable
			}
		case !mandatory && (exact || evidence.confidence != Certain):
			finding.Kind, finding.Confidence, finding.Reference = "", "", ""
			protected = false
		}
	}

	return finding, protected
}

// maps reports whether a rule makes the place a credential, whatever stands there.
func (detector *Detector) maps(path string, key []string) bool {
	finding, protected := detector.decide(path, key, proof{})

	return protected && finding.Kind == KindRule
}

// covers matches a rule for credentials with everything beneath its key as well, because the value may be a mapping.
func covers(rule protocol.DetectionRule, path string, key []string) bool {
	if !matches(strings.Split(rule.Pattern, "/"), strings.Split(path, "/")) {
		return false
	}

	if matches(rule.Key, key) {
		return true
	}

	// An exception without a key is for the whole file. Without a key, a credential is the file itself.
	if len(rule.Key) == 0 {
		return rule.Ordinary
	}

	return !rule.Ordinary && matches(append(slices.Clone(rule.Key), spread), key)
}

// order sorts findings by place, with the longer of two that begin together first.
func order(first Finding, second Finding) int {
	return cmp.Or(cmp.Compare(first.Start, second.Start), cmp.Compare(second.End, first.End))
}

// Exempts reports whether the rules let even a certain credential stand at a place. A rule about the whole file leaves
// none of its keys out.
func (detector *Detector) Exempts(path string, key []string) bool {
	_, protected := detector.decide(path, key, proof{kind: KindFormat, confidence: Certain})

	return !protected && (len(key) == 0 || !detector.maps(path, nil))
}
