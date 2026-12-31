package releases_test

import (
	"testing"
)

func TestReleaseRecordsItsDeclaredMetrics(t *testing.T) {
	f := newFixture(t)

	f.create(t, "", f.body(2))

	if count := f.count(t, "release_metrics"); count != 0 {
		t.Fatalf("a release without metrics recorded %d", count)
	}

	f.publish(t, object{"scopeId": f.application, "kind": "workload", "path": "workload", "workload": object{
		"image": "app:1", "ports": []object{{"name": "web", "container": 80}},
		"metrics": object{"port": "web", "values": object{
			"players": object{"unit": "players"}, "logins": object{"kind": "counter"},
		}},
	}})

	if status, _, content := f.create(t, "", f.body(3)); status != 201 {
		t.Fatalf("got %d %s", status, content)
	}

	const right = `release_metrics WHERE interval_seconds = 30
		AND ((name, unit, kind) = ('players', 'players', 'gauge') OR (name, unit, kind) = ('logins', '', 'counter'))`

	if all, expected := f.count(t, "release_metrics"), f.count(t, right); all != 2 || expected != 2 {
		t.Fatalf("recorded %d metrics, %d of them as declared", all, expected)
	}
}
