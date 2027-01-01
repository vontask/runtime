// Package assettest runs an S3-compatible server for tests.
package assettest

import (
	"context"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/vontask/runtime/internal/asset"
)

const (
	image = "versity/versitygw:v1.12.0"

	port = "7070/tcp"

	bucket = "assets"

	identifier = "test-access"

	secret = "test-secret-key"

	startTimeout = 3 * time.Minute
)

// versity is shared by every test in one go test command. Each test receives its own bucket, and the reaper removes
// the server when the last test binary exits.
var versity = sync.OnceValues(func() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)

	defer cancel()

	started, err := testcontainers.Run(
		ctx,
		image,
		testcontainers.WithEnv(map[string]string{"ROOT_ACCESS_KEY": identifier, "ROOT_SECRET_KEY": secret}),
		testcontainers.WithEntrypoint("/bin/sh", "-c"),
		// Host directories may lack extended attributes, so metadata goes beside the objects.
		testcontainers.WithCmd("mkdir -p /objects /tmp/metadata && exec versitygw --port :7070 posix --sidecar /tmp/metadata /objects"),
		testcontainers.WithExposedPorts(port),
		testcontainers.WithReuseByName("vontask-runtime-versity-"+testcontainers.SessionID()),
		testcontainers.WithWaitStrategy(wait.ForListeningPort(port)),
	)

	if err != nil {
		return "", err
	}

	return started.PortEndpoint(ctx, port, "http")
})

// Start serves an empty bucket for the test, and skips the test in short mode. A directory keeps the objects on the
// host instead of in Docker's own storage. An empty one does not.
func Start(t testing.TB, directory string) asset.Access {
	t.Helper()

	if testing.Short() {
		t.Skip("needs an S3-compatible server in Docker, which -short leaves out")
	}

	ctx, cancel := context.WithTimeout(t.Context(), startTimeout)

	defer cancel()

	var endpoint string

	if directory == "" {
		found, err := versity()

		if err != nil {
			t.Fatalf("start S3-compatible server: %v", err)
		}

		endpoint = found
	} else {
		started, err := testcontainers.Run(
			ctx,
			image,
			testcontainers.WithEnv(map[string]string{"ROOT_ACCESS_KEY": identifier, "ROOT_SECRET_KEY": secret}),
			testcontainers.WithEntrypoint("/bin/sh", "-c"),
			// Host directories may lack extended attributes, so metadata goes beside the objects.
			testcontainers.WithCmd("mkdir -p /objects /tmp/metadata && exec versitygw --port :7070 posix --sidecar /tmp/metadata /objects"),
			testcontainers.WithExposedPorts(port),
			testcontainers.WithConfigModifier(func(config *container.Config) {
				// Files that root creates in a host directory could not be deleted after the test. Windows has no user ID.
				if user := os.Getuid(); directory != "" && user > 0 {
					config.User = strconv.Itoa(user)
				}
			}),
			testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
				if directory != "" {
					host.Binds = append(host.Binds, directory+":/objects")
				}
			}),
			testcontainers.WithWaitStrategy(wait.ForListeningPort(port)),
		)

		testcontainers.CleanupContainer(t, started)

		if err != nil {
			t.Fatalf("start S3-compatible server: %v", err)
		}

		endpoint, err = started.PortEndpoint(ctx, port, "http")

		if err != nil {
			t.Fatalf("locate S3-compatible server: %v", err)
		}
	}

	name := "assets-" + random(6)

	client := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: &endpoint,
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(identifier, secret, ""),
	})

	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
		t.Fatalf("create bucket: %v", err)
	}

	return asset.Access{
		Bucket: name, Endpoint: endpoint, Region: "us-east-1", Prefix: "runtime", Identifier: identifier,
		Secret: secret, Path: true,
	}
}
