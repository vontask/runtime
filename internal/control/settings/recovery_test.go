package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/recovery"
)

func TestBackupsNeverShareThePlaceOfLiveData(t *testing.T) {
	root := t.TempDir()
	assets := Assets{Directory: filepath.Join(root, "assets")}
	remote := asset.Access{Endpoint: "https://s3.example.com", Bucket: "live", Prefix: "runtime"}

	storage := Storage{Profiles: map[string]Profile{
		"bucket": {Remotes: map[asset.Purpose]asset.Access{asset.PurposeBackups: remote}},
	}}

	if err := os.MkdirAll(assets.Directory, 0o700); err != nil {
		t.Fatal(err)
	}

	place := func(bucket string, prefix string) *asset.Access {
		return &asset.Access{Endpoint: "https://S3.example.com/", Bucket: bucket, Prefix: prefix}
	}

	for name, attempt := range map[string]struct {
		settings Recovery
		refused  bool
	}{
		"same directory":   {Recovery{Directory: assets.Directory}, true},
		"inside":           {Recovery{Directory: filepath.Join(assets.Directory, "backups")}, true},
		"around":           {Recovery{Directory: root}, true},
		"beside":           {Recovery{Directory: filepath.Join(root, "assets-backup")}, false},
		"master key":       {Recovery{Directory: filepath.Join(root, "keys")}, true},
		"same prefix":      {Recovery{Remote: place("live", "runtime")}, true},
		"whole bucket":     {Recovery{Remote: place("live", "")}, true},
		"nested prefix":    {Recovery{Remote: place("live", "runtime/backups")}, true},
		"similar prefix":   {Recovery{Remote: place("live", "runtime-backups")}, false},
		"different bucket": {Recovery{Remote: place("backups", "runtime")}, false},
	} {
		problems := attempt.settings.overlap(assets, storage, filepath.Join(root, "keys", "master.key"))

		if (len(problems) > 0) != attempt.refused {
			t.Errorf("%s: %v", name, problems)
		}
	}
}

func TestRecoverySettingsRefusePrivateKeysWithoutRepeatingThem(t *testing.T) {
	private, public, err := recovery.Generate()

	if err != nil {
		t.Fatal(err)
	}

	load := func(recipients string) (Recovery, []error) {
		return LoadRecovery(func(name string) string {
			return map[string]string{"RUNTIME_RECOVERY_RECIPIENTS": recipients}[name]
		})
	}

	_, problems := load(private)

	if len(problems) != 1 || strings.Contains(strings.ToUpper(problems[0].Error()), private) {
		t.Fatalf("a private key returned %d problems", len(problems))
	}

	if settings, problems := load(" " + public + " ,"); len(problems) != 0 || len(settings.Recipients) != 1 {
		t.Fatalf("a public key returned %v", problems)
	}
}

func TestCaptureCollectsWhatTheSettingsName(t *testing.T) {
	secret, extra := filepath.Join(t.TempDir(), "secret"), filepath.Join(t.TempDir(), "Caddyfile")

	for _, name := range []string{secret, extra} {
		if err := os.WriteFile(name, []byte("content of "+filepath.Base(name)), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	settings := Settings{
		Masters:  func() ([][]byte, error) { return [][]byte{make([]byte, 32)}, nil },
		Recovery: Recovery{Files: []string{extra}},
	}

	environment := []string{
		"PATH=/bin", "RUNTIME_SETUP_TOKEN=token", "RUNTIME_ASSET_S3_SECRET_KEY_FILE=" + secret, "RUNTIME_LISTEN=:1",
	}

	contents, err := settings.Capture(environment)

	if err != nil {
		t.Fatal(err)
	}

	if len(contents.Variables) != 2 || len(contents.Files) != 2 || len(contents.Masters) != 1 {
		t.Fatalf("captured %d variables, %d files, %d master keys",
			len(contents.Variables), len(contents.Files), len(contents.Masters))
	}

	settings.Recovery.Files = []string{"/nowhere/private-looking-name"}

	if _, err := settings.Capture(nil); err == nil || strings.Contains(err.Error(), "private-looking") {
		t.Fatalf("a missing file returned %v", err)
	}
}
