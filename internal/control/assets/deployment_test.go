package assets_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	// largeFlag also deploys a multi-gigabyte asset, which needs about 15 GiB below .data for a few minutes.
	largeFlag = "RUNTIME_TEST_LARGE_ASSETS"

	// largeSize does not fit in 32 bits.
	largeSize = 5<<30/2 + 12345
)

// meter counts what an agent receives from each host and may end the agent after a number of bytes from storage.
type meter struct {
	storage string

	direct, relayed atomic.Int64

	limit int64
	reach func()
}

func (meter *meter) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(request)

	if err != nil {
		return nil, err
	}

	counter := &meter.relayed

	if request.URL.Host == meter.storage {
		counter = &meter.direct
	}

	response.Body = &metered{ReadCloser: response.Body, meter: meter, counter: counter}

	return response, nil
}

type metered struct {
	io.ReadCloser

	meter   *meter
	counter *atomic.Int64
}

func (body *metered) Read(content []byte) (int, error) {
	count, err := body.ReadCloser.Read(content)
	total := body.counter.Add(int64(count))

	if body.counter == &body.meter.direct && body.meter.limit > 0 && total >= body.meter.limit {
		body.meter.reach()
	}

	return count, err
}

func stream(size int64) io.Reader {
	return io.LimitReader(rand.NewChaCha8([32]byte{7}), size)
}

// send uploads generated content, which is too large to hold in memory.
func (f *fixture) send(t *testing.T, scope uuid.UUID, name string, size int64) (generated.AssetVersion, string) {
	t.Helper()

	hash := sha256.New()
	_, err := io.Copy(hash, stream(size))
	check(t, err)

	sum := hex.EncodeToString(hash.Sum(nil))
	upload := controltest.Expect[generated.Upload](t, f.root, 201, post, f.prefix+"/uploads",
		object{"scopeId": scope, "name": name, "digest": sum, "size": size})
	source := stream(size)

	for upload.Received < size {
		part := make([]byte, min(upload.PartSize, size-upload.Received))
		_, err := io.ReadFull(source, part)
		check(t, err)

		status, next, failure := f.write(t, f.root, upload.ID, upload.Received, part)

		if status != 200 {
			t.Fatalf("part at %d returned %d: %+v", upload.Received, status, failure)
		}

		upload = next
	}

	return f.complete(t, f.root, upload.ID), sum
}

// place starts an agent and returns a function that stops it.
func (f *fixture) place(t *testing.T, directory string, token string, traffic http.RoundTripper) func() {
	t.Helper()

	process, err := agent.New(agent.Settings{
		Address: f.control.URL, Token: token, Directory: directory, Name: "node", Cache: 100 << 30,
		Providers: []agent.Provider{agent.Files{}}, Substitute: resolve.Substitute, Transport: traffic,
		Grace: time.Second, Logger: slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	check(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- process.Run(ctx) }()

	stop := sync.OnceFunc(func() {
		cancel()

		if err := <-done; err != nil {
			t.Errorf("agent: %v", err)
		}
	})

	t.Cleanup(stop)

	return stop
}

func (f *fixture) enrol(t *testing.T) string {
	t.Helper()

	return controltest.Expect[generated.EnrolmentCreated](t, f.root, 201, post, f.prefix+"/enrolments", object{}).Token
}

// roll deploys a release and waits until it has succeeded.
func (f *fixture) roll(t *testing.T, id uuid.UUID, patience time.Duration, watch func()) {
	t.Helper()

	created := controltest.Expect[generated.Deployment](t, f.root, 201, post, f.prefix+"/deployments", object{"releaseId": id})

	if watch != nil {
		watch()
	}

	for limit := time.Now().Add(patience); ; time.Sleep(200 * time.Millisecond) {
		found := controltest.Expect[generated.Deployment](
			t, f.root, 200, get, f.prefix+"/deployments/"+created.ID.String(), nil,
		)

		if found.State == generated.DeploymentStateSucceeded {
			return
		}

		if found.State != generated.DeploymentStatePending && found.State != generated.DeploymentStateRunning ||
			time.Now().After(limit) {
			operations := f.root.Send(t, get, f.prefix+"/operations", nil)

			t.Fatalf("deployment is %s: %s", found.State, operations.Body)
		}
	}
}

func (f *fixture) verify(t *testing.T, directory string, sum string) {
	t.Helper()

	found, err := filepath.Glob(filepath.Join(directory, "instances", "*", "files", "worlds", "template.zip"))
	check(t, err)

	if len(found) != 1 {
		t.Fatalf("live files = %v", found)
	}

	file, err := os.Open(found[0])
	check(t, err)

	defer file.Close()

	hash := sha256.New()
	_, err = io.Copy(hash, file)
	check(t, err)

	if hex.EncodeToString(hash.Sum(nil)) != sum {
		t.Fatal("the live file differs from the uploaded asset")
	}
}

func (f *fixture) target(t *testing.T) {
	t.Helper()

	f.publish(t, object{"scopeId": f.left, "kind": "workload", "path": "workload", "workload": object{}})
	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/applications/"+f.left.String()+"/targets/"+f.environment.String(),
		object{"replicas": 1, "provider": "files"})
}

// workDirectory is on the same drive as the repository, because the system drive may be small.
func workDirectory(t *testing.T) string {
	t.Helper()

	parent, err := filepath.Abs(filepath.Join("..", "..", "..", ".data", "assets"))
	check(t, err)
	check(t, os.MkdirAll(parent, 0o700))
	directory, err := os.MkdirTemp(parent, "run-")
	check(t, err)

	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})

	return directory
}

func deployDirectly(t *testing.T, size int64, patience time.Duration) {
	directory := workDirectory(t)
	objects := filepath.Join(directory, "storage")

	check(t, os.MkdirAll(objects, 0o700))

	access := assettest.Start(t, objects)
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Remote: &access, Limit: 10 << 30}
	})
	f := (&fixture{
		control: control, root: control.Setup(t),
		handler: assets.NewHandler(control.Pool, shelf{asset.NewRemote(access)}, 10<<30, governance.Gate{}, slog.New(slog.DiscardHandler)),
	}).tenant(t, "main")

	started := time.Now()
	version, sum := f.send(t, f.left, "template.zip", size)

	t.Logf("uploaded %d bytes in %s", size, time.Since(started).Round(time.Millisecond))

	f.target(t)
	f.publish(t, reference(f.left, "worlds/template.zip", version))

	response := f.root.Send(t, get, f.content(version), nil)

	if location := response.Header.Get("Location"); response.Status != 307 && !strings.HasPrefix(location, access.Endpoint) {
		// The client followed the redirect, so storage answered.
		if response.Header.Get("X-Request-ID") != "" && int64(len(response.Body)) == size {
			t.Fatal("the control plane served the asset")
		}
	}

	endpoint, err := url.Parse(access.Endpoint)
	check(t, err)

	home := filepath.Join(directory, "agent")
	interrupted := make(chan struct{})
	traffic := &meter{storage: endpoint.Host, limit: size / 3}
	traffic.reach = sync.OnceFunc(func() { close(interrupted) })
	stop := f.place(t, home, f.enrol(t), traffic)

	started = time.Now()

	// The first agent process ends during the download, and the second one continues it.
	f.roll(t, f.release(t, f.left).ID, patience, func() {
		select {
		case <-interrupted:
		case <-time.After(patience):
			t.Fatal("the download did not start")
		}

		stop()
		f.place(t, home, "", &meter{storage: endpoint.Host, reach: func() {}})
	})

	t.Logf("deployed in %s after an interruption at %d bytes", time.Since(started).Round(time.Millisecond), traffic.direct.Load())

	f.verify(t, home, sum)

	if logs := control.Logs.String(); strings.Contains(logs, protocol.PathAssets+"/"+sum+"/content") {
		t.Fatal("the control plane served the asset to the agent")
	}

	if relayed := traffic.relayed.Load(); relayed > 1<<20 {
		t.Fatalf("the agent received %d bytes from the control plane", relayed)
	}

	if strings.Contains(control.Logs.String(), "X-Amz-Signature") {
		t.Fatal("the server logged a storage address")
	}
}

func TestAssetDeploysWithoutPassingThroughTheControlPlane(t *testing.T) {
	deployDirectly(t, 24<<20, time.Minute)
}

func TestLargeAssetDeploysWithoutPassingThroughTheControlPlane(t *testing.T) {
	if os.Getenv(largeFlag) == "" {
		t.Skip("set " + largeFlag + "=1 to deploy a multi-gigabyte asset")
	}

	deployDirectly(t, largeSize, 15*time.Minute)
}

func TestLocalAssetDeploysThroughTheControlPlane(t *testing.T) {
	f := newFixture(t)
	version, sum := f.send(t, f.left, "template.zip", 3<<20)

	f.target(t)
	f.publish(t, reference(f.left, "worlds/template.zip", version))

	home := t.TempDir()

	f.place(t, home, f.enrol(t), nil)
	f.roll(t, f.release(t, f.left).ID, time.Minute, nil)
	f.verify(t, home, sum)

	// An agent of another workspace learns nothing from a digest, whether or not it exists.
	other := f.tenant(t, "other")
	client, err := agent.NewClient(f.control.URL, "", nil)
	check(t, err)

	credential := strings.Repeat("ab", 32)
	digested := sha256.Sum256([]byte(credential))
	_, err = client.Enrol(t.Context(), protocol.Enrolment{
		Token: other.enrol(t), Name: "stranger", Platform: "linux/amd64", Credential: hex.EncodeToString(digested[:]),
	})
	check(t, err)

	stranger, err := agent.NewClient(f.control.URL, credential, nil)
	check(t, err)

	_, known := stranger.Retrieve(t.Context(), sum, 0)
	_, unknown := stranger.Retrieve(t.Context(), strings.Repeat("0", 64), 0)

	if known == nil || unknown == nil || known.Error() != unknown.Error() {
		t.Fatalf("known = %v, unknown = %v", known, unknown)
	}
}
