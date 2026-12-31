package sftp_test

import (
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestSftpRespectsProtectedPaths(t *testing.T) {
	e := build(t)
	_, member := e.member("olive")
	e.grant(member.UserID, "operator", nil)

	controltest.Expect[generated.ProtectedPath](t, e.root, 201, post, e.prefix+"/protected-paths", object{
		"scopeId": e.app, "path": "public.txt", "note": "sftp protected",
	})

	connection, client := e.mustConnect("olive@example.com", ssh.Password(controltest.Password))
	defer closeClient(connection, client)

	entries, err := client.ReadDir(e.live(""))
	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range entries {
		if entry.Name() == "public.txt" {
			t.Fatal("a protected file appeared in an SFTP listing")
		}
	}

	if _, err := client.Open(e.live("public.txt")); err == nil {
		t.Fatal("an SFTP read of a protected file succeeded")
	} else if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("SFTP read error = %v", err)
	}

	if err := client.Remove(e.live("public.txt")); err == nil {
		t.Fatal("an SFTP delete of a protected file succeeded")
	}

	if _, err := client.Open(e.live("notes.txt")); err != nil {
		t.Errorf("SFTP read of an ordinary file failed: %v", err)
	}
}
