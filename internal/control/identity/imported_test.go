package identity

import (
	"strings"
	"testing"
)

// Both hashes come from PHP's password_hash, which Pterodactyl uses.
const (
	phpHash = "$2y$10$sy3QKyM32egh8zMUjFo3luzmc5wU/rPOJ4klwWYAotLdTLTmgZn82"

	// phpLong is the hash of 72 letters "a" and the word "tail", which bcrypt ignores.
	phpLong = "$2y$10$NA2mCzzVLYvwj9ORqfq2R.7Ha9QbyDq0SERs2d9E/EQhaZWSeoMGy"
)

func TestImportedFormat(t *testing.T) {
	for _, accepted := range []string{phpHash, phpLong, "$2a$12" + phpHash[6:], "$2b$11" + phpHash[6:]} {
		if !importedFormat.MatchString(accepted) {
			t.Errorf("%s was refused", accepted)
		}
	}

	for name, refused := range map[string]string{
		"empty":                  "",
		"a cost that is weak":    "$2y$09" + phpHash[6:],
		"a cost that is high":    "$2y$13" + phpHash[6:],
		"the highest cost":       "$2y$31" + phpHash[6:],
		"the flawed variant":     "$2x$10" + phpHash[6:],
		"no variant":             "$2$10" + phpHash[6:],
		"a short digest":         phpHash[:59],
		"a long digest":          phpHash + ".",
		"two lines":              phpHash + "\n" + phpHash,
		"a trailing line":        phpHash + "\n",
		"another character":      strings.Replace(phpHash, "/", "-", 1),
		"an impossible salt":     phpHash[:28] + "v" + phpHash[29:],
		"an impossible digest":   phpHash[:59] + "3",
		"one of Runtime's own":   decoy,
		"a password in the open": "panel password",
	} {
		if importedFormat.MatchString(refused) {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestImportedPasswordsAreComparedExactly(t *testing.T) {
	letters := strings.Repeat("a", 72)

	for _, test := range []struct {
		name     string
		hash     string
		password string
		matches  bool
	}{
		{"the password", phpHash, "panel password", true},
		{"another password", phpHash, "panel passwore", false},
		{"no password", phpHash, "", false},
		{"its repetition after a zero byte", phpHash, "panel password\x00panel password", false},
		{"72 bytes", phpLong, letters, true},
		{"a byte more than bcrypt reads", phpLong, letters + "t", false},
		{"a byte less", phpLong, letters[1:], false},
	} {
		t.Run(test.name, func(t *testing.T) {
			matches, err := compare(t.Context(), test.password, test.hash)

			if err != nil {
				t.Fatal(err)
			}

			if matches != test.matches {
				t.Fatalf("matches = %t", matches)
			}
		})
	}
}
