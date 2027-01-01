package fleet_test

import (
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/fleet"
)

func TestSilentAgentsAreAnnouncedOnce(t *testing.T) {
	world := newWorld(t)
	tenant := world.tenant(t, "presence")
	agent := tenant.enrol(t, "one", 1<<30)
	revoked := tenant.enrol(t, "two", 1<<30)

	agent.report(t)
	revoked.report(t)
	world.exec(t, "UPDATE agents SET revoked_at = now() WHERE name = 'two'")

	count := func(action string) int {
		var found int

		err := world.pool.QueryRow(t.Context(), "SELECT count(*) FROM events WHERE type = $1", action).Scan(&found)

		if err != nil {
			t.Fatal(err)
		}

		return found
	}

	other := newHandler(world, world.pool, nil)
	pass := func(step time.Duration, times int) {
		for range times {
			world.clock.advance(step)

			for _, server := range []*fleet.Handler{world.handler, other} {
				if err := server.AnnounceAgents(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	// Both servers have only just started, so they cannot tell silence from their own absence.
	world.clock.advance(time.Hour)
	pass(0, 1)

	if found := count("agent.offline"); found != 0 {
		t.Fatalf("a server that had just started announced %d agents", found)
	}

	pass(10*time.Second, 12)

	if found := count("agent.offline"); found != 1 {
		t.Fatalf("%d offline events", found)
	}

	agent.report(t)
	pass(time.Second, 3)

	if online, offline := count("agent.online"), count("agent.offline"); online != 1 || offline != 1 {
		t.Fatalf("%d online and %d offline events", online, offline)
	}
}
