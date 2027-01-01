package main

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/agent"
)

func TestParsePrefersFlagsToEnvironment(t *testing.T) {
	environment := map[string]string{
		"RUNTIME_SERVER_URL": "https://environment", "RUNTIME_AGENT_LABELS": "region=au, disk = ssd",
		"RUNTIME_PROVIDERS": "files", "RUNTIME_CAPACITY_CPU_MILLIS": "1500", "RUNTIME_ENROLMENT_TOKEN": "token",
		"RUNTIME_SECRET_RETENTION": "never", "RUNTIME_IMAGE_RETENTION": "24h", "RUNTIME_PORT_RANGE": "3000-3010", "RUNTIME_NETWORK_RANGES": "192.168.64.0/20",
		"RUNTIME_IMPORT_ROOTS": "/var/lib/pterodactyl/volumes, /srv/games,",
	}
	settings, chosen, err := parse([]string{"-server", "https://flag"}, func(name string) string { return environment[name] })
	if err != nil {
		t.Fatal(err)
	}
	providers, networks := chosen.providers, chosen.networks
	if len(networks) != 1 || networks[0].String() != "192.168.64.0/20" {
		t.Fatalf("networks = %v", networks)
	}
	if settings.Address != "https://flag" || settings.Capacity.CPUMillis != 1500 || settings.Token != "token" {
		t.Fatalf("settings = %+v", settings)
	}
	if settings.Retention != 30*24*time.Hour || settings.Exposure >= 0 || settings.Ports != (agent.Range{First: 3000, Last: 3010}) || settings.Location != "" {
		t.Fatalf("settings = %+v", settings)
	}
	if !slices.Equal(settings.Imports, []string{"/var/lib/pterodactyl/volumes", "/srv/games"}) {
		t.Fatalf("import roots = %v", settings.Imports)
	}
	if settings.Idle != 24*time.Hour {
		t.Fatalf("images are kept for %v", settings.Idle)
	}
	if len(settings.Commands) != 0 || len(settings.Destinations) != 0 {
		t.Fatalf("hooks may use %v and %v by default", settings.Commands, settings.Destinations)
	}
	if !reflect.DeepEqual(settings.Labels, map[string]string{"region": "au", "disk": "ssd"}) || !reflect.DeepEqual(providers, []string{"files"}) {
		t.Fatalf("labels = %v, providers = %v", settings.Labels, providers)
	}
}

func TestParseRejectsInvalidValues(t *testing.T) {
	for name, arguments := range map[string][]string{
		"no server": nil, "labels": {"-server", "https://x", "-labels", "broken"},
		"grace": {"-server", "https://x", "-grace", "soon"}, "extra": {"-server", "https://x", "extra"},
		"concurrency": {"-server", "https://x", "-concurrency", "0"}, "retention": {"-server", "https://x", "-retention", "0s"},
		"secret retention": {"-server", "https://x", "-secret-retention", "-1h"}, "image retention": {"-server", "https://x", "-image-retention", "0s"}, "ports": {"-server", "https://x", "-ports", "9-3"},
		"public network": {"-server", "https://x", "-networks", "8.8.0.0/16"}, "small network": {"-server", "https://x", "-networks", "10.0.0.0/29"},
		"host bits": {"-server", "https://x", "-networks", "10.0.0.1/16"}, "overlap": {"-server", "https://x", "-networks", "10.0.0.0/16,10.0.1.0/24"},
		"relative hook command": {"-server", "https://x", "-hook-commands", "drain=bin/drain"}, "hook destination": {"-server", "https://x", "-hook-destinations", "localhost"},
		"port zero": {"-server", "https://x", "-ports", "0-10"}, "address": {"-server", "https://x", "-address", "http://x"},
	} {
		if _, _, err := parse(arguments, func(string) string { return "" }); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
