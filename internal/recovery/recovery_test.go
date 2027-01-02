package recovery_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/recovery"
)

func check(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func newSigner(t *testing.T, seed byte) *recovery.Signer {
	t.Helper()

	signer, err := recovery.NewSigner(bytes.Repeat([]byte{seed}, recovery.SeedSize))
	check(t, err)

	return signer
}

func newVault(t *testing.T) (recovery.Vault, string) {
	t.Helper()

	directory := t.TempDir()
	backend, err := asset.NewLocal(directory)
	check(t, err)

	return recovery.Vault{Backend: backend}, directory
}

func keyPair(t *testing.T) ([]age.Recipient, []age.Identity, string) {
	t.Helper()

	private, public, err := recovery.Generate()
	check(t, err)

	recipients, err := recovery.ParseRecipients([]string{public})
	check(t, err)

	identities, err := recovery.ParseIdentities(strings.NewReader("# a comment\n" + private + "\n"))
	check(t, err)

	return recipients, identities, private
}

// aged returns an ID that was made in the past.
func aged(age time.Duration) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	stamp := time.Now().Add(-age).UnixMilli()

	for index := range 6 {
		id[index] = byte(stamp >> (40 - 8*index))
	}

	return id
}

func store(t *testing.T, vault recovery.Vault, key string, kind recovery.Kind, content string) recovery.Object {
	t.Helper()

	object, err := vault.Store(t.Context(), key, 0, strings.NewReader(content))
	check(t, err)

	object.Kind = kind

	return object
}

func sign(t *testing.T, vault recovery.Vault, signer *recovery.Signer, manifest recovery.Manifest) {
	t.Helper()

	content, err := signer.Sign(manifest)
	check(t, err)
	check(t, vault.Save(t.Context(), recovery.ManifestKey(manifest.Installation, manifest.ID), content))
}

func listKeys(t *testing.T, vault recovery.Vault) []string {
	t.Helper()

	var keys []string

	check(t, vault.Walk(t.Context(), "", func(found []string) error {
		keys = append(keys, found...)

		return nil
	}))

	return keys
}

func TestContentsOpenOnlyWithTheirKey(t *testing.T) {
	recipients, identities, private := keyPair(t)
	_, strangers, _ := keyPair(t)
	contents := recovery.Contents{Variables: map[string]string{"RUNTIME_X": "plain-value"}, Masters: []string{"master"}}

	sealed, err := recovery.SealContents(contents, recipients)
	check(t, err)

	if bytes.Contains(sealed, []byte("plain-value")) {
		t.Fatal("the contents are readable")
	}

	opened, err := recovery.OpenContents(bytes.NewReader(sealed), identities)
	check(t, err)

	if opened.Variables["RUNTIME_X"] != "plain-value" || !slices.Equal(opened.Masters, contents.Masters) {
		t.Fatalf("contents: %v", opened)
	}

	if _, err := recovery.OpenContents(bytes.NewReader(sealed), strangers); !errors.Is(err, recovery.ErrIdentity) {
		t.Fatalf("a wrong key returned %v", err)
	}

	sealed[len(sealed)-1] ^= 1

	if _, err := recovery.OpenContents(bytes.NewReader(sealed), identities); err == nil {
		t.Fatal("altered contents were accepted")
	}

	// A private key in the place of a public one is refused without being repeated.
	if _, err := recovery.ParseRecipients([]string{private}); err == nil || strings.Contains(err.Error(), private) {
		t.Fatalf("a private key as recipient returned %v", err)
	}
}

func TestManifestsAreAuthentic(t *testing.T) {
	signer, other := newSigner(t, 1), newSigner(t, 2)
	manifest := recovery.Manifest{Format: recovery.Format, ID: aged(0), Installation: uuid.New()}
	key := recovery.ManifestKey(manifest.Installation, manifest.ID)

	content, err := signer.Sign(manifest)
	check(t, err)

	if parsed, err := recovery.Parse(key, content, signer.Public()); err != nil || parsed.Signer != signer.Public() {
		t.Fatalf("own manifest: %v", err)
	}

	elsewhere := recovery.ManifestKey(manifest.Installation, aged(0))

	outside := manifest
	outside.Objects = []recovery.Object{{Key: manifest.Installation.String() + "/../other"}}
	hostile, err := signer.Sign(outside)
	check(t, err)

	newer := manifest
	newer.Format++
	future, err := signer.Sign(newer)
	check(t, err)

	for name, attempt := range map[string]struct {
		key, trusted string
		content      []byte
		expected     error
	}{
		"another signer":    {key, other.Public(), content, recovery.ErrSignature},
		"altered signature": {key, "", bytes.Replace(content, []byte(signer.Public()), []byte(other.Public()), 1), recovery.ErrSignature},
		"renamed backup":    {elsewhere, "", content, recovery.ErrSignature},
		"foreign object":    {key, "", hostile, recovery.ErrSignature},
		"newer format":      {key, "", future, recovery.ErrFormat},
		"no JSON":           {key, "", []byte("x"), recovery.ErrSignature},
	} {
		if _, err := recovery.Parse(attempt.key, attempt.content, attempt.trusted); !errors.Is(err, attempt.expected) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNamesHideDigestsAndDependOnRecipients(t *testing.T) {
	signer, digest := newSigner(t, 1), strings.Repeat("ab", 32)
	name := signer.Name(digest, []string{"b", "a"})

	if name == digest || name != signer.Name(digest, []string{"a", "b"}) {
		t.Fatal("a name must hide the digest and ignore the order of the recipients")
	}

	if name == signer.Name(digest, []string{"a"}) || name == newSigner(t, 2).Name(digest, []string{"a", "b"}) {
		t.Fatal("other recipients or another installation must not share names")
	}
}

func TestRetentionRemovesOnlyWhatNoBackupNeeds(t *testing.T) {
	vault, directory := newVault(t)
	signer, installation := newSigner(t, 1), uuid.New()

	assetAt := func(name string, age time.Duration) string {
		return installation.String() + "/assets/" + name[:2] + "/" + name + "." + aged(age).String()
	}

	old, shared, fresh := strings.Repeat("aa", 32), strings.Repeat("bb", 32), strings.Repeat("cc", 32)
	objects := map[string]recovery.Object{}

	for _, name := range []string{old, shared, fresh} {
		objects[name] = store(t, vault, assetAt(name, 72*time.Hour), recovery.KindAsset, name)
	}

	abandoned := store(t, vault, assetAt(strings.Repeat("dd", 32), 48*time.Hour), recovery.KindAsset, "abandoned")
	arriving := store(t, vault, assetAt(strings.Repeat("ee", 32), time.Hour), recovery.KindAsset, "arriving")
	foreign := store(t, vault, uuid.New().String()+"/assets/aa/"+old+"."+aged(72*time.Hour).String(), recovery.KindAsset, "x")

	var backups []uuid.UUID

	for index, names := range [][]string{{old, shared}, {shared}, {shared, fresh}} {
		id := aged(time.Duration(72-index) * time.Hour)
		manifest := recovery.Manifest{
			Format: recovery.Format, ID: id, Installation: installation,
			CreatedAt: time.Now().Add(-time.Duration(72-index) * time.Hour),
			Objects: []recovery.Object{
				store(t, vault, recovery.DatabaseKey(installation, id), recovery.KindDatabase, id.String()),
			},
		}

		for _, name := range names {
			manifest.Objects = append(manifest.Objects, objects[name])
		}

		sign(t, vault, signer, manifest)

		backups = append(backups, id)
	}

	// A backup that failed recently has no manifest. It neither counts nor disappears at once.
	unfinished := store(t, vault, recovery.DatabaseKey(installation, aged(time.Hour)), recovery.KindDatabase, "unfinished")

	// While a manifest cannot be read, no shared object may go, because it could be needed.
	damaged := recovery.ManifestKey(installation, aged(50*time.Hour))
	check(t, vault.Save(t.Context(), damaged, []byte("damaged")))

	result, err := vault.Prune(t.Context(), installation, signer.Public(), 2)
	check(t, err)

	if !result.Withheld || result.Backups != 1 {
		t.Fatalf("with a damaged manifest: %+v", result)
	}

	if keys := listKeys(t, vault); !slices.Contains(keys, objects[old].Key) || !slices.Contains(keys, damaged) {
		t.Fatal("a damaged manifest must protect shared objects and itself")
	}

	check(t, vault.Discard(t.Context(), damaged))

	result, err = vault.Prune(t.Context(), installation, signer.Public(), 2)
	check(t, err)

	if result.Withheld || result.Backups != 0 {
		t.Fatalf("second retention: %+v", result)
	}

	keys := listKeys(t, vault)
	gone := []string{objects[old].Key, abandoned.Key, recovery.DatabaseKey(installation, backups[0])}
	kept := []string{
		objects[shared].Key, objects[fresh].Key, arriving.Key, foreign.Key, unfinished.Key,
		recovery.ManifestKey(installation, backups[1]), recovery.ManifestKey(installation, backups[2]),
		recovery.DatabaseKey(installation, backups[1]), recovery.DatabaseKey(installation, backups[2]),
	}

	for _, key := range gone {
		if slices.Contains(keys, key) {
			t.Errorf("%s was kept", key)
		}
	}

	for _, key := range kept {
		if !slices.Contains(keys, key) {
			t.Errorf("%s was deleted", key)
		}
	}

	// Another signer's retention deletes nothing that this one made.
	result, err = vault.Prune(t.Context(), installation, newSigner(t, 2).Public(), 1)
	check(t, err)

	if !result.Withheld || result.Backups != 0 || len(listKeys(t, vault)) != len(keys) {
		t.Fatalf("a foreign retention changed something in %s: %+v", directory, result)
	}
}

func TestStoreUsesSeveralPartsAndLeavesNothingAfterAFailure(t *testing.T) {
	vault, _ := newVault(t)
	content := make([]byte, 37<<20)
	_, _ = rand.Read(content)

	key := uuid.New().String() + "/backups/" + aged(0).String() + ".database.age"
	object, err := vault.Store(t.Context(), key, 0, bytes.NewReader(content))
	check(t, err)
	check(t, recovery.Check(t.Context(), vault, object))

	broken := errors.New("broken")
	failing := uuid.New().String() + "/backups/" + aged(0).String() + ".database.age"
	source := io.MultiReader(bytes.NewReader(content), &failure{broken})

	if _, err := vault.Store(t.Context(), failing, 0, source); !errors.Is(err, broken) {
		t.Fatalf("a failing source returned %v", err)
	}

	if keys := listKeys(t, vault); len(keys) != 1 {
		t.Fatalf("keys after a failure: %v", keys)
	}
}

type failure struct {
	cause error
}

func (failure *failure) Read([]byte) (int, error) {
	return 0, failure.cause
}

func TestArchiveReturnsItsObjects(t *testing.T) {
	name := filepath.Join(t.TempDir(), "backup.tar")
	file, err := os.Create(name)
	check(t, err)

	content := make([]byte, 20<<20)
	_, _ = rand.Read(content)

	recorder := recovery.NewRecorder(file)
	object, err := recorder.Store(t.Context(), "a/large", 0, bytes.NewReader(content))
	check(t, err)
	check(t, recorder.Save(t.Context(), "a/small", []byte("small")))
	check(t, recorder.Close())
	check(t, file.Close())

	archive, err := recovery.OpenArchive(name)
	check(t, err)

	defer archive.Close()

	check(t, recovery.Check(t.Context(), archive, object))

	small, err := recovery.Read(context.Background(), archive, "a/small")

	if err != nil || string(small) != "small" {
		t.Fatalf("small object: %q %v", small, err)
	}

	if err := recovery.Check(t.Context(), archive, recovery.Object{Key: "a/none"}); !errors.Is(err, asset.ErrMissing) {
		t.Fatalf("a missing object returned %v", err)
	}

	check(t, os.Truncate(name, 10<<20))

	if cut, err := recovery.OpenArchive(name); err == nil {
		defer cut.Close()

		if err := recovery.Check(t.Context(), cut, object); err == nil {
			t.Fatal("a truncated archive was accepted")
		}
	}
}
