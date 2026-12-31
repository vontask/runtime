package ledger_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/ledger"
)

var at = time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)

func signer(t *testing.T, fill byte) *ledger.Signer {
	t.Helper()

	signer, err := ledger.NewSigner(bytes.Repeat([]byte{fill}, 32))

	if err != nil {
		t.Fatal(err)
	}

	return signer
}

func TestEncodingIsCanonical(t *testing.T) {
	record := map[string]any{
		"b": int64(1), "a": "<é&\u2028\">\\\n", "Z": nil, "n": json.Number("1.50"),
		"list": []any{true, map[string]any{"y": "1", "x": "2"}},
	}

	expected := `{"Z":null,"a":"<é&` + "\u2028" + `\">\\\u000a","b":1,"list":[true,{"x":"2","y":"1"}],"n":1.50}`

	if actual := string(ledger.Encode(record)); actual != expected {
		t.Fatalf("got %s, want %s", actual, expected)
	}

	if !json.Valid([]byte(expected)) {
		t.Error("the canonical form is not JSON")
	}
}

// These values fix the format. A change to them makes every existing chain and export unverifiable.
func TestFormatIsStable(t *testing.T) {
	const signature = "B3xRh+mik8LPJvvJRp/Y5sbk0P/62OtPbeNJvJhSCY4PdzBc2GJ5eAI3XrNdlPoLKMjoYSievaUaM94x8UxiBQ=="

	link := ledger.Link{}.Extend([]byte(`{"version":1}`))
	checkpoint := signer(t, 7).Sign(ledger.PurposeHead, ledger.Installation, link, at)

	for name, pair := range map[string][2]string{
		"hash":      {link.Hash.String(), "1d01a1de6135819caecd132db360c24303e87d79cc73ec73620aa62718a67e3a"},
		"key":       {checkpoint.KeyID, "e1255143bcc4c90d"},
		"signature": {base64.StdEncoding.EncodeToString(checkpoint.Signature), signature},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s is %s, want %s", name, pair[0], pair[1])
		}
	}
}

func TestSignaturesCoverEveryField(t *testing.T) {
	signer := signer(t, 1)
	original := signer.Sign(ledger.PurposeHead, "chain", ledger.Link{Sequence: 4, Hash: ledger.Hash{1}}, at)

	if !signer.Key().Accepts(original, ledger.PurposeHead, "chain") {
		t.Fatal("a valid checkpoint was refused")
	}

	for name, change := range map[string]func(*ledger.Checkpoint){
		"sequence":  func(checkpoint *ledger.Checkpoint) { checkpoint.Sequence++ },
		"hash":      func(checkpoint *ledger.Checkpoint) { checkpoint.Hash[31]++ },
		"at":        func(checkpoint *ledger.Checkpoint) { checkpoint.At = checkpoint.At.Add(time.Microsecond) },
		"key":       func(checkpoint *ledger.Checkpoint) { checkpoint.KeyID = "0" },
		"signature": func(checkpoint *ledger.Checkpoint) { checkpoint.Signature = nil },
	} {
		changed := original

		change(&changed)

		if signer.Key().Accepts(changed, ledger.PurposeHead, "chain") {
			t.Errorf("a changed %s was accepted", name)
		}
	}

	// Relabelled checkpoints must fail even when the caller expects the new label.
	pruned := original
	pruned.Purpose = ledger.PurposePrune

	moved := original
	moved.Chain = "other"

	if signer.Key().Accepts(pruned, ledger.PurposePrune, "chain") {
		t.Error("a head passed as a pruning")
	}

	if signer.Key().Accepts(moved, ledger.PurposeHead, "other") {
		t.Error("a checkpoint passed for another chain")
	}
}

func TestKeysAreRefusedWhenUnusable(t *testing.T) {
	if _, err := ledger.NewSigner(make([]byte, 31)); err == nil {
		t.Error("a short master key was accepted")
	}

	for _, text := range []string{"", "not base64!", "c2hvcnQ="} {
		if _, err := ledger.Parse(text); err == nil {
			t.Errorf("the public key %q was accepted", text)
		}
	}

	key := signer(t, 1).Key()
	parsed, err := ledger.Parse(base64.StdEncoding.EncodeToString(key.Bytes()) + "\n")

	if err != nil || parsed.ID != key.ID {
		t.Errorf("a valid key did not survive: %v", err)
	}
}

// export writes a file of four records after sequence two.
func export(t *testing.T, signer *ledger.Signer, complete bool) (string, ledger.Checkpoint) {
	t.Helper()

	link := ledger.Link{}.Extend([]byte("1")).Extend([]byte("2"))
	pruned := signer.Sign(ledger.PurposePrune, "chain", link, at)

	header := ledger.Header{Chain: "chain", ID: "id", At: at, Complete: complete, After: 2, Through: 6}

	var output bytes.Buffer
	var start *ledger.Checkpoint

	if complete {
		header.Previous = &link.Hash
		start = &pruned
	}

	writer, err := ledger.NewWriter(&output, signer, header, start)

	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"<a>&", "é\u2028", `"\`, "\x01"} {
		record := ledger.Encode(map[string]any{"name": name})
		link = link.Extend(record)

		if err := writer.Append(link, record); err != nil {
			t.Fatal(err)
		}
	}

	head := signer.Sign(ledger.PurposeHead, "chain", link, at)
	end := &head

	if !complete {
		end = nil
	}

	if err := writer.Close(end); err != nil {
		t.Fatal(err)
	}

	return output.String(), head
}

func inspect(t *testing.T, file string, key ledger.Key, known *ledger.Checkpoint) ledger.Report {
	t.Helper()

	report, err := ledger.Verify(strings.NewReader(file), key, known)

	if err != nil {
		t.Fatal(err)
	}

	if report.Valid != (report.Problem == nil) {
		t.Error("the report contradicts itself")
	}

	return report
}

func TestExportsVerifyOffline(t *testing.T) {
	signer := signer(t, 1)

	for _, complete := range []bool{true, false} {
		file, _ := export(t, signer, complete)
		report := inspect(t, file, signer.Key(), nil)

		if !report.Valid || report.Complete != complete || report.Records != 4 {
			t.Errorf("complete %v: got %+v, problem %+v", complete, report, report.Problem)
		}

		if !complete && strings.Contains(file, `"sequence":3,"hash"`) {
			t.Error("a filtered file has hashes that nothing can check")
		}
	}
}

func TestEveryChangeToAnExportIsFound(t *testing.T) {
	signer := signer(t, 1)

	for _, complete := range []bool{true, false} {
		file, _ := export(t, signer, complete)
		lines := strings.SplitAfter(strings.TrimSuffix(file, "\n"), "\n")

		// Every byte matters except the line ending after the trailer.
		for index := range len(file) - 1 {
			changed := []byte(file)
			changed[index] ^= 1

			report, err := ledger.Verify(bytes.NewReader(changed), signer.Key(), nil)

			if err == nil && report.Valid {
				t.Fatalf("complete %v: a change to byte %d (%q) passed", complete, index, file[index])
			}
		}

		for index := 1; index < len(lines); index++ {
			dropped := strings.Join(append(append([]string{}, lines[:index]...), lines[index+1:]...), "")

			if inspect(t, dropped, signer.Key(), nil).Valid {
				t.Errorf("complete %v: a file without line %d passed", complete, index)
			}

			if inspect(t, strings.Join(lines[:index], ""), signer.Key(), nil).Valid {
				t.Errorf("complete %v: a file cut before line %d passed", complete, index)
			}
		}

		if inspect(t, file+"\n{}", signer.Key(), nil).Valid {
			t.Errorf("complete %v: a file with an extra line passed", complete)
		}
	}
}

func TestExportsAreComparedWithOtherEvidence(t *testing.T) {
	first := signer(t, 1)
	file, head := export(t, first, true)

	if !inspect(t, file, first.Key(), &head).Valid {
		t.Error("the matching checkpoint was refused")
	}

	forged := head
	forged.Hash[0]++

	if problem := inspect(t, file, first.Key(), &forged).Problem; problem == nil ||
		problem.Code != ledger.CodeDiverged {
		t.Errorf("a different checkpoint gave %+v", problem)
	}

	later := head
	later.Sequence++

	if problem := inspect(t, file, first.Key(), &later).Problem; problem == nil ||
		problem.Code != ledger.CodeDiverged {
		t.Errorf("a checkpoint beyond the file gave %+v", problem)
	}

	if problem := inspect(t, file, signer(t, 2).Key(), nil).Problem; problem == nil ||
		problem.Code != ledger.CodeKey {
		t.Errorf("another key gave %+v", problem)
	}

	if _, err := ledger.Verify(strings.NewReader("{}\n"), first.Key(), nil); err == nil {
		t.Error("a file that is no export was accepted")
	}
}
