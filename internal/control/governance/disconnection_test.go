package governance_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	runner "github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// cable is a network connection that the test can cut and mend.
type cable struct {
	mutex  sync.Mutex
	cut    bool
	opened map[net.Conn]bool
}

func (cable *cable) sever(cut bool) {
	cable.mutex.Lock()
	defer cable.mutex.Unlock()
	cable.cut = cut

	if cut {
		for connection := range cable.opened {
			_ = connection.Close()
		}

		clear(cable.opened)
	}
}

func (cable *cable) keep(connections ...net.Conn) {
	cable.mutex.Lock()
	defer cable.mutex.Unlock()

	for _, connection := range connections {
		if cable.cut {
			_ = connection.Close()
		} else {
			cable.opened[connection] = true
		}
	}
}

func lay(t *testing.T, target string) (*cable, string) {
	t.Helper()

	made := &cable{opened: map[net.Conn]bool{}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = listener.Close(); made.sever(true) })

	go func() {
		for {
			near, err := listener.Accept()

			if err != nil {
				return
			}

			far, err := net.Dial("tcp", target)

			if err != nil {
				_ = near.Close()

				continue
			}

			made.keep(near, far)

			for _, pair := range [][2]net.Conn{{near, far}, {far, near}} {
				go func() {
					_, _ = io.Copy(pair[0], pair[1])
					_ = pair[0].Close()
					_ = pair[1].Close()
				}()
			}
		}
	}()

	return made, listener.Addr().String()
}

// employ runs a real agent with Docker behind a cable.
func (f *fixture) employ(t *testing.T) *cable {
	t.Helper()

	if testing.Short() {
		t.Skip("needs Docker")
	}

	docker, err := runner.NewDocker([]netip.Prefix{netip.MustParsePrefix("10.215.0.0/16")}, "")

	if err != nil {
		t.Fatal(err)
	}

	created := expect[generated.EnrolmentCreated](t, f.root, 201, post, f.prefix+"/enrolments", object{"name": "one"})
	line, address := lay(t, strings.TrimPrefix(f.control.URL, "http://"))
	process, err := runner.New(runner.Settings{
		Address: "http://" + address, Token: created.Token, Directory: t.TempDir(), Name: "agent",
		Substitute: resolve.Substitute, Providers: []runner.Provider{docker}, Grace: 30 * time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Ports: runner.Range{First: 31100, Last: 31199},
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { f.demolish(t) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- process.Run(ctx) }()

	t.Cleanup(func() {
		cancel()

		if err := <-done; err != nil {
			t.Error(err)
		}

		_ = docker.Close()
	})

	return line
}

// demolish removes what the agents of the test created in Docker.
func (f *fixture) demolish(t *testing.T) {
	var id string

	if err := f.control.Pool.QueryRow(context.Background(), "SELECT id FROM agents").Scan(&id); err != nil {
		t.Error(err)

		return
	}

	for _, kind := range [][]string{{"container", "ls", "-aq"}, {"network", "ls", "-q"}} {
		found, err := exec.Command("docker", append(kind, "--filter", "label=com.vontask.runtime.agent="+id)...).Output()

		if err != nil {
			t.Error(err)
		}

		for name := range strings.FieldsSeq(string(found)) {
			if output, err := exec.Command("docker", kind[0], "rm", "-f", name).CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, output)
			}
		}
	}
}

func await(t *testing.T, what string, limit time.Duration, done func() bool) {
	t.Helper()

	for deadline := time.Now().Add(limit); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting until %s", what)
		}
	}
}

// RC-GOV-02, RC-GOV-08: the approval is withdrawn while a real agent finishes the deployment without contact. The new
// attempt is refused with the reason, and what the agent did is visible instead of being taken for a success.
func TestApprovalWithdrawnDuringDisconnection(t *testing.T) {
	f := newFixture(t)
	line := f.employ(t)

	// The request context still works here, unlike in a cleanup.
	defer func() {
		if t.Failed() {
			for _, path := range []string{"/operations", "/deployments", "/instances"} {
				t.Logf("%s: %s", path, f.root.Send(t, get, f.prefix+path, nil).Body)
			}
		}
	}()

	f.publish(t, f.root, object{
		"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{
			// The shell ignores the request to stop, so replacing the instance outlasts the lease.
			"image": "busybox:1.37.0", "command": []string{"sh", "-c", "sleep 600"}, "mount": "/data", "stopSeconds": 45,
		},
	})

	first := f.deploy(t, f.root)

	await(t, "the first deployment succeeds", 2*time.Minute, func() bool { return state(t, f.root, first) == "succeeded" })

	f.policy(t, "deployment", f.base, asks(1))
	second := f.deploy(t, f.root)
	f.allow(t, f.ben, second)
	expect[any](t, f.root, 202, post, second+"/start", nil)
	await(t, "the agent begins", time.Minute, func() bool {
		return f.count(t, `SELECT count(*) FROM operation_attempts a JOIN operations o ON o.id = a.operation_id
			WHERE a.evidence_phase = 'announced' AND o.deployment_id = $1`, second[strings.LastIndex(second, "/")+1:]) == 1
	})
	line.sever(true)

	expect[any](t, f.root, 204, remove, f.prefix+"/grants/"+f.ben.grant.String(), nil)
	await(t, "the lease expires", 90*time.Second, func() bool {
		return f.count(t, `SELECT count(*) FROM operation_attempts a JOIN operations o ON o.id = a.operation_id
			WHERE a.state = 'expired' AND o.state = 'queued' AND o.deployment_id = $1`, second[strings.LastIndex(second, "/")+1:]) == 1
	})
	// The container is replaced only after its 45 seconds. The agent finishes that without contact.
	time.Sleep(30 * time.Second)
	line.sever(false)

	await(t, "the deployment is held", time.Minute, func() bool { return state(t, f.root, second) == "awaiting_approval" })

	held := expect[generated.Deployment](t, f.root, 200, get, second, nil)

	if message := *held.Message; !strings.Contains(message, "had started") || !strings.Contains(message, "The approval by ben no longer counts") {
		t.Fatalf("the reason is %q", message)
	}

	operation := expect[generated.OperationPage](t, f.root, 200, get, f.prefix+"/operations?deploymentId="+held.ID.String(), nil).Items[0]
	await(t, "the evidence arrives", time.Minute, func() bool {
		found := expect[generated.Operation](t, f.root, 200, get, f.prefix+"/operations/"+operation.ID.String(), nil)
		evidence := (*found.Attempts)[0].Evidence

		return found.State == "cancelled" && evidence != nil && evidence.Status != nil && *evidence.Status == "succeeded"
	})
	t.Logf("instances: %s", f.root.Send(t, get, f.prefix+"/instances", nil).Body)
	await(t, "the instance explains itself", time.Minute, func() bool {
		found := expect[generated.InstancePage](t, f.root, 200, get, f.prefix+"/instances", nil).Items[0]

		return found.Deviation != nil && found.Deviation.ReleaseID == held.ReleaseID && *found.Deviation.DeploymentID == held.ID
	})

	if f.count(t, "SELECT count(*) FROM audits WHERE action = 'operation.contradicted' AND operation_id = $1", operation.ID) != 1 {
		t.Fatal("the contradiction was not recorded once")
	}

	// Somebody else approves, and the same deployment finishes in agreement with its instance.
	f.allow(t, f.cat, second)
	expect[any](t, f.root, 202, post, second+"/start", nil)
	await(t, "the deployment succeeds", 2*time.Minute, func() bool { return state(t, f.root, second) == "succeeded" })
	await(t, "nothing deviates", time.Minute, func() bool {
		return expect[generated.InstancePage](t, f.root, 200, get, f.prefix+"/instances", nil).Items[0].Deviation == nil
	})
}

// Each case names the reason why an approval that was given no longer counts.
func TestHeldDeploymentNamesLapsedApprovals(t *testing.T) {
	for name, test := range map[string]struct {
		approver func(t *testing.T, f *fixture) *person
		change   func(t *testing.T, f *fixture, approver *person)
		reason   string
	}{
		"member": {
			func(_ *testing.T, f *fixture) *person { return f.ben },
			func(t *testing.T, f *fixture, _ *person) {
				expect[any](t, f.root, 204, remove, f.prefix+"/members/"+f.ben.id.String(), nil)
			},
			"left the workspace",
		},
		"revoked token": {
			func(t *testing.T, f *fixture) *person { return f.token(t, f.ben, "developer") },
			func(t *testing.T, f *fixture, approver *person) {
				expect[any](t, f.root, 204, remove, f.prefix+"/tokens/"+approver.id.String(), nil)
			},
			"the token was revoked",
		},
		"expired token": {
			func(t *testing.T, f *fixture) *person { return f.token(t, f.ben, "developer") },
			func(t *testing.T, f *fixture, approver *person) {
				f.execute(t, "UPDATE tokens SET expires_at = now() - interval '1 second' WHERE id = $1", approver.id)
			},
			"the token expired",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.policy(t, "deployment", f.base, asks(1))
			agent := f.agent(t)
			deployment := f.deploy(t, f.root)
			approver := test.approver(t, f)
			f.allow(t, approver, deployment)
			expect[any](t, f.root, 202, post, deployment+"/start", nil)
			f.open(t, deployment)
			test.change(t, f, approver)

			if agent.claim(t) {
				t.Fatal("work was issued without a valid approval")
			}

			held := expect[generated.Deployment](t, f.root, 200, get, deployment, nil)

			if held.Message == nil || !strings.Contains(*held.Message, test.reason) {
				t.Fatalf("the reason is %v", *held.Message)
			}
		})
	}
}

func TestLoopPolicyGovernsPlacement(t *testing.T) {
	f := newFixture(t)
	agent := f.agent(t)
	limited := protocol.Report{
		Sequence: 2, Capacity: release.Resources{MemoryBytes: 1 << 30},
		Providers: []protocol.Provider{{Name: "docker", Available: true, Capabilities: []protocol.Capability{
			protocol.CapabilityFiles, protocol.CapabilityLifecycle, protocol.CapabilityReadiness, protocol.CapabilityResources,
		}}},
	}

	if status := agent.send(t, protocol.PathReports, limited, nil); status != 200 {
		t.Fatalf("report: %d", status)
	}

	// Nothing is placed yet, so the policy is accepted. The group's policy reaches the application.
	policy := f.policy(t, "loop", f.left, loops(object{"noncompliance": object{"action": "quarantine", "afterMinutes": 30}}))
	f.deploy(t, f.root)
	await(t, "the shortage is reported", 20*time.Second, func() bool {
		capacity := expect[generated.Capacity](t, f.root, 200, get, f.prefix+"/capacity", nil)

		return len(capacity.Unsatisfied) == 1 && capacity.Unsatisfied[0].Reasons[0].Code == "noncompliance_unsupported"
	})

	if agent.claim(t) {
		t.Fatal("an instance was placed where its policy cannot be enforced")
	}

	expect[any](t, f.root, 200, put, f.prefix+"/policies/"+policy.ID.String(), object{
		"version": 1, "settings": loops(object{"noncompliance": object{"action": "shutdown", "afterMinutes": 30}}),
	})
	await(t, "the instance is placed", 40*time.Second, func() bool { return agent.claim(t) })

	limited.Sequence, limited.Providers[0].Capabilities = 3, limited.Providers[0].Capabilities[:1]

	if status := agent.send(t, protocol.PathReports, limited, nil); status != 200 {
		t.Fatalf("report: %d", status)
	}

	found := expect[generated.InstancePage](t, f.root, 200, get, f.prefix+"/instances", nil).Items[0].Unenforced

	if found == nil || found.Action != "shutdown" || found.Missing[0] != "lifecycle" {
		t.Fatalf("unexpected flag %+v", found)
	}
}
