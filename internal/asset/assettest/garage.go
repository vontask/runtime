package assettest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/vontask/runtime/internal/asset"
)

const (
	garageImage = "dxflrs/garage:v2.6.0"

	garagePort = "3900/tcp"

	healthPort = "3903/tcp"

	garageRegion = "garage"

	garageSettings = `
metadata_dir = "/var/lib/garage/meta"
data_dir = "/var/lib/garage/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "127.0.0.1:3901"
rpc_secret = "0000000000000000000000000000000000000000000000000000000000000001"

[s3_api]
s3_region = "garage"
api_bind_addr = "[::]:3900"

[admin]
api_bind_addr = "[::]:3903"
`
)

// Garage is a running server whose buckets and keys a test chooses.
type Garage struct {
	container testcontainers.Container

	endpoint string

	buckets map[string]string
}

// garageServer is shared by every test in one go test command. Each test receives its own buckets, and the reaper
// removes the server when the last test binary exits.
var garageServer = sync.OnceValues(func() (*Garage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)

	defer cancel()

	started, err := testcontainers.Run(
		ctx,
		garageImage,
		testcontainers.WithCmd("/garage", "server", "--single-node"),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			Reader: strings.NewReader(garageSettings), ContainerFilePath: "/etc/garage.toml", FileMode: 0o600,
		}),
		testcontainers.WithExposedPorts(garagePort, healthPort),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.Tmpfs = map[string]string{"/var/lib/garage": ""}
		}),
		testcontainers.WithReuseByName("vontask-runtime-garage-"+testcontainers.SessionID()),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/health").WithPort(healthPort)),
	)

	if err != nil {
		return nil, err
	}

	endpoint, err := started.PortEndpoint(ctx, garagePort, "http")

	if err != nil {
		return nil, err
	}

	return &Garage{container: started, endpoint: endpoint}, nil
})

// StartGarage serves the test with its own buckets on a running server, and skips the test in short mode.
func StartGarage(t testing.TB) *Garage {
	t.Helper()

	if testing.Short() {
		t.Skip("needs an S3-compatible server in Docker, which -short leaves out")
	}

	shared, err := garageServer()

	if err != nil {
		t.Fatalf("start Garage: %v", err)
	}

	return &Garage{container: shared.container, endpoint: shared.endpoint, buckets: map[string]string{}}
}

// Bucket creates an empty bucket. The name labels the bucket for this test, which receives a bucket of its own.
func (garage *Garage) Bucket(t testing.TB, name string) {
	t.Helper()

	actual := unique(name)

	garage.buckets[name] = actual

	garage.run(t, "bucket", "create", actual)
}

// Key creates a key that reaches one bucket. The permissions are read and write.
func (garage *Garage) Key(t testing.TB, bucket string, permissions ...string) asset.Access {
	t.Helper()

	if actual, ok := garage.buckets[bucket]; ok {
		bucket = actual
	}

	access := asset.Access{
		Bucket: bucket, Endpoint: garage.endpoint, Region: garageRegion, Identifier: "GK" + random(12),
		Secret: random(32), Path: true,
	}

	garage.run(t, "key", "import", "--yes", access.Identifier, access.Secret)

	arguments := []string{"bucket", "allow", bucket, "--key", access.Identifier}

	for _, permission := range permissions {
		arguments = append(arguments, "--"+permission)
	}

	garage.run(t, arguments...)

	return access
}

func (garage *Garage) run(t testing.TB, arguments ...string) {
	t.Helper()

	code, output, err := garage.container.Exec(t.Context(), append([]string{"/garage"}, arguments...), exec.Multiplexed())

	if err != nil {
		t.Fatalf("run garage %s: %v", arguments[0], err)
	}

	if code != 0 {
		content, _ := io.ReadAll(output)

		t.Fatalf("garage %s %s exited %d: %s", arguments[0], arguments[1], code, content)
	}
}

// unique returns a bucket name with a random suffix, short enough for every store.
func unique(name string) string {
	if len(name) > 50 {
		name = name[:50]
	}

	return name + "-" + random(4)
}

func random(size int) string {
	content := make([]byte, size)
	_, _ = rand.Read(content)

	return hex.EncodeToString(content)
}
