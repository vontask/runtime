package server_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/identity"
)

const (
	panelPassword = "panel password"

	// panelHash was made by PHP's password_hash, as in a Pterodactyl panel.
	panelHash = "$2y$10$sy3QKyM32egh8zMUjFo3luzmc5wU/rPOJ4klwWYAotLdTLTmgZn82"
)

func importPassword(t *testing.T, control *controltest.Control, email string, replace bool) {
	t.Helper()

	if err := identity.ImportPassword(t.Context(), control.Pool, email, panelHash, replace); err != nil {
		t.Fatal(err)
	}
}

func refuseImport(t *testing.T, control *controltest.Control, email string, code string) {
	t.Helper()

	err := identity.ImportPassword(t.Context(), control.Pool, email, panelHash, false)

	if err == nil || !strings.HasPrefix(err.Error(), code+":") || strings.Contains(err.Error(), panelHash) {
		t.Fatalf("the import led to %v", err)
	}
}

func stored(t *testing.T, control *controltest.Control, email string) string {
	t.Helper()

	var hash string

	if err := control.Pool.QueryRow(t.Context(), "SELECT password_hash FROM users WHERE email = $1", email).
		Scan(&hash); err != nil {
		t.Fatal(err)
	}

	return hash
}

func TestAnImportedPasswordSignsInAndIsConverted(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	ada, id := addMember(t, control, root, prefix, "ada")
	anonymous := control.Anonymous()
	entry := object{"email": "ada@example.com", "password": panelPassword}

	refuseImport(t, control, "nobody@example.com", "not_found")
	importPassword(t, control, "Ada@example.com", false)
	refuse(t, ada, "unauthenticated", get, "/me", nil)

	if stored(t, control, "ada@example.com") != panelHash {
		t.Fatal("another hash was stored")
	}

	// Neither the earlier password nor a wrong one converts anything, for this account or any other.
	for _, email := range []string{"ada@example.com", "root@example.com", "nobody@example.com"} {
		refuse(t, anonymous, "credentials_rejected", post, "/sessions", object{"email": email, "password": "wrong"})
	}

	refuse(t, anonymous, "credentials_rejected", post, "/sessions",
		object{"email": "ada@example.com", "password": password})

	if stored(t, control, "ada@example.com") != panelHash {
		t.Fatal("a wrong password changed the hash")
	}

	control.Enter(t, "root@example.com")

	// Every one of several simultaneous first sign-ins succeeds, and one of them converts the hash.
	statuses := make([]int, 4)

	var group sync.WaitGroup

	for index := range statuses {
		group.Go(func() { statuses[index] = anonymous.Send(t, http.MethodPost, "/sessions", entry).Status })
	}

	group.Wait()

	for _, status := range statuses {
		if status != http.StatusCreated {
			t.Fatalf("simultaneous sign-ins gave %v", statuses)
		}
	}

	converted := stored(t, control, "ada@example.com")

	if !strings.HasPrefix(converted, "$argon2id$") {
		t.Fatal("the hash was not converted")
	}

	succeed(t, anonymous, 201, post, "/sessions", entry)

	if stored(t, control, "ada@example.com") != converted {
		t.Fatal("a later sign-in converted the hash again")
	}

	const audited = "SELECT count(*) FROM audits WHERE action = $1 AND resource_id = $2"

	// The import is recorded in the installation and the workspace, as a reset is.
	if imports, conversions := count(t, control, audited, "password.imported", id),
		count(t, control, audited, "password.converted", id); imports != 2 || conversions != 1 {
		t.Fatalf("%d imports and %d conversions were recorded", imports, conversions)
	}

	if count(t, control, "SELECT count(*) FROM audits a WHERE a::text LIKE '%$2y$%' OR a::text LIKE '%argon2%'") != 0 {
		t.Fatal("a hash is in the audit log")
	}
}

func TestAnImportDoesNotUndoAPersonsChoice(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")
	ada, _ := addMember(t, control, root, prefix, "ada")
	change := object{"currentPassword": password, "newPassword": "a password of my own"}

	expect[any](t, open(t, control), 201, post, "/sessions", object{"email": "ada@example.com", "password": password})
	succeed(t, ada, 204, put, "/me/password", change)
	refuseImport(t, control, "ada@example.com", "password_set")
	importPassword(t, control, "ada@example.com", true)

	// Repeating an import is harmless until the person has signed in with the password.
	importPassword(t, control, "ada@example.com", false)

	person := open(t, control)

	expect[any](t, person, 201, post, "/sessions", object{"email": "ada@example.com", "password": panelPassword})
	refuseImport(t, control, "ada@example.com", "password_set")

	// The person's own change also accepts an imported password as the current one.
	importPassword(t, control, "ada@example.com", true)
	person = open(t, control)
	expect[any](t, person, 201, post, "/sessions", object{"email": "ada@example.com", "password": panelPassword})
	execute(t, control, "UPDATE users SET password_hash = $1 WHERE email = 'ada@example.com'", panelHash)
	person.refuse(t, "credentials_rejected", put, "/me/password",
		object{"currentPassword": "wrong", "newPassword": "a password of my own"})
	expect[any](t, person, 204, put, "/me/password",
		object{"currentPassword": panelPassword, "newPassword": "a password of my own"})
	refuse(t, control.Anonymous(), "credentials_rejected", post, "/sessions",
		object{"email": "ada@example.com", "password": panelPassword})

	// Without the records from the time of its creation, nobody can tell whether the password was changed.
	addMember(t, control, root, prefix, "bo")
	execute(t, control, "UPDATE users SET created_at = now() - interval '1 year' WHERE email = 'bo@example.com'")
	refuseImport(t, control, "bo@example.com", "password_set")
}

// A password change that commits while a sign-in with the imported password is being checked must survive.
func TestConversionKeepsAConcurrentPasswordChange(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)
	importPassword(t, control, "root@example.com", false)

	own, err := identity.Hash(t.Context(), "a password of my own")

	if err != nil {
		t.Fatal(err)
	}

	tx, err := control.Pool.Begin(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(t.Context()) }()

	// The sign-in still reads the imported hash, and its conversion waits for this transaction.
	if _, err := tx.Exec(t.Context(), "UPDATE users SET password_hash = $1", own); err != nil {
		t.Fatal(err)
	}

	status := make(chan int, 1)

	go func() {
		entry := object{"email": "root@example.com", "password": panelPassword}
		status <- control.Anonymous().Send(t, http.MethodPost, "/sessions", entry).Status
	}()

	const waiting = `
		SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`

	for deadline := time.Now().Add(20 * time.Second); count(t, control, waiting) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the conversion did not wait for the change")
		}
	}

	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := <-status; got != http.StatusUnauthorized {
		t.Fatalf("the replaced password gave %d", got)
	}

	if stored(t, control, "root@example.com") != own {
		t.Fatal("the conversion undid the change")
	}
}

// SFTP answers for an unknown address as for a wrong password, and not with an error that only such an address causes.
func TestSftpRefusesUnknownAddressesLikeWrongPasswords(t *testing.T) {
	control := controltest.Start(t)
	control.Setup(t)

	handler, err := identity.NewHandler(control.Pool, identity.Options{Origin: &url.URL{Scheme: "http", Host: "localhost"}})

	if err != nil {
		t.Fatal(err)
	}

	for _, email := range []string{"root@example.com", "nobody@example.com"} {
		_, _, err := handler.AuthenticateSftpPassword(t.Context(), "192.0.2.9:22", email, "wrong")

		if refused, ok := errors.AsType[*fault.Error](err); !ok || refused.Code != "credentials_rejected" {
			t.Fatalf("%s led to %v", email, err)
		}
	}
}
