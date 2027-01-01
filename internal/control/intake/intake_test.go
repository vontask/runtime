package intake_test

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	entered = "Vx7mQp2LzR9tKw4n"

	other = "Zt5gWk9PfJ2rLb7x"
)

// TestExtractionKeepsContent replaces every value and checks that substitution gives back exactly what was entered.
func TestExtractionKeepsContent(t *testing.T) {
	detector := sensitive.NewDetector(nil)

	for path, content := range map[string]string{
		"a.yml":        "# note ${HOME} ${name} $${name}\ndb:\n  password: \"" + entered + "\"  # keep\n",
		"b.properties": "motd=${greeting}\r\nrcon.password=" + entered + "\r\n",
		"c.json":       `{"token": "` + entered + `", "note": "${name}"}`,
		"d.toml":       "[db]\npassword = '" + entered + "'\n",
		"e.conf":       "url postgres://app:" + entered + "@db/app ${name}\n",
		".netrc":       "machine a login b password " + entered + "\n",
	} {
		subject := intake.Subject{Kind: intake.KindFile, Path: path, Content: []byte(content)}
		places := subject.Examine(detector)

		if len(places) != 1 || !places[0].Extractable {
			t.Errorf("%s: the places are %+v", path, intake.Present(places))

			continue
		}

		replaced, err := subject.Replace(places, map[string]string{places[0].ID: "held.value"})

		if err != nil || strings.Contains(string(replaced), entered) {
			t.Errorf("%s became %q: %v", path, replaced, err)
		}

		restored, err := resolve.Substitute(replaced, map[string]string{"held.value": places[0].Secret()})

		if err != nil || string(restored) != content {
			t.Errorf("%s was restored as %q: %v", path, restored, err)
		}

		stored := intake.Subject{Kind: intake.KindFile, Path: path, Content: replaced, Template: true}

		if left := stored.Examine(detector); len(left) != 0 {
			t.Errorf("%s still has %+v", path, intake.Present(left))
		}
	}
}

func TestPatchesExtractOnlyWhatSurvives(t *testing.T) {
	values := map[string]bool{
		`"` + entered + `"`: true, `"Vx7m\"Qp2'LzR9tKw4n"`: false, `"Vx7mQp2L\nzR9tKw4n"`: false,
	}

	for path, supported := range map[string]bool{"a.yml": true, "b.txt": false} {
		for value, plain := range values {
			content := `{"operations":[{"op":"set","path":["db","password"],"value":` + value + `,"expect":"` + entered + `"}]}`
			subject := intake.Subject{Kind: intake.KindPatch, Path: path, Content: []byte(content)}
			places := subject.Examine(sensitive.NewDetector(nil))

			if len(places) != 1 || places[0].Extractable != (supported && plain) {
				t.Errorf("%s with %s: the places are %+v", path, value, intake.Present(places))

				continue
			}

			if !places[0].Extractable {
				continue
			}

			replaced, err := subject.Replace(places, map[string]string{places[0].ID: "held"})

			if err != nil || strings.Contains(string(replaced), entered) || !strings.Contains(string(replaced), "${held}") {
				t.Errorf("the patch became %s: %v", replaced, err)
			}
		}
	}
}

func TestDecisions(t *testing.T) {
	content := "one:\n  password: " + entered + "\ntwo:\n  password: " + other + "\n"
	subject := intake.Subject{Kind: intake.KindFile, Path: "a.yml", Content: []byte(content)}
	detector := sensitive.NewDetector(nil)
	places := subject.Examine(detector)
	choice := intake.NewChoice(&generated.CredentialDecisions{
		All:      new(generated.CredentialExtract),
		Findings: &[]generated.CredentialDecision{{ID: places[1].ID, Action: generated.CredentialAllow}},
	})
	verdict, err := choice.Settle(intake.Policy{}, intake.Memory{}, places)

	if err != nil || len(verdict.Extracted) != 1 || len(verdict.Allowed) != 1 || verdict.Refuse() != nil {
		t.Fatalf("the verdict has other places: %v", err)
	}

	memory := intake.Memory{}

	memory.Recall(detector, subject, []string{places[1].ID})

	if memory.Holds(places[0]) || !memory.Holds(places[1]) {
		t.Error("the wrong value is remembered")
	}

	undecided, _ := intake.NewChoice(nil).Settle(intake.Policy{}, memory, places)

	if found, listed := intake.Detected(undecided.Refuse()); !listed || len(found) != 1 || len(undecided.Kept) != 1 {
		t.Errorf("the refusal lists %+v", found)
	}

	warned, _ := intake.NewChoice(nil).Settle(intake.Policy{Warn: true}, memory, places)

	if len(warned.Warnings) != 1 || warned.Refuse() != nil {
		t.Errorf("the warnings are %+v", intake.Present(warned.Warnings))
	}
}

func TestRulesCoverWholeFiles(t *testing.T) {
	detector := sensitive.NewDetector([]protocol.DetectionRule{{Pattern: "notes.txt"}})
	subject := intake.Subject{Kind: intake.KindFile, Path: "notes.txt", Content: []byte("${held}\n"), Template: true}

	if places := subject.Examine(detector); len(places) != 0 {
		t.Errorf("a file of references has %+v", intake.Present(places))
	}

	subject.Content = []byte("text ${held}\n")

	if places := subject.Examine(detector); len(places) != 1 || places[0].Extractable {
		t.Errorf("the places are %+v", intake.Present(places))
	}
}
