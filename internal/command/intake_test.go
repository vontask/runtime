package command_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	plainDigest = "0123456789abcdef0123456789abcdef"

	treeDigest = "fedcba9876543210fedcba9876543210.dir"
)

// repository creates a Git repository with one commit. It uses no configuration of whoever runs the test.
func repository(test *testing.T, files map[string]string) string {
	test.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		test.Skip("needs Git")
	}

	directory := test.TempDir()

	for name, content := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			test.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			test.Fatal(err)
		}
	}

	for _, arguments := range [][]string{
		{"init", "-q"}, {"add", "-A", "-f"},
		{"-c", "user.name=Ada", "-c", "user.email=ada@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "one"},
	} {
		command := exec.Command("git", append([]string{"-C", directory, "-c", "core.autocrlf=false"}, arguments...)...)
		command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")

		if output, err := command.CombinedOutput(); err != nil {
			test.Fatalf("git %v: %v: %s", arguments, err, output)
		}
	}

	return directory
}

type sentPointer struct {
	ScopeID string  `json:"scopeId"`
	Path    string  `json:"path"`
	Name    *string `json:"name"`
	Digest  *string `json:"md5"`
	Legacy  *bool   `json:"legacy"`
	Size    *int64  `json:"size"`
	Problem *string `json:"problem"`
}

type sentImport struct {
	Profile  string        `json:"profile"`
	Commit   string        `json:"commit"`
	Label    string        `json:"label"`
	Trial    bool          `json:"dryRun"`
	Pointers []sentPointer `json:"pointers"`
}

func TestImportCommandsMatchContract(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)

	for _, arguments := range [][]string{
		{"import", "list"}, {"import", "get", firstID}, {"import", "entries", firstID, "--state", "blocked"},
		{"import", "cancel", firstID},
	} {
		for _, format := range []string{"table", "json", "yaml", "name"} {
			if result := run.exec(append(arguments, "-o", format)...); result.code != 0 {
				test.Errorf("%v (%s) exited %d: %s", arguments, format, result.code, result.errors)
			}
		}
	}
}

func TestImportReadsPointersOfACommit(test *testing.T) {
	const pointer = "outs:\n- md5: " + plainDigest + "\n  size: 5\n  hash: md5\n  path: "

	directory := repository(test, map[string]string{
		".dvc/config": "[core]\n    remote = main\n['remote \"main\"']\n    url = https://ada:hidden-password@example.com/dvc\n" +
			"['remote \"other\"']\n    url = s3://other\n",
		"nested/.dvc/config":       "[core]\n    remote = main\n['remote \"main\"']\n    version_aware = true\n",
		"nested/a.bin.dvc":         pointer + "a.bin\n",
		"servers/lobby/A.jar.dvc":  pointer + "A.jar\n",
		"servers/lobby/old.dvc":    "wdir: ..\nouts:\n- md5: " + plainDigest + "\n  size: 5\n  path: shared/old.jar\n",
		"servers/arena/world.dvc":  "outs:\n- md5: " + treeDigest + "\n  size: 90\n  nfiles: 3\n  hash: md5\n  path: world\n",
		"servers/arena/remote.dvc": pointer + "remote.bin\n  remote: other\n",
		"servers/arena/plain.dvc":  pointer + "plain.txt\n  cache: false\n",
		"servers/arena/escape.dvc": pointer + "../../../etc/passwd\n",
		"servers/arena/broken.dvc": "outs: [",
		"servers/arena/import.dvc": "outs:\n- etag: abc\n  path: data.bin\n",
		"dvc.lock":                 "schema: '2.0'\n",
		"README.md":                "text\n",
	})

	// What is not committed plays no part.
	if err := os.WriteFile(filepath.Join(directory, "late.dvc"), []byte(pointer+"late\n"), 0o600); err != nil {
		test.Fatal(err)
	}

	var sent sentImport

	stub := newFake(test, func(received call) reply {
		if strings.HasSuffix(received.path, "/asset-imports") {
			if strings.Contains(received.body, "hidden-password") {
				test.Error("the address of the remote was sent")
			}

			sent = sentImport{}

			if err := json.Unmarshal([]byte(received.body), &sent); err != nil {
				test.Error(err)
			}
		}

		return automatic(received)
	})

	run := stub.session(test)
	result := run.exec("asset", "import", directory, "--profile", "dvc", "--scope", firstID, "--map",
		"servers/arena="+otherID, "--name", "servers/arena/world=arena-world", "--dry-run")

	if result.code != 0 || !strings.Contains(result.errors, "dvc.lock") {
		test.Fatalf("exited %d: %s", result.code, result.errors)
	}

	if sent.Profile != "dvc" || len(sent.Commit) != 40 || sent.Label != sent.Commit[:12] || !sent.Trial {
		test.Errorf("sent %+v", sent)
	}

	found := map[string]string{}

	for _, item := range sent.Pointers {
		text := item.ScopeID[:1]

		if item.Digest != nil {
			text += " " + *item.Digest
		}

		if item.Legacy != nil && *item.Legacy {
			text += " legacy"
		}

		if item.Name != nil {
			text += " " + *item.Name
		}

		if item.Problem != nil {
			text += " " + *item.Problem
		}

		found[item.Path] = text
	}

	for path, want := range map[string]string{
		"nested/a.bin":             "2 " + plainDigest + " cloud_versioned",
		"servers/lobby/A.jar":      "2 " + plainDigest,
		"servers/shared/old.jar":   "2 " + plainDigest + " legacy",
		"servers/arena/world":      "3 " + treeDigest + " arena-world",
		"servers/arena/remote.bin": "3 " + plainDigest + " remote_other",
		"servers/arena/plain.txt":  "3 " + plainDigest + " output_uncached",
		"servers/arena/escape.dvc": "3 pointer_invalid",
		"servers/arena/broken.dvc": "3 pointer_invalid",
		"servers/arena/data.bin":   "3 pointer_invalid",
	} {
		if found[path] != want {
			test.Errorf("%s = %q, want %q", path, found[path], want)
		}

		delete(found, path)
	}

	if len(found) != 0 {
		test.Errorf("unexpected pointers: %v", found)
	}

	result = run.exec("asset", "import", directory, "--profile", "dvc", "--scope", firstID, "--path", "servers/arena/",
		"--remote", "other")

	if result.code != 0 || len(sent.Pointers) != 6 {
		test.Fatalf("exited %d with %d pointers: %s", result.code, len(sent.Pointers), result.errors)
	}

	for _, item := range sent.Pointers {
		if item.Path == "servers/arena/remote.bin" && item.Problem != nil {
			test.Error("the chosen remote was refused")
		}

		if item.Path == "servers/arena/world" && (item.Problem == nil || *item.Problem != "remote_other") {
			test.Error("a file of another remote was accepted")
		}
	}

	for _, arguments := range [][]string{
		{"--scope", firstID}, {"--profile", "dvc"}, {"--profile", "dvc", "--scope", firstID, "--commit", "missing"},
		{"--profile", "dvc", "--scope", firstID, "--commit", "--output=x"},
		{"--profile", "dvc", "--scope", firstID, "--name", "typo=a"}, {"--profile", "dvc", "--scope", firstID, "--map", "a"},
		{"--profile", "dvc", "--scope", firstID, "--path", "nowhere"},
	} {
		if result := run.exec(append([]string{"asset", "import", directory}, arguments...)...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}
}

func TestImportReportsWhatIsBlocked(test *testing.T) {
	directory := repository(test, map[string]string{
		"a.jar.dvc": "outs:\n- md5: " + plainDigest + "\n  size: 5\n  hash: md5\n  path: a.jar\n",
	})
	polls := 0

	item := func(state string) map[string]any {
		shown := map[string]any{
			"id": firstID, "profile": "dvc", "commit": strings.Repeat("a", 40), "dryRun": false, "state": state, "files": 1,
			"published": 0, "blocked": 0, "size": 5, "received": 0, "author": map[string]any{"kind": "user", "name": "Ada"},
			"createdAt": "2026-12-31T00:00:00Z", "expiresAt": "2026-12-31T00:00:00Z",
		}

		if state == "incomplete" {
			shown["blocked"], shown["finishedAt"] = 1, "2026-12-31T00:00:00Z"
		}

		return shown
	}

	stub := newFake(test, func(received call) reply {
		switch {
		case received.method == "POST":
			return reply{status: 201, body: item("surveying")}
		case strings.HasSuffix(received.path, "/entries"):
			return reply{body: map[string]any{"items": []any{map[string]any{
				"scopeId": firstID, "path": "a.jar", "name": "a.jar", "directory": false, "state": "blocked", "stored": false,
				"converted": false, "code": "object_missing",
			}}}}
		default:
			polls++

			if polls < 3 {
				return reply{body: item("running")}
			}

			return reply{body: item("incomplete")}
		}
	})

	result := stub.session(test).exec("asset", "import", directory, "--profile", "dvc", "--scope", firstID, "--wait")

	if result.code != 7 || !strings.Contains(result.errors, "a.jar: object_missing") || polls != 3 {
		test.Errorf("exited %d after %d polls: %s", result.code, polls, result.errors)
	}
}
