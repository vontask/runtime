package server_test

import (
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// sources adds an import profile of the workspace.
func (estate *estate) sources(t *testing.T) {
	t.Helper()

	profile := object{
		"name": "storage-profile", "endpoint": "https://storage.example.com", "bucket": "hidden-bucket",
		"accessKeyId": "tenant", "secretAccessKey": "secret-key-for-tests",
	}

	// Everybody who may import anywhere in the workspace sees the name and reference of a source, but not its location.
	estate.values["importProfileId"] = create[generated.ImportProfile](
		t, estate.root, estate.prefix+"/import-profiles", profile,
	).ID
	estate.bodies["createImportProfile"] = []any{object{
		"name": "stolen", "bucket": "stolen", "accessKeyId": "tenant", "secretAccessKey": "secret-key-for-tests",
	}}
	estate.bodies["updateImportProfile"] = []any{object{"name": "stolen"}}
}
