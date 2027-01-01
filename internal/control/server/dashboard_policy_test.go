package server

import (
	"strings"
	"testing"
)

func TestDashboardPolicyAllowsOnlyOwnFrames(t *testing.T) {
	if !strings.Contains(contentPolicy, "frame-src 'self'") {
		t.Fatalf("dashboard policy lacks frame-src 'self': %s", contentPolicy)
	}
}
