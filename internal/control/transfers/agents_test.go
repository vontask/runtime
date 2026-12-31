package transfers_test

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
)

func advertise(configured *settings.Settings) { configured.Replica = configured.Origin.String() }

func (f *fixture) verify(node *node, name string, content []byte) {
	f.Helper()

	found, err := os.ReadFile(node.path(name))
	check(f, err)

	if !bytes.Equal(found, content) {
		f.Fatal("the copy differs from the original")
	}
}

func (f *fixture) vacant(nodes ...*node) {
	f.Helper()

	for _, node := range nodes {
		f.await("cleaning "+node.name, 45*time.Second, func() bool { return len(node.remains()) == 0 })
	}
}

// audited returns how many records of a transfer have an action.
func (f *fixture) audited(id uuid.UUID, action string) int {
	f.Helper()

	return f.count("SELECT count(*) FROM audits WHERE resource_id = $1 AND action = $2 AND outcome = 'succeeded'", id.String(), action)
}

func TestFileMovesBetweenAgents(t *testing.T) {
	for name, distant := range map[string]bool{"one server": false, "two servers": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, advertise)
			far := f.control

			if distant {
				far = controltest.Join(t, f.control, advertise)
			}

			left := f.place("left", f.control.URL, 0, 0)
			right := f.place("right", far.URL, 0, 0)
			content := generate(1, 3*partSize+12345)

			check(t, os.WriteFile(left.path("world.dat"), content, 0o600))

			id := f.copy(left, right, "world.dat", "copied.dat")
			found := f.reach(id, "succeeded", time.Minute)

			f.verify(right, "copied.dat", content)
			f.vacant(left, right)

			if found.Digest == nil || *found.Digest != digest(content) || found.Received != int64(len(content)) {
				t.Fatalf("transfer = %+v", found)
			}

			for _, action := range []string{"transfer.started", "transfer.completed"} {
				if count := f.audited(id, action); count != 1 {
					t.Errorf("%s was audited %d times", action, count)
				}
			}

			if f.count("SELECT count(*) FROM transfer_relays") != 0 {
				t.Error("requests for parts remain")
			}

			// An empty file has no parts at all.
			check(t, os.WriteFile(left.path("empty"), nil, 0o600))
			f.reach(f.copy(left, right, "empty", "empty"), "succeeded", time.Minute)
			f.verify(right, "empty", nil)

			// Nobody allowed this file to be replaced.
			refused := f.reach(f.copy(left, right, "world.dat", "empty"), "failed", time.Minute)

			if refused.Code == nil || *refused.Code != "file_exists" {
				t.Fatalf("transfer = %+v", refused)
			}

			f.verify(right, "empty", nil)
			f.vacant(left, right)
		})
	}
}

func TestTransferContinuesAfterRestarts(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	right := f.place("right", f.control.URL, 0, 0)
	content := generate(2, 6*partSize+1)

	check(t, os.WriteFile(left.path("world.dat"), content, 0o600))

	// Slow enough that every interruption happens during the transfer.
	for _, node := range []*node{left, right} {
		node.stop()
		node.pace = 12 << 20
		node.start("")
	}

	id := f.copy(left, right, "world.dat", "copied.dat")
	received := int64(0)
	advance := func() {
		t.Helper()

		f.await("progress", 40*time.Second, func() bool { return f.show(id).Received > received })

		received = f.show(id).Received
	}

	advance()
	right.stop()
	right.start("")
	advance()

	if received < 2*partSize {
		t.Fatalf("the target lost what it had received: %d", received)
	}

	left.stop()
	left.start("")
	advance()

	// Another server with the same database takes over, and the first one disappears.
	next := controltest.Join(t, f.control)

	for _, node := range []*node{left, right} {
		node.line.lead(next.URL)
		node.line.sever()
	}

	f.control.Server.Close()
	f.reach(id, "succeeded", 2*time.Minute)
	f.verify(right, "copied.dat", content)
	f.vacant(left, right)

	if started := f.audited(id, "transfer.started"); started != 1 {
		t.Fatalf("the start was audited %d times", started)
	}
}

func TestChangedSourceEndsTheTransfer(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	right := f.place("right", f.control.URL, 0, 0)

	check(t, os.WriteFile(left.path("world.dat"), generate(3, 9*partSize), 0o600))

	left.stop()
	left.pace = 12 << 20
	left.start("")

	id := f.copy(left, right, "world.dat", "copied.dat")

	f.await("progress", 40*time.Second, func() bool { return f.show(id).Received > 0 })

	check(t, os.WriteFile(left.path("world.dat"), generate(4, 9*partSize), 0o600))

	if found := f.reach(id, "failed", time.Minute); found.Code == nil || *found.Code != "source_changed" {
		t.Fatalf("transfer = %+v", found)
	}

	f.vacant(left, right)

	if _, err := os.Stat(right.path("copied.dat")); err == nil {
		t.Fatal("a mixture of two versions was put in place")
	}
}

func TestLostPermissionStopsATransferBetweenAgents(t *testing.T) {
	f := newFixture(t)
	left := f.place("left", f.control.URL, 0, 0)
	right := f.place("right", f.control.URL, 0, 0)

	check(t, os.WriteFile(left.path("world.dat"), generate(3, 4*partSize), 0o600))

	left.stop()
	left.pace = 4 << 20
	left.start("")

	_, grant := f.member("worker", "operator", f.workspace.RootScopeID)
	half, everything := f.covering("half", left), f.covering("everything", left, right)
	draft := transfers.Draft{
		Workspace: f.workspace.ID, Purpose: "copy", Class: 3,
		Source: left.end("file.read", f.environment, "world.dat"),
		Target: right.end("file.write", f.environment, "copied.dat"),
	}
	id := f.begin(f.principal("worker@example.com"), draft)

	f.reach(id, "running", 40*time.Second)

	// A grant on a group shows the transfer only to somebody whom it gives both ends.
	f.expect(everything.Caller, 200, get, "/transfers/"+id.String(), nil)
	controltest.Refuse(t, half.Caller, "not_found", get, f.prefix+"/transfers/"+id.String(), nil)

	f.expect(f.root, 204, remove, "/grants/"+grant.String(), nil)

	if found := f.reach(id, "cancelled", 40*time.Second); found.Code == nil || *found.Code != "forbidden" {
		t.Fatalf("transfer = %+v", found)
	}

	// The same for an author whose access comes from a group, when one end leaves it.
	draft.Target = right.end("file.write", f.environment, "again.dat")
	id = f.begin(f.principal("everything@example.com"), draft)

	f.reach(id, "running", 40*time.Second)
	f.expect(f.root, 200, patch, "/scopes/"+everything.group.String()+"/contents",
		object{"version": 2, "removeInstanceIds": []uuid.UUID{right.instance}})

	if found := f.reach(id, "cancelled", 40*time.Second); found.Code == nil {
		t.Fatalf("transfer = %+v", found)
	}

	f.vacant(left, right)
}

func TestRelayRefusesWhatDoesNotFit(t *testing.T) {
	f := newFixture(t)
	leftNode, rightNode := f.place("left", f.control.URL, 0, 0), f.place("right", f.control.URL, 0, 0)
	left, right := f.impersonate(leftNode), f.impersonate(rightNode)
	size := int64(partSize + 10)
	content := generate(5, int(size))
	id := f.copy(leftNode, rightNode, "a", "b")
	sending := left.claim()

	if directive, code := left.renew(sending, protocol.TransferRenewal{Size: &size}); code != "" || directive.PartSize != partSize {
		t.Fatalf("directive = %+v, code = %q", directive, code)
	}

	receiving := right.claim()

	if receiving.Size == nil || *receiving.Size != size {
		t.Fatalf("claimed %+v", receiving)
	}

	type outcome struct {
		content []byte
		err     error
	}

	fetch := func(offset int64) <-chan outcome {
		done := make(chan outcome, 1)

		go func() {
			content, err := right.fetch(receiving, offset)
			done <- outcome{content, err}
		}()

		f.await("request for part", 10*time.Second, func() bool {
			return f.count("SELECT count(*) FROM transfer_relays WHERE position = $1", offset) == 1
		})

		return done
	}

	last := content[partSize:]

	// A damaged part reaches neither the receiver nor its record.
	arrival := fetch(partSize)

	if status, code := left.deliver(sending, partSize, []byte("0123456789"), digest(last)); status != 422 || code != "part_mismatch" {
		t.Fatalf("a damaged part returned %d %s", status, code)
	}

	if result := <-arrival; result.err == nil {
		t.Fatalf("the receiver got %d damaged bytes", len(result.content))
	}

	if status, code := left.deliver(sending, partSize, last[:5], digest(last[:5])); status != 422 || code != "part_size" {
		t.Fatalf("a short part returned %d %s", status, code)
	}

	arrival = fetch(partSize)

	if status, code := left.deliver(sending, partSize, last, digest(last)); status != 204 {
		t.Fatalf("the part returned %d %s", status, code)
	}

	if result := <-arrival; !bytes.Equal(result.content, last) {
		t.Fatalf("received %d bytes: %v", len(result.content), result.err)
	}

	// Once the receiver has reported the part, sending it again succeeds without effect.
	spans := []protocol.TransferSpan{{Offset: partSize, Size: 10}}

	if _, code := right.renew(receiving, protocol.TransferRenewal{Received: spans}); code != "" {
		t.Fatal(code)
	}

	if status, code := left.deliver(sending, partSize, last, digest(last)); status != 204 {
		t.Fatalf("the repeated part returned %d %s", status, code)
	}

	// Another attempt takes over, and the first one can do nothing any more.
	f.execute("UPDATE transfer_ends SET claimed_until = now() WHERE transfer_id = $1 AND side = 'source'", id)

	if again := left.claim(); again.Attempt != sending.Attempt+1 {
		t.Fatalf("attempt %d follows %d", again.Attempt, sending.Attempt)
	}

	if status, code := left.deliver(sending, 0, content[:partSize], digest(content[:partSize])); status != 409 || code != "transfer_lost" {
		t.Fatalf("the lost attempt's part returned %d %s", status, code)
	}

	if _, code := left.renew(sending, protocol.TransferRenewal{}); code != "transfer_lost" {
		t.Fatalf("the lost attempt's renewal returned %q", code)
	}

	result := protocol.TransferResult{Attempt: sending.Attempt, Code: "source_changed"}

	if _, code := left.tell("/"+sending.ID+"/results", result, nil); code != "transfer_lost" {
		t.Fatalf("the lost attempt's result returned %q", code)
	}

	// The content is not in place until the server has allowed it.
	early := protocol.TransferResult{Attempt: receiving.Attempt, Digest: digest(content)}

	if _, code := right.tell("/"+receiving.ID+"/results", early, nil); code != "transfer_incomplete" {
		t.Fatalf("an early result returned %q", code)
	}
}

func TestDigestAndPlacementDecideTheEnd(t *testing.T) {
	f := newFixture(t)
	leftNode, rightNode := f.place("left", f.control.URL, 0, 0), f.place("right", f.control.URL, 0, 0)
	left, right := f.impersonate(leftNode), f.impersonate(rightNode)
	size := int64(10)
	sum, other := digest([]byte("0123456789")), digest([]byte("9876543210"))
	spans := []protocol.TransferSpan{{Size: size}}

	prepare := func() (uuid.UUID, *protocol.Transfer, *protocol.Transfer) {
		id := f.copy(leftNode, rightNode, "a", "b")
		sending := left.claim()

		if _, code := left.renew(sending, protocol.TransferRenewal{Size: &size, Digest: sum}); code != "" {
			t.Fatal(code)
		}

		return id, sending, right.claim()
	}

	id, _, receiving := prepare()

	verifying := protocol.TransferRenewal{Phase: protocol.TransferVerifying, Digest: other, Received: spans}

	if _, code := right.renew(receiving, verifying); code != "transfer_ended" {
		t.Fatalf("a wrong digest returned %q", code)
	}

	if found := f.show(id); found.State != "failed" || *found.Code != "digest_mismatch" {
		t.Fatalf("transfer = %+v", found)
	}

	id, _, receiving = prepare()
	placing := protocol.TransferRenewal{Phase: protocol.TransferPlacing, Digest: sum, Received: spans}

	if directive, code := right.renew(receiving, placing); code != "" || !directive.Placing {
		t.Fatalf("directive = %+v, code = %q", directive, code)
	}

	// From here on nothing stops the target, not even somebody who cancels.
	path := f.prefix + "/transfers/" + id.String()

	controltest.Refuse(t, f.root, "transfer_placing", post, path+"/pause", nil)
	controltest.Refuse(t, f.root, "transfer_placing", remove, path, nil)

	done := protocol.TransferResult{Attempt: receiving.Attempt, Digest: sum}

	for range 2 {
		if status, code := right.tell("/"+receiving.ID+"/results", done, nil); status != 200 {
			t.Fatalf("the result returned %d %s", status, code)
		}
	}

	if f.show(id).State != "succeeded" || f.audited(id, "transfer.completed") != 1 {
		t.Fatal("the transfer did not succeed exactly once")
	}
}

// TestPartsFillALongLine compares one part at a time with four between agents whose round trip to the server takes
// 100 ms, and whose connections each have at most 2 MiB on their way.
func TestPartsFillALongLine(t *testing.T) {
	content := generate(7, 6*partSize)
	measure := func(parts int) time.Duration {
		f := newFixture(t, func(configured *settings.Settings) { configured.Transfers.Parts = parts })
		left := f.place("left", f.control.URL, 50*time.Millisecond, 2<<20)
		right := f.place("right", f.control.URL, 50*time.Millisecond, 2<<20)

		check(t, os.WriteFile(left.path("world.dat"), content, 0o600))

		began := time.Now()
		id := f.copy(left, right, "world.dat", "copied.dat")

		f.reach(id, "succeeded", 2*time.Minute)

		elapsed := time.Since(began)

		f.verify(right, "copied.dat", content)
		t.Logf("%d at once: %.1f MiB/s", parts, float64(len(content)>>20)/elapsed.Seconds())

		return elapsed
	}

	if alone, together := measure(1), measure(4); together > alone*2/3 {
		t.Fatalf("four parts at once took %s, and one at a time %s", together, alone)
	}
}
