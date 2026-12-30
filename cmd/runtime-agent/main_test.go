package main

import (
	"reflect"
	"testing"
)

func TestParsePrefersFlagsToEnvironment(t *testing.T) {
	environment := map[string]string{
		"RUNTIME_SERVER_URL": "https://environment", "RUNTIME_AGENT_LABELS": "region=au, disk = ssd",
		"RUNTIME_PROVIDERS": "files", "RUNTIME_CAPACITY_CPU_MILLIS": "1500", "RUNTIME_ENROLMENT_TOKEN": "token",
	}
	settings, providers, err := parse([]string{"-server", "https://flag"}, func(name string) string { return environment[name] })
	if err != nil {
		t.Fatal(err)
	}
	if settings.Address != "https://flag" || settings.Capacity.CPUMillis != 1500 || settings.Token != "token" {
		t.Fatalf("settings = %+v", settings)
	}
	if !reflect.DeepEqual(settings.Labels, map[string]string{"region": "au", "disk": "ssd"}) || !reflect.DeepEqual(providers, []string{"files"}) {
		t.Fatalf("labels = %v, providers = %v", settings.Labels, providers)
	}
}

func TestParseRejectsInvalidValues(t *testing.T) {
	for name, arguments := range map[string][]string{
		"no server": nil, "labels": {"-server", "https://x", "-labels", "broken"},
		"grace": {"-server", "https://x", "-grace", "soon"}, "extra": {"-server", "https://x", "extra"},
		"concurrency": {"-server", "https://x", "-concurrency", "0"},
	} {
		if _, _, err := parse(arguments, func(string) string { return "" }); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
