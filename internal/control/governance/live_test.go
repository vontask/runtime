package governance_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/governance"
)

func TestSubscriptionsFollowLoopPolicies(t *testing.T) {
	f := newFixture(t)
	subscriptions := governance.Subscriptions{}
	workspaces := func() []uuid.UUID {
		listed, err := subscriptions.List(t.Context(), f.control.Pool)
		if err != nil {
			t.Fatal(err)
		}
		return listed
	}
	place := fleet.Place{Application: f.app, Environment: f.preview}
	selector := func() fleet.Selector {
		selected, err := subscriptions.Select(t.Context(), f.control.Pool, f.workspace.ID, []fleet.Place{place})
		if err != nil {
			t.Fatal(err)
		}
		return selected[place]
	}

	if len(workspaces()) != 0 || selector() != nil {
		t.Fatal("a workspace without policies is subscribed")
	}
	f.policy(t, "loop", f.base, loops(object{"mode": "observe"}))
	if !slices.Equal(workspaces(), []uuid.UUID{f.workspace.ID}) || selector() != nil {
		t.Fatal("a policy that leaves deployment to people applies something")
	}
	f.policy(t, "loop", f.app, loops(object{"apply": "live"}), object{"path": "config/**"})
	f.policy(t, "loop", f.app, loops(object{"apply": "live", "mode": "disabled"}), object{"path": "off/**"})
	selects := selector()
	if selects == nil || !selects("config/a/b.yml") || selects("off/a.yml") || selects("other.yml") {
		t.Fatal("the paths do not follow the policies")
	}
}
