package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPanelSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{
		"RUNTIME_PELICAN_URL": "https://panel.example", "RUNTIME_PELICAN_APPLICATION_KEY": "secret-one",
		"RUNTIME_PELICAN_CLIENT_KEY_FILE": path, "RUNTIME_PELICAN_NODE": "1", "RUNTIME_PELICAN_USER": "2",
		"RUNTIME_PELICAN_EGG": "3", "RUNTIME_PELICAN_INSTALL_LIMIT": "90s",
	}
	lookup := func(name string) string { return environment[name] }
	settings, err := parsePanel("pelican", lookup)
	if err != nil {
		t.Fatal(err)
	}
	if settings.ApplicationKey != "secret-one" || settings.ClientKey != "from-file" || settings.Node != 1 || settings.User != 2 ||
		settings.Egg != 3 || !settings.Create || settings.Install != 90*time.Second || settings.Volumes != "/var/lib/pelican/volumes" {
		t.Errorf("the settings differ")
	}
	for variable, value := range map[string]string{
		"RUNTIME_PELICAN_APPLICATION_KEY": "secret one", "RUNTIME_PELICAN_CLIENT_KEY": "secret-two", "RUNTIME_PELICAN_NODE": "x",
		"RUNTIME_PELICAN_CREATE": "perhaps", "RUNTIME_PELICAN_INSTALL_LIMIT": "-1s", "RUNTIME_PELICAN_CLIENT_KEY_FILE": path + "x",
	} {
		previous := environment[variable]
		environment[variable] = value
		if _, err := parsePanel("pelican", lookup); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", variable, err)
		}
		environment[variable] = previous
	}
}

func TestAdoptNeedsAnInstanceAndAnIdentity(t *testing.T) {
	if err := adopt([]string{"-data", t.TempDir()}, true); err == nil || !strings.Contains(err.Error(), "-instance") {
		t.Errorf("err = %v", err)
	}
	if err := adopt([]string{"-data", t.TempDir()}, false); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Errorf("err = %v", err)
	}
	if err := adopt([]string{"-provider", "vm"}, false); err == nil || !strings.Contains(err.Error(), "unknown provider") {
		t.Errorf("err = %v", err)
	}
}

func TestSplitResolversAcceptsOnlyAddresses(t *testing.T) {
	if resolvers, err := splitResolvers(" 10.0.0.53, ,fd00::53"); err != nil || len(resolvers) != 2 || resolvers[1].String() != "fd00::53" {
		t.Fatalf("resolvers = %v, %v", resolvers, err)
	}
	if resolvers, err := splitResolvers(""); err != nil || resolvers != nil {
		t.Fatalf("resolvers = %v, %v", resolvers, err)
	}
	for _, text := range []string{"dns.example", "10.0.0.53:53", "0.0.0.0", "10.0.0.0/8"} {
		if _, err := splitResolvers(text); err == nil {
			t.Errorf("%q was accepted", text)
		}
	}
}
