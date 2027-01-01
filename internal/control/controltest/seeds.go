package controltest

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Shorter values, such as "first", also occur where they are not secret.
const shortest = 8

const scanWorkers = 8

// scanTimeout bounds a cleanup scan so a stuck database fails the test instead of hanging the whole package.
const scanTimeout = 30 * time.Second

type secret struct {
	plain []byte

	quoted []byte
}

// Seeds are the secret values that a test sent or received. Every test that uses Start fails when one appears in a
// response, a log, or any table, which includes errors, events, and audit records.
type Seeds struct {
	mutex sync.RWMutex

	values map[string]secret
}

// Add marks a value as secret.
func (seeds *Seeds) Add(value string) {
	if seeds == nil || len(value) < shortest {
		return
	}

	quoted, _ := json.Marshal(value)

	seeds.mutex.Lock()

	defer seeds.mutex.Unlock()

	if seeds.values == nil {
		seeds.values = map[string]secret{}
	}

	seeds.values[value] = secret{plain: []byte(value), quoted: quoted[1 : len(quoted)-1]}
}

// Find returns the first secret value in the content, in plain text or as JSON writes it.
func (seeds *Seeds) Find(content []byte) (string, bool) {
	if seeds == nil {
		return "", false
	}

	seeds.mutex.RLock()

	defer seeds.mutex.RUnlock()

	for value, encoded := range seeds.values {
		if bytes.Contains(content, encoded.plain) || bytes.Contains(content, encoded.quoted) {
			return value, true
		}
	}

	return "", false
}

func (seeds *Seeds) empty() bool {
	if seeds == nil {
		return true
	}

	seeds.mutex.RLock()

	defer seeds.mutex.RUnlock()

	return len(seeds.values) == 0
}

// Seeds returns the values that must stay secret in this control plane.
func (control *Control) Seeds() *Seeds {
	return control.seeds
}

// Disclose ends the secrecy of values that a test is about to publish on purpose. It fails the test when one of them has
// already appeared in a log or a table. Every response was checked when it arrived.
func (control *Control) Disclose(t testing.TB, values ...string) {
	t.Helper()

	control.seeds.search(t, control.Pool, control.Logs)

	control.seeds.mutex.Lock()

	defer control.seeds.mutex.Unlock()

	for _, value := range values {
		delete(control.seeds.values, value)
	}
}

// learn marks the secret fields of a request.
func (seeds *Seeds) learn(path string, body []byte) {
	names := []string{"password", "currentPassword", "newPassword", "credential", "clientSecret", "recoveryCode"}

	if proves(path) {
		names = append(names, "code")
	}

	if strings.Contains(path, "/secrets") {
		names = append(names, "value")
	}

	seeds.collect(body, names)
}

// inspect fails the test when a response holds a secret. A new token is returned once, so it counts from then on.
func (seeds *Seeds) inspect(t testing.TB, method string, path string, body []byte) {
	t.Helper()

	if value, found := seeds.Find(body); found && !strings.HasSuffix(path, "/reveal") {
		t.Errorf("%s %s returned the secret value %q", method, path, value)
	}

	names := []string{"token", "secret"}

	if proves(path) {
		names = append(names, "code")
	}

	if strings.HasSuffix(path, "/tokens") {
		names = append(names, "value")
	}

	seeds.collect(body, names)
}

// proves reports whether a code at the path proves an identity. Elsewhere a code names an error.
func proves(path string) bool {
	return strings.HasPrefix(path, "/sessions") || strings.HasPrefix(path, "/sign-in") || strings.HasPrefix(path, "/me")
}

func (seeds *Seeds) collect(body []byte, names []string) {
	var fields map[string]any

	if json.Unmarshal(body, &fields) != nil {
		return
	}

	for _, name := range names {
		if value, ok := fields[name].(string); ok {
			seeds.Add(value)
		}
	}
}

// search looks for secrets in the logs and in every row of every table.
func (seeds *Seeds) search(t testing.TB, pool *pgxpool.Pool, logs *Journal) {
	t.Helper()

	if seeds.empty() {
		return
	}

	if value, found := seeds.Find([]byte(logs.String())); found {
		t.Errorf("the log holds the secret value %q", value)
	}

	// The context of the test ends before its cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)

	defer cancel()

	rows, err := pool.Query(ctx, `
		SELECT format('%I.%I', schemaname, tablename) FROM pg_tables
		WHERE schemaname NOT IN ('pg_catalog', 'information_schema')`)

	if err != nil {
		t.Errorf("list tables: %v", err)

		return
	}

	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		t.Errorf("list tables: %v", err)

		return
	}

	results := make([]error, len(tables))
	jobs := make(chan int, len(tables))

	for index := range tables {
		jobs <- index
	}

	close(jobs)

	var workers sync.WaitGroup

	for range min(scanWorkers, len(tables)) {
		workers.Go(func() {
			for index := range jobs {
				results[index] = seeds.scan(ctx, pool, tables[index])
			}
		})
	}

	workers.Wait()

	for index, table := range tables {
		if err := results[index]; err != nil {
			t.Errorf("table %s: %v", table, err)
		}
	}
}

func (seeds *Seeds) scan(ctx context.Context, pool *pgxpool.Pool, table string) error {
	rows, err := pool.Query(ctx, "SELECT to_jsonb(item)::text FROM "+table+" AS item")

	if err != nil {
		return err
	}

	defer rows.Close()

	for rows.Next() {
		var content string

		if err := rows.Scan(&content); err != nil {
			return err
		}

		if value, found := seeds.Find([]byte(content)); found {
			return fmt.Errorf("a row holds the secret value %q", value)
		}

		if value, found := seeds.decode(content); found {
			return fmt.Errorf("a binary column holds the secret value %q", value)
		}
	}

	return rows.Err()
}

// decode searches binary columns, which JSON shows as hexadecimal text after \x.
func (seeds *Seeds) decode(content string) (string, bool) {
	if !strings.Contains(content, `"\\x`) {
		return "", false
	}

	parts := strings.Split(content, `"\\x`)

	for _, part := range parts[1:] {
		digits, _, _ := strings.Cut(part, `"`)
		binary, err := hex.DecodeString(digits)

		if err != nil {
			continue
		}

		if value, found := seeds.Find(binary); found {
			return value, true
		}
	}

	return "", false
}
