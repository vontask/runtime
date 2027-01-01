package imports

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
)

func TestRestoreImportAuthorMakesPluginUsable(t *testing.T) {
	workspace := uuid.New()
	activation := uuid.New()
	owner := uuid.New()
	author := restoreImportAuthor(access.Principal{
		Kind: access.KindPlugin, ID: activation, Name: "acme/status", Owner: owner, OwnerName: "Ada",
	}, workspace)

	if author.Workspace != workspace || author.Activation != activation || author.Owner != owner {
		t.Fatalf("restored author = %+v", author)
	}
}
