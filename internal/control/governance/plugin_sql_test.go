package governance

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
)

func TestPluginProposalReviewUsesReviewerRoles(t *testing.T) {
	caller := access.Principal{Kind: access.KindUser, ID: uuid.New(), Name: "Ada"}
	principal := access.NewPluginPrincipal(uuid.New(), "acme/status", "1.0.0", uuid.New(), caller)
	statement := readableProposal(access.Attach(t.Context(), principal), 3)

	if strings.Count(statement, "plugin_approval.value = ANY ($4::text[])") != 1 ||
		strings.Count(statement, "plugin_approval.value = ANY ($5::text[])") != 1 {
		t.Fatalf("plugin review branch shares the reading roles: %s", statement)
	}
}
