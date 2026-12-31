package delivery_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
)

// authorise stores a credential for a destination as the API would.
func (f *fixture) authorise(id uuid.UUID, value string) {
	f.Helper()

	err := database.Transact(f.Context(), f.pool, func(tx pgx.Tx) error {
		sealed, err := f.vault.Seal(f.Context(), tx, delivery.Credentials, uuid.Nil, id, 1, value)

		if err != nil {
			return err
		}

		_, err = tx.Exec(
			f.Context(), `UPDATE audit_destinations SET credential_version = 1, ciphertext = $2, nonce = $3,
				wrapped_key = $4, key_nonce = $5, key_id = $6 WHERE id = $1`,
			id, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID,
		)

		return err
	})

	if err != nil {
		f.Fatal(err)
	}
}

// values splits concatenated or newline-delimited JSON documents.
func values(t testing.TB, content []byte) []object {
	t.Helper()

	var found []object

	decoder := json.NewDecoder(bytes.NewReader(content))

	for decoder.More() {
		var value object

		if err := decoder.Decode(&value); err != nil {
			t.Errorf("decode %q: %v", content, err)

			break
		}

		found = append(found, value)
	}

	return found
}

func TestSplunkCollectorHasToAcknowledge(t *testing.T) {
	f := prepare(t)
	target := listen(t)
	pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})

	id := f.register(target.URL)

	f.execute("UPDATE audit_destinations SET format = 'splunk_hec' WHERE id = $1", id)
	f.authorise(id, credential)
	f.record(3)

	var events []object
	var header http.Header

	// The collector takes the events each time, but its answer is wrong at first and then lost.
	answer := func(reply string, lost bool) {
		target.respond(func(w http.ResponseWriter, r *http.Request) bool {
			header = r.Header
			content, _ := io.ReadAll(r.Body)
			events = append(events, values(t, content)...)

			if lost {
				panic(http.ErrAbortHandler)
			}

			_, _ = io.WriteString(w, reply)

			return true
		})
	}

	for index, step := range []struct {
		reply string

		lost bool

		code string
	}{
		{reply: `{"text":"Invalid data format","code":6}`, code: "unacknowledged"},
		{reply: "<html>proxy</html>", code: "unacknowledged"},
		{lost: true, code: "unreachable"},
		{reply: `{"text":"Success","code":0}`},
	} {
		answer(step.reply, step.lost)
		f.execute("UPDATE audit_positions SET next_at = now()")
		f.drain(pump, "https")

		if f.code() != step.code {
			t.Fatalf("attempt %d ended with %q", index, f.code())
		}
	}

	if header.Get("Authorization") != "Splunk "+credential || header.Get("Content-Type") != "application/json" {
		t.Errorf("the collector got %v", header)
	}

	seen := map[float64]int{}

	for _, envelope := range events {
		event := envelope["event"].(map[string]any)

		if envelope["sourcetype"] != "vontask:runtime:audit" || event["chain"] != "installation" ||
			envelope["time"].(float64) < float64(time.Now().Add(-time.Hour).Unix()) {
			t.Fatalf("got %v", envelope)
		}

		seen[event["sequence"].(float64)]++
	}

	if len(seen) != 3 || seen[1] != 4 || seen[2] != 4 || seen[3] != 4 {
		t.Errorf("the collector got %v", seen)
	}
}

func TestElasticDocumentsKeepChainAndSequence(t *testing.T) {
	f := prepare(t)
	target := listen(t)
	pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})

	id := f.register(target.URL)

	f.execute("UPDATE audit_destinations SET format = 'ecs' WHERE id = $1", id)
	f.record(2)

	var documents []object

	target.respond(func(_ http.ResponseWriter, r *http.Request) bool {
		content, _ := io.ReadAll(r.Body)
		documents = values(t, content)

		return true
	})

	f.drain(pump, "https")

	var sequences []float64

	for _, document := range documents {
		event := document["event"].(map[string]any)
		trail := document["vontask"].(map[string]any)["audit"].(map[string]any)

		if document["ecs"].(map[string]any)["version"] != "9.6.0" || trail["chain"] != "installation" ||
			event["action"] != "thing.changed" || event["outcome"] != "success" || event["kind"] != "event" ||
			document["@timestamp"] == nil || event["original"] == "" || event["hash"] == nil {
			t.Fatalf("got %v", document)
		}

		sequences = append(sequences, event["sequence"].(float64))
	}

	if !slices.Equal(sequences, []float64{1, 2}) {
		t.Errorf("got sequences %v", sequences)
	}
}
