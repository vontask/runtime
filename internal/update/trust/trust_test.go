package trust_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
	"github.com/vontask/runtime/internal/update/updatetest"
)

const released = "1.2.3-rc.1"

func encode(t *testing.T, manifest update.Manifest) []byte {
	t.Helper()

	content, err := json.Marshal(manifest)

	if err != nil {
		t.Fatal(err)
	}

	return content
}

func TestVerifyAcceptsOnlyTheReleaseWorkflow(t *testing.T) {
	authority := updatetest.NewAuthority(t)
	verifier := authority.Verifier()
	content := encode(t, updatetest.Describe(released))

	manifest, signature, err := verifier.Verify(t.Context(), released, content,
		authority.Attest(t, updatetest.Genuine(released), content))

	if err != nil {
		t.Fatal(err)
	}

	if manifest.Version != released || signature.Commit != updatetest.Commit {
		t.Fatalf("verified %+v by %+v", manifest, signature)
	}

	cases := map[string]func(*updatetest.Identity){
		"another workflow": func(identity *updatetest.Identity) {
			identity.Subject = strings.Replace(identity.Subject, "release.yml", "ci.yml", 1)
		},
		"another repository name": func(identity *updatetest.Identity) {
			identity.Subject = strings.Replace(identity.Subject, "vontask/runtime", "attacker/runtime", 1)
		},
		"a repository that took the name over": func(identity *updatetest.Identity) { identity.Repository = "1" },
		"an owner that took the name over":     func(identity *updatetest.Identity) { identity.Owner = "1" },
		"another issuer": func(identity *updatetest.Identity) {
			identity.Issuer = "https://accounts.example.com"
		},
		"a branch":             func(identity *updatetest.Identity) { identity.Reference = "refs/heads/main" },
		"another tag":          func(identity *updatetest.Identity) { *identity = updatetest.Genuine("1.2.2") },
		"a self-hosted runner": func(identity *updatetest.Identity) { identity.Runner = "self-hosted" },
		"a manual run":         func(identity *updatetest.Identity) { identity.Trigger = "workflow_dispatch" },
		"another commit": func(identity *updatetest.Identity) {
			identity.Commit = strings.Repeat("f", 40)
		},
	}

	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			identity := updatetest.Genuine(released)

			change(&identity)

			_, _, err := verifier.Verify(t.Context(), released, content, authority.Attest(t, identity, content))

			if !errors.Is(err, update.ErrUntrusted) {
				t.Fatalf("err = %v, want ErrUntrusted", err)
			}
		})
	}
}

func TestVerifyRefusesChangedFiles(t *testing.T) {
	authority := updatetest.NewAuthority(t)
	verifier := authority.Verifier()
	manifest := updatetest.Describe(released)
	content := encode(t, manifest)
	attestation := authority.Attest(t, updatetest.Genuine(released), content)

	manifest.Protocol.Maximum = 9

	changed := encode(t, manifest)
	elsewhere := updatetest.NewAuthority(t).Attest(t, updatetest.Genuine(released), content)

	var damaged map[string]any

	if err := json.Unmarshal(attestation, &damaged); err != nil {
		t.Fatal(err)
	}

	damaged["dsseEnvelope"].(map[string]any)["payload"] = "e30="

	replaced, err := json.Marshal(damaged)

	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		version     string
		content     []byte
		attestation []byte
	}{
		"manifest":            {released, changed, attestation},
		"attestation":         {released, content, replaced},
		"no attestation":      {released, content, nil},
		"unknown authority":   {released, content, elsewhere},
		"other version asked": {"1.2.3", content, attestation},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := verifier.Verify(t.Context(), test.version, test.content, test.attestation)

			if !errors.Is(err, update.ErrUntrusted) {
				t.Fatalf("err = %v, want ErrUntrusted", err)
			}
		})
	}
}

// A manifest that describes another version than its tag was not written by the release workflow.
func TestVerifyRefusesAnotherVersionInTheManifest(t *testing.T) {
	authority := updatetest.NewAuthority(t)
	content := encode(t, updatetest.Describe("9.9.9"))

	_, _, err := authority.Verifier().Verify(t.Context(), released, content,
		authority.Attest(t, updatetest.Genuine(released), content))

	if !errors.Is(err, update.ErrUntrusted) {
		t.Fatalf("err = %v, want ErrUntrusted", err)
	}
}

func TestPublicAuthorityRefusesATestRelease(t *testing.T) {
	authority := updatetest.NewAuthority(t)
	content := encode(t, updatetest.Describe(released))
	attestation := authority.Attest(t, updatetest.Genuine(released), content)

	verifier, err := trust.NewVerifier(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	trust.Isolate(verifier)

	if _, _, err := verifier.Verify(t.Context(), released, content, attestation); !errors.Is(err, update.ErrUntrusted) {
		t.Fatalf("err = %v, want ErrUntrusted", err)
	}
}

// The program is an ordinary build, so it proves that none can trust the authority of a test.
func TestOrdinaryProgramsCannotTrustATestAuthority(t *testing.T) {
	directory, err := os.MkdirTemp(".", "probe-")

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(directory) })

	const program = `package main

import "github.com/vontask/runtime/internal/update/trust"

func main() { trust.NewTestVerifier(nil) }
`

	if err := os.WriteFile(filepath.Join(directory, "main.go"), []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}

	output, err := exec.Command("go", "run", "./"+filepath.ToSlash(directory)).CombinedOutput()

	if err == nil || !strings.Contains(string(output), "a test authority cannot be trusted outside a test") {
		t.Fatalf("the program ended with %v: %s", err, output)
	}
}

func TestFetchRefusesAChangedArchive(t *testing.T) {
	folder := t.TempDir()
	manifest := updatetest.Describe(released)

	updatetest.Pack(t, folder, &manifest, "linux", "amd64", map[string][]byte{"runtime-server": []byte("program")})

	archive := manifest.Archives[0]
	stored := filepath.Join(folder, released, archive.Name)
	target := filepath.Join(t.TempDir(), archive.Name)

	if err := update.Fetch(t.Context(), update.Folder(folder), released, archive, target); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(stored)

	if err != nil {
		t.Fatal(err)
	}

	longer := append(append([]byte{}, content...), 0)

	content[len(content)/2] ^= 1

	for name, changed := range map[string][]byte{"content": content, "size": longer} {
		if err := os.WriteFile(stored, changed, 0o600); err != nil {
			t.Fatal(err)
		}

		err := update.Fetch(t.Context(), update.Folder(folder), released, archive, target)

		if !errors.Is(err, update.ErrUntrusted) {
			t.Errorf("%s: err = %v, want ErrUntrusted", name, err)
		}

		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the refused archive was kept", name)
		}
	}
}
