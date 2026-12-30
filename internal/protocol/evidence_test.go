package protocol

import (
	"encoding/json"
	"testing"
	"time"
)

func TestHashRecordSurvivesTransit(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 123456789, time.FixedZone("AEDT", 11*3600))
	record := Record{ID: "id", Sequence: 4, Previous: "p", Action: ActionDrift, Phase: PhaseObserved, Paths: []string{"a&<b>"}, Count: 2, At: at}
	want, err := HashRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	record.Hash = want
	content, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Record
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatal(err)
	}
	if got, _ := HashRecord(decoded); got != want {
		t.Fatalf("hash = %s, want %s", got, want)
	}
	decoded.Count++
	if got, _ := HashRecord(decoded); got == want {
		t.Fatal("a changed record kept its hash")
	}
}
