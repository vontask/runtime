package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// machine is an enrolled agent that speaks the real protocol and reports every operation as done.
type machine struct {
	t         *testing.T
	address   string
	secret    string
	sequence  int64
	instances map[string]protocol.Instance
}

// enrol runs an agent until the test ends.
func (h *harness) enrol() {
	h.t.Helper()

	created := create[generated.EnrolmentCreated](h.t, h.root, h.prefix+"/enrolments", object{"name": "node"})
	agent := &machine{t: h.t, address: h.control.URL, instances: map[string]protocol.Instance{}}

	var identity protocol.Identity

	agent.send(context.Background(), protocol.PathEnrol, protocol.Enrolment{
		Token: created.Token, Name: "node", Build: "test", Platform: "linux/amd64", Labels: map[string]string{},
	}, &identity)

	agent.secret = identity.Credential

	agent.report(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)

		for ctx.Err() == nil {
			agent.work(ctx)
		}
	}()

	h.t.Cleanup(func() {
		cancel()
		<-done
	})
}

func (agent *machine) send(ctx context.Context, path string, body, result any) {
	content, err := json.Marshal(body)

	if err != nil {
		agent.t.Error(err)

		return
	}

	request, err := http.NewRequestWithContext(ctx, post, agent.address+path, bytes.NewReader(content))

	if err != nil {
		agent.t.Error(err)

		return
	}

	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(protocol.HeaderVersion, "1")

	if agent.secret != "" {
		request.Header.Set("Authorization", "Bearer "+agent.secret)
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		if ctx.Err() == nil {
			agent.t.Error(err)
		}

		return
	}

	defer response.Body.Close()

	if response.StatusCode >= http.StatusMultipleChoices {
		agent.t.Errorf("agent %s: status %d", path, response.StatusCode)

		return
	}

	if result != nil && response.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			agent.t.Error(err)
		}
	}
}

func (agent *machine) report(ctx context.Context) {
	agent.sequence++

	instances := []protocol.Instance{}

	for _, instance := range agent.instances {
		instances = append(instances, instance)
	}

	agent.send(ctx, protocol.PathReports, protocol.Report{
		Sequence: agent.sequence, Build: "test", Platform: "linux/amd64", Labels: map[string]string{},
		Capacity: release.Resources{MemoryBytes: 8 << 30, CPUMillis: 8000},
		Providers: []protocol.Provider{{
			Name: "docker", Available: true,
			Capabilities: []protocol.Capability{
				protocol.CapabilityFiles, protocol.CapabilityLifecycle, protocol.CapabilityReadiness,
				protocol.CapabilityResources, protocol.CapabilityPorts,
			},
		}},
		Instances: instances,
	}, nil)
}

func (agent *machine) work(ctx context.Context) {
	var operation protocol.Operation

	agent.send(ctx, protocol.PathClaims, protocol.Claim{WaitSeconds: 1}, &operation)

	if operation.ID == "" {
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
			agent.report(ctx)
		}

		return
	}

	instance := agent.instances[operation.InstanceID]

	instance.ID = operation.InstanceID
	instance.State = protocol.StateStopped
	instance.Ready = operation.Running

	if operation.Running {
		instance.State = protocol.StateRunning
	}

	if operation.Release != nil {
		instance.ReleaseID = operation.Release.ID
	}

	agent.instances[instance.ID] = instance

	agent.send(ctx, protocol.PathOperations+"/"+operation.ID+"/results", protocol.Result{
		Attempt: operation.Attempt, Status: protocol.StatusSucceeded, Instance: &instance,
	}, nil)
	agent.report(ctx)
}
