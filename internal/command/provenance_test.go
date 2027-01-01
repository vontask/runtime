package command

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

func TestTakenVolumesAreNamedWithSourceAndVerification(t *testing.T) {
	captured := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	verified := captured.Add(2 * time.Minute)
	name := "old-world"
	provider := "docker"
	taken := []client.TakenVolume{{
		Volume: "world", SourceVolume: "world", CapturedAt: captured, VerifiedAt: &verified,
		Verification: client.TakenVolumeVerificationVerified,
		Source: &client.TakenVolumeSource{
			InstanceID: uuid.New(), AgentID: uuid.New(), Placement: 4, InstanceName: &name, Provider: &provider,
		},
	}, {
		Volume: "replays", SourceVolume: "replays", CapturedAt: captured,
		Verification: client.TakenVolumeVerificationUnavailable,
	}}
	text := describeTakenVolumes(&taken)
	for _, part := range []string{
		"world from world of old-world", "placement 4", "docker", "verified", "captured 2026-12-31T10:00:00Z",
		"verified 2026-12-31T10:02:00Z", "replays from replays of source unavailable: unavailable",
	} {
		if !strings.Contains(text, part) {
			t.Errorf("description %q lacks %q", text, part)
		}
	}
	if empty := describeTakenVolumes(nil); empty != "" {
		t.Errorf("absent volumes described as %q", empty)
	}
}

func TestProcedureEventsAreNamedInWatchOutput(t *testing.T) {
	code := "install_failed"
	event := client.OperationEvent{
		Stage: "install", Message: "output",
		Procedure: &client.ProcedurePassage{Name: client.Install,
			Phase: client.ProcedurePassagePhaseFailed, Code: &code},
	}
	if text := describeEvent(event); text != "install procedure failed (install_failed): output" {
		t.Errorf("procedure event = %q", text)
	}
	plain := client.OperationEvent{Stage: "prepare", Message: "Preparing the release."}
	if text := describeEvent(plain); text != "prepare: Preparing the release." {
		t.Errorf("plain event = %q", text)
	}
}
