package settings_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func driverSecretFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "driver.secret")

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestDriverConfigurationParsesWithoutExposingSecrets(t *testing.T) {
	secret := driverSecretFile(t, "driver-signing-secret-91\n")
	file := write(t, `
drivers:
  acme:
    endpoint: https://drivers.example.com/
    secret_file: `+secret+`
    timeout: 500ms
    attempts: 2
    networks:
      - 10.1.2.3/8
      - fd00::/8
`)

	loaded, err := loadWith(t, map[string]string{"RUNTIME_DRIVERS_FILE": file})

	if err != nil {
		t.Fatal(err)
	}

	driver, ok := loaded.Drivers["acme"]

	if !ok || driver.Endpoint != "https://drivers.example.com" || string(driver.Secret) != "driver-signing-secret-91" ||
		driver.Timeout != 500*time.Millisecond || driver.Attempts != 2 || driver.AllowHTTP ||
		len(driver.Networks) != 2 || driver.Networks[0].String() != "10.0.0.0/8" {
		t.Fatalf("driver configuration %+v", driver)
	}
}

func TestDriverConfigurationRejectsUnsafeOrIncompleteEntries(t *testing.T) {
	secret := driverSecretFile(t, "driver-signing-secret-91")
	file := write(t, `
drivers:
  fake:
    endpoint: https://drivers.example.com
    secret_file: `+secret+`
  acme:
    endpoint: http://drivers.example.com
    secret_file: `+secret+`
    timeout: 5m
    attempts: 9
    networks:
      - internal
`)

	_, err := loadWith(t, map[string]string{"RUNTIME_DRIVERS_FILE": file})

	if err == nil {
		t.Fatal("invalid driver configuration was accepted")
	}

	for _, expected := range []string{"fake", "acme", "endpoint", "timeout", "attempts", "networks"} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("error does not mention %s: %v", expected, err)
		}
	}

	if strings.Contains(err.Error(), "driver-signing-secret-91") {
		t.Error("the error repeats the driver secret")
	}
}

func TestDriverConfigurationRejectsUnreadableSecretAndMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")

	if _, err := loadWith(t, map[string]string{"RUNTIME_DRIVERS_FILE": missing}); err == nil ||
		!strings.Contains(err.Error(), "RUNTIME_DRIVERS_FILE") {
		t.Errorf("a missing drivers file gave %v", err)
	}

	file := write(t, `
drivers:
  acme:
    endpoint: https://drivers.example.com
    secret_file: `+filepath.Join(t.TempDir(), "missing.secret")+`
`)

	if _, err := loadWith(t, map[string]string{"RUNTIME_DRIVERS_FILE": file}); err == nil ||
		!strings.Contains(err.Error(), "secret_file") {
		t.Errorf("a missing secret file gave %v", err)
	}
}
