package mcp_test

import "testing"

func TestBackupToolUndoesAndDeletesRestores(t *testing.T) {
	h := newHarness(t)
	admin := h.connect(h.token(h.root, "agent", "admin"))

	const missing = "00000000-0000-4000-8000-000000000001"

	admin.refuse("usage", "manage_backup", object{"action": "undo", "restore": missing})
	admin.refuse("usage", "manage_backup", object{"action": "undo", "reason": "wrong backup"})
	admin.refuse("not_found", "manage_backup", object{"action": "undo", "restore": missing, "reason": "wrong backup"})
	admin.refuse("not_found", "manage_backup", object{"action": "delete-replaced", "restore": missing})
}
