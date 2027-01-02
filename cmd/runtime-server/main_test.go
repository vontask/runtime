package main

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
)

func TestImportPasswordReadsStandardInput(t *testing.T) {
	const hash = "$2y$10$sy3QKyM32egh8zMUjFo3luzmc5wU/rPOJ4klwWYAotLdTLTmgZn82"

	address := databasetest.Address(t)
	t.Setenv("RUNTIME_DATABASE_URL", address)

	pool, err := database.Open(t.Context(), address)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	if _, err := pool.Exec(t.Context(), `
		INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'ada@example.com', 'Ada')`); err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		arguments []string
		input     string
	}{
		"no address":           {nil, hash},
		"a hash as argument":   {[]string{"ada@example.com", hash}, ""},
		"no input":             {[]string{"ada@example.com"}, ""},
		"more than one hash":   {[]string{"ada@example.com"}, hash + "\n" + hash},
		"an account not known": {[]string{"bo@example.com"}, hash},
	} {
		if err := adopt(t.Context(), test.arguments, strings.NewReader(test.input)); err == nil ||
			strings.Contains(err.Error(), hash) {
			t.Fatalf("%s: %v", name, err)
		}
	}

	if err := adopt(t.Context(), []string{"ada@example.com"}, strings.NewReader(hash+"\r\n")); err != nil {
		t.Fatal(err)
	}

	var stored string

	if err := pool.QueryRow(t.Context(), "SELECT password_hash FROM users").Scan(&stored); err != nil {
		t.Fatal(err)
	}

	if stored != hash {
		t.Fatal("another hash was stored")
	}
}
