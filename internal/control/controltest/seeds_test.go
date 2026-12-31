package controltest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/databasetest"
)

// recorder keeps failures instead of failing the test.
type recorder struct {
	testing.TB

	failures []string
}

func (recorder *recorder) Helper() {}

func (recorder *recorder) Errorf(format string, arguments ...any) {
	recorder.failures = append(recorder.failures, fmt.Sprintf(format, arguments...))
}

// A scan that finds nothing means little unless it finds what was planted.
func TestSearchFindsPlantedSecrets(t *testing.T) {
	const secret = `planted "value" 81`

	pool := databasetest.Open(t)
	seeds := &Seeds{}
	logs := &Journal{}
	found := &recorder{TB: t}

	seeds.learn("/workspaces/w/secrets", []byte(`{"name": "a", "value": "planted \"value\" 81"}`))
	seeds.search(found, pool, logs)

	if len(found.failures) != 0 {
		t.Fatalf("an empty server failed: %v", found.failures)
	}

	for _, statement := range []string{
		"CREATE TABLE planted_text (content text)",
		"CREATE TABLE planted_json (content jsonb)",
		"CREATE TABLE planted_bytes (content bytea)",
	} {
		if _, err := pool.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}

	for table, value := range map[string]any{
		"planted_text": "a " + secret, "planted_json": map[string]string{"b": secret}, "planted_bytes": []byte(secret),
	} {
		if _, err := pool.Exec(t.Context(), "INSERT INTO "+table+" VALUES ($1)", value); err != nil {
			t.Fatal(err)
		}
	}

	fmt.Fprintf(logs, "failed: %s\n", secret)
	seeds.search(found, pool, logs)
	seeds.inspect(found, http.MethodGet, "/workspaces/w/secrets", []byte(`{"value":"planted \"value\" 81"}`))
	seeds.inspect(found, http.MethodPost, "/secrets/s/versions/1/reveal", []byte(`{"value":"planted \"value\" 81"}`))

	for _, place := range []string{"the log", "planted_text", "planted_json", "planted_bytes", "GET /workspaces/w/secrets"} {
		if !slices.ContainsFunc(found.failures, func(failure string) bool { return strings.Contains(failure, place) }) {
			t.Errorf("the secret in %s was missed", place)
		}
	}

	if len(found.failures) != 5 {
		t.Errorf("got %q", found.failures)
	}
}
