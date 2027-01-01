package release_test

import (
	"slices"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func TestProcedureDefaultsMatchTheWorkload(t *testing.T) {
	workload := release.Workload{
		Image:  "app:1",
		User:   "1000:1001",
		Mount:  "/data",
		Limits: release.Limits{MemoryBytes: 64 << 20, CPUMillis: 500, Processes: 100, DiskBytes: 1 << 30},
		Install: &release.Procedure{
			Script: "make",
		},
		Upgrade: &release.Procedure{
			Script: "migrate",
		},
	}

	install := workload.SelectProcedure(release.ProcedureInstall)
	if install == nil || install.Image != "app:1" || install.User != "1000:1001" || install.Mount != "/data" ||
		!slices.Equal(install.Command, []string{"/bin/sh", "-c", "make"}) || install.TimeoutSeconds != release.ProcedureTimeout ||
		install.Limits.MemoryBytes != 64<<20 || install.Limits.CPUMillis != 500 || install.Limits.Processes != 100 ||
		install.Limits.DiskBytes != 1<<30 {
		t.Fatalf("install: %+v", install)
	}

	upgrade := workload.SelectProcedure(release.ProcedureUpgrade)
	if upgrade == nil || !slices.Equal(upgrade.Command, []string{"/bin/sh", "-c", "migrate"}) ||
		upgrade.Limits.MemoryBytes != 64<<20 || upgrade.Limits.CPUMillis != 500 || upgrade.Limits.DiskBytes != 0 {
		t.Fatalf("upgrade: %+v", upgrade)
	}
}

func TestProcedureOwnValuesReplaceTheWorkloadDefaults(t *testing.T) {
	workload := release.Workload{
		Image:  "app:1",
		User:   "1000:1001",
		Mount:  "/data",
		Limits: release.Limits{MemoryBytes: 64 << 20, CPUMillis: 500},
		Install: &release.Procedure{
			Image:          "tools:1",
			Command:        []string{"/bin/bash", "-e"},
			Script:         "make",
			Mount:          "/mnt/server",
			TimeoutSeconds: 60,
			Limits:         release.Limits{CPUMillis: 250},
		},
		Upgrade: &release.Procedure{
			Command: []string{"run", "--upgrade"},
		},
	}

	install := workload.SelectProcedure(release.ProcedureInstall)
	if install == nil || install.Image != "tools:1" || install.User != "" || install.Mount != "/mnt/server" ||
		install.TimeoutSeconds != 60 || !slices.Equal(install.Command, []string{"/bin/bash", "-e", "-c", "make"}) ||
		install.Limits.CPUMillis != 250 || install.Limits.MemoryBytes != 0 {
		t.Fatalf("install: %+v", install)
	}

	upgrade := workload.SelectProcedure(release.ProcedureUpgrade)
	if upgrade == nil || upgrade.Image != "app:1" || upgrade.User != "1000:1001" ||
		!slices.Equal(upgrade.Command, []string{"run", "--upgrade"}) {
		t.Fatalf("upgrade: %+v", upgrade)
	}
}
