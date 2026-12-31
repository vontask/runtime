package settings_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/settings"
)

func writeSshKey(t *testing.T, key any, mode os.FileMode) string {
	t.Helper()

	var block *pem.Block

	switch value := key.(type) {
	case ed25519.PrivateKey:
		block, _ = ssh.MarshalPrivateKey(value, "")
	case *rsa.PrivateKey:
		block, _ = ssh.MarshalPrivateKey(value, "")
	default:
		t.Fatal("unsupported test key")
	}

	path := filepath.Join(t.TempDir(), "host.key")

	if err := os.WriteFile(path, pem.EncodeToMemory(block), mode); err != nil {
		t.Fatal(err)
	}

	return path
}

func baseSettings(master string) map[string]string {
	return map[string]string{
		"RUNTIME_DATABASE_URL":    "postgres://localhost/runtime",
		"RUNTIME_MASTER_KEY_FILE": master,
	}
}

func TestSftpIsDisabledByDefault(t *testing.T) {
	master := write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n")
	loaded, err := settings.Load(func(name string) string { return baseSettings(master)[name] })

	if err != nil {
		t.Fatal(err)
	}

	if loaded.SFTP.Enabled() || loaded.SFTP.Listen != "" {
		t.Fatalf("SFTP is enabled by default: %+v", loaded.SFTP)
	}
}

func TestSftpSettingsRequireAHostKey(t *testing.T) {
	master := write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n")
	values := baseSettings(master)
	values["RUNTIME_SFTP_LISTEN"] = "127.0.0.1:2022"

	_, err := settings.Load(func(name string) string { return values[name] })

	if err == nil || !strings.Contains(err.Error(), "RUNTIME_SFTP_HOST_KEY_FILE") {
		t.Fatalf("missing host key: %v", err)
	}
}

func TestSftpSettingsRefuseWeakAndEncryptedHostKeys(t *testing.T) {
	master := write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n")

	weak, err := rsa.GenerateKey(rand.Reader, 1024)

	if err != nil {
		t.Fatal(err)
	}

	weakPath := writeSshKey(t, weak, 0o600)

	_, public, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	block, err := ssh.MarshalPrivateKeyWithPassphrase(public, "", []byte("secret"))

	if err != nil {
		t.Fatal(err)
	}

	encryptedPath := filepath.Join(t.TempDir(), "encrypted.key")

	if err := os.WriteFile(encryptedPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"weak": weakPath, "encrypted": encryptedPath} {
		t.Run(name, func(t *testing.T) {
			values := baseSettings(master)
			values["RUNTIME_SFTP_LISTEN"] = "127.0.0.1:2022"
			values["RUNTIME_SFTP_HOST_KEY_FILE"] = path

			_, err := settings.Load(func(name string) string { return values[name] })

			if err == nil || !strings.Contains(err.Error(), "SFTP") {
				t.Fatalf("host key was accepted: %v", err)
			}
		})
	}
}

func TestSftpSettingsAcceptAnEd25519HostKey(t *testing.T) {
	master := write(t, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n")
	_, private, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	path := writeSshKey(t, private, 0o600)
	values := baseSettings(master)
	values["RUNTIME_SFTP_LISTEN"] = "127.0.0.1:2022"
	values["RUNTIME_SFTP_HOST_KEY_FILE"] = path

	loaded, err := settings.Load(func(name string) string { return values[name] })

	if err != nil {
		t.Fatal(err)
	}

	if !loaded.SFTP.Enabled() || loaded.SFTP.Listen != "127.0.0.1:2022" || loaded.SFTP.HostKeyFile != path {
		t.Fatalf("unexpected SFTP settings: %+v", loaded.SFTP)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := settings.Load(func(name string) string { return values[name] }); err == nil {
			t.Fatal("a host key readable by others was accepted")
		}
	}
}
