package server_test

import (
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Whoever moves an application under a group hands it to everybody with a role there, themselves included.
func TestMoveNeedsTheRightToGrant(t *testing.T) {
	yard := newYard(t)
	group := yard.group("Group", nil)
	operator, operatorID := addMember(t, yard.control, yard.root, yard.prefix, "operator")
	mover := yard.custom("mover", "scope.manage", "config.read", "config.publish")
	near := yard.path(yard.near)

	yard.move(mover, yard.near, group)
	yard.move(mover, yard.near, yard.space.RootScopeID)

	given := yard.share(operatorID, "operator", group)

	refuse(t, operator, "not_found", get, near, nil)
	refuse(t, mover, "access_widened", patch, near, object{"parentId": group})
	refuse(t, mover, "access_widened", get, near+"/move/access?parentId="+group.String(), nil)
	refuse(t, operator, "not_found", get, near, nil)

	preview := controltest.Expect[generated.GroupPreview](
		t, yard.root, 200, get, near+"/move/access?parentId="+group.String(), nil,
	)

	if preview.HiddenGrants != 0 || len(preview.Groups) != 0 {
		t.Errorf("the preview of a move without instances is %+v", preview)
	}

	yard.scale(yard.near, 2)

	preview = controltest.Expect[generated.GroupPreview](
		t, yard.root, 200, get, near+"/move/access?parentId="+group.String(), nil,
	)

	if len(preview.Groups) != 1 || len(preview.Groups[0].Joining) != 2 || len(preview.Grants) != 1 ||
		preview.Grants[0].GrantID != given.ID || preview.Grants[0].Whole != 2 {
		t.Errorf("the preview is %+v", preview)
	}

	yard.move(yard.root, yard.near, group)
	succeed(t, operator, 200, get, near, nil)

	// Nobody gains anything here, so the permission to move is enough again.
	yard.move(mover, yard.near, yard.group("Below", nil))
	refuse(t, operator, "not_found", get, near, nil)
}
