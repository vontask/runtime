package asset_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
)

const (
	passed      = asset.OutcomePassed
	failed      = asset.OutcomeFailed
	unsupported = asset.OutcomeUnsupported
)

func find(t *testing.T, report asset.Report, name string) asset.Step {
	t.Helper()

	for _, step := range report.Steps {
		if step.Name == name {
			return step
		}
	}

	t.Fatalf("the report has no step %s: %+v", name, report.Steps)

	return asset.Step{}
}

func describe(report asset.Report) string {
	var text strings.Builder

	for _, step := range report.Steps {
		text.WriteString(step.Name + "=" + string(step.Outcome) + " " + step.Code + " " + step.Message + "\n")
	}

	return text.String()
}

func TestProbeAcceptsCompleteStores(t *testing.T) {
	fake := &assettest.Fake{}
	store := asset.NewRemote(fake.Serve(t))
	report := store.Probe(t.Context(), "assets/checks/one")

	if len(report.Steps) != 10 || !report.Passed() {
		t.Fatalf("report:\n%s", describe(report))
	}

	for _, step := range report.Steps {
		if step.Outcome != passed {
			t.Errorf("%s was %s: %s", step.Name, step.Outcome, step.Message)
		}
	}

	if keys := fake.Keys(); len(keys) != 0 {
		t.Errorf("the self-test left %v", keys)
	}

	directory := t.TempDir()
	local, err := asset.NewLocal(directory)
	check(t, err)

	if report := local.Probe(t.Context(), "assets/checks/one"); !report.Passed() || len(report.Steps) != 4 {
		t.Errorf("local report:\n%s", describe(report))
	}
}

// A store that ignores digests would let a client replace content after it was checked.
func TestProbeFindsStoresThatIgnoreDigests(t *testing.T) {
	fake := &assettest.Fake{Careless: true, Forgetful: true}
	report := asset.NewRemote(fake.Serve(t)).Probe(t.Context(), "assets/checks/one")

	if step := find(t, report, asset.StepDigest); step.Outcome != unsupported || step.Code != "digest_ignored" {
		t.Errorf("digest step: %+v", step)
	}

	if step := find(t, report, asset.StepConditional); step.Outcome != unsupported || step.Code != "condition_ignored" {
		t.Errorf("conditional step: %+v", step)
	}

	if !report.Passed() || report.Holds(asset.StepDigest) {
		t.Errorf("the store must stay usable without direct uploads:\n%s", describe(report))
	}

	if keys := fake.Keys(); len(keys) != 0 {
		t.Errorf("the self-test left %v", keys)
	}
}

func TestProbeNamesTheMissingPermission(t *testing.T) {
	for permission, name := range map[string]string{
		"s3:ListBucket": asset.StepList, "s3:PutObject": asset.StepWrite, "s3:GetObject": asset.StepRead,
		"s3:ListMultipartUploadParts": asset.StepParts, "s3:ListBucketMultipartUploads": asset.StepUploads,
		"s3:AbortMultipartUpload": asset.StepAbort, "s3:DeleteObject": asset.StepDelete,
	} {
		t.Run(permission, func(t *testing.T) {
			fake := &assettest.Fake{Denied: []string{permission}}
			report := asset.NewRemote(fake.Serve(t)).Probe(t.Context(), "assets/checks/one")
			step := find(t, report, name)

			if step.Outcome != failed || step.Code != "forbidden" || !strings.Contains(step.Message, permission) {
				t.Errorf("step: %+v", step)
			}

			if report.Passed() {
				t.Error("the report passed")
			}

			if name == asset.StepList && !report.Holds(asset.StepRead, asset.StepMultipart, asset.StepDelete) {
				t.Errorf("a missing permission to list was blamed on other steps:\n%s", describe(report))
			}
		})
	}
}

func TestProbeExplainsWrongSettings(t *testing.T) {
	access := (&assettest.Fake{}).Serve(t)

	missing := access
	missing.Bucket = "elsewhere"

	silent := access
	silent.Endpoint = "http://127.0.0.1:1"

	for code, access := range map[string]asset.Access{"bucket_missing": missing, "unreachable": silent} {
		report := asset.NewRemote(access).Probe(t.Context(), "assets/checks/one")
		text := describe(report)

		if report.Steps[0].Code != code || report.Steps[1].Outcome != asset.OutcomeSkipped {
			t.Errorf("expected %s:\n%s", code, text)
		}

		for _, secret := range []string{access.Secret, access.Identifier, access.Endpoint} {
			if strings.Contains(text, secret) {
				t.Errorf("the report repeats %q", secret)
			}
		}
	}
}

func TestProbeRunsAgainstRealStores(t *testing.T) {
	for name, access := range startStores(t) {
		t.Run(name, func(t *testing.T) {
			store := asset.NewRemote(access)
			report := store.Probe(t.Context(), "assets/checks/one")

			t.Logf("%s:\n%s", name, describe(report))

			if !report.Passed() {
				t.Error("the self-test failed")
			}

			check(t, store.Walk(t.Context(), "", func(keys []string) error {
				if len(keys) > 0 {
					t.Errorf("the self-test left %v", keys)
				}

				return nil
			}))
		})
	}
}

// The SDK keeps signing keys by access key ID, so the same ID with another secret is the difficult case.
func TestSecretsAreReadAgain(t *testing.T) {
	for name, access := range startStores(t) {
		t.Run(name, func(t *testing.T) {
			right := access.Secret

			access.File = filepath.Join(t.TempDir(), "secret")
			access.Secret = strings.Repeat("0", len(right))

			rewrite := func(content string) {
				check(t, os.WriteFile(access.File, []byte(content+"\n"), 0o600))
			}

			rewrite(access.Secret)

			store := asset.NewRemote(access)
			ctx := context.Background()

			expect := func(code string) {
				t.Helper()

				err := store.Save(ctx, "object", []byte("content"))

				if code == "" {
					check(t, err)

					return
				}

				if found, _ := asset.Explain(err, "s3:PutObject"); err == nil || (found != code && found != "forbidden") {
					t.Fatalf("a wrong secret gave %s: %v", found, err)
				}
			}

			expect("credentials_refused")

			if changed, err := store.Refresh(); changed || err != nil {
				t.Fatalf("an unchanged secret gave %v, %v", changed, err)
			}

			rewrite(right)

			if changed, err := store.Refresh(); !changed || err != nil {
				t.Fatalf("a changed secret gave %v, %v", changed, err)
			}

			expect("")

			// An operator may be writing the file at this moment, which must not interrupt the service.
			rewrite("")

			if changed, err := store.Refresh(); changed || err == nil {
				t.Fatalf("an empty file gave %v, %v", changed, err)
			}

			expect("")
			rewrite(strings.Repeat("1", len(right)))

			if changed, err := store.Refresh(); !changed || err != nil {
				t.Fatalf("a changed secret gave %v, %v", changed, err)
			}

			expect("credentials_refused")
		})
	}
}

// hosted returns access to a real bucket, or skips the test. The prefix is new, so that runs cannot disturb each other.
func hosted(t *testing.T, service string) (asset.Access, asset.Access) {
	t.Helper()

	if testing.Short() {
		t.Skip("needs a real bucket, which -short leaves out")
	}

	lookup := func(name string) string {
		return os.Getenv("RUNTIME_TEST_" + service + "_" + name)
	}

	access := asset.Access{
		Bucket: lookup("BUCKET"), Endpoint: lookup("ENDPOINT"), Region: lookup("REGION"),
		Identifier: lookup("ACCESS_KEY_ID"), Secret: lookup("SECRET_ACCESS_KEY"),
		Prefix: "runtime-tests/" + uuid.NewString(),
	}

	if access.Bucket == "" || access.Identifier == "" || access.Secret == "" {
		t.Skipf("RUNTIME_TEST_%s_BUCKET, _ACCESS_KEY_ID, and _SECRET_ACCESS_KEY name no bucket", service)
	}

	if access.Region == "" {
		access.Region = "us-east-1"
	}

	access.Client = &http.Client{Transport: fence{access}}

	reader := access
	reader.Identifier, reader.Secret = lookup("READ_ACCESS_KEY_ID"), lookup("READ_SECRET_ACCESS_KEY")

	t.Logf("everything is stored below %s", access.Prefix)
	t.Cleanup(func() { sweep(t, access) })

	return access, reader
}

// fence refuses every request that is not for an object below the prefix or a listing of it, because the bucket of a
// hosted service can hold other data that its key could change.
type fence struct {
	access asset.Access
}

func (fence fence) RoundTrip(request *http.Request) (*http.Response, error) {
	below := fence.access.Prefix + "/"
	key := strings.TrimPrefix(request.URL.Path, "/")

	if fence.access.Path {
		key = strings.TrimPrefix(strings.TrimPrefix(key, fence.access.Bucket), "/")
	}

	object := strings.HasPrefix(key, below) && path.Clean(key) == key
	listing := key == "" && request.Method == http.MethodGet && strings.HasPrefix(request.URL.Query().Get("prefix"), below)

	if !object && !listing {
		return nil, fmt.Errorf("the test sent %s outside %s", request.Method, below)
	}

	return http.DefaultTransport.RoundTrip(request)
}

// sweep removes everything below the prefix, including uploads that a failed test left unfinished, and proves it.
func sweep(t *testing.T, access asset.Access) {
	t.Helper()

	ctx := context.Background()
	store := asset.NewRemote(access)
	client := s3.New(s3.Options{
		Region: access.Region, UsePathStyle: access.Path, HTTPClient: access.Client,
		Credentials: credentials.NewStaticCredentialsProvider(access.Identifier, access.Secret, ""),
	}, func(options *s3.Options) {
		if access.Endpoint != "" {
			options.BaseEndpoint = &access.Endpoint
		}
	})

	remaining := func() (keys []string, err error) {
		err = store.Walk(ctx, "", func(found []string) error {
			keys = append(keys, found...)

			return nil
		})

		if err != nil {
			return nil, err
		}

		pages := s3.NewListMultipartUploadsPaginator(client, &s3.ListMultipartUploadsInput{
			Bucket: &access.Bucket, Prefix: aws.String(access.Prefix + "/"),
		})

		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)

			if err != nil {
				return nil, err
			}

			for _, upload := range page.Uploads {
				keys = append(keys, strings.TrimPrefix(aws.ToString(upload.Key), access.Prefix+"/"))
			}
		}

		return keys, nil
	}

	keys, err := remaining()

	for _, key := range keys {
		err = errors.Join(err, store.Discard(ctx, key))
	}

	if err == nil {
		keys, err = remaining()
	}

	if err != nil || len(keys) > 0 {
		t.Errorf("remove what is left below %s by hand: %v, %v", access.Prefix, keys, err)
	}
}

// The hosted tests can use a bucket that holds other data, so nothing outside their prefix may change or be listed.
func TestHostedStoresStayBelowTheirPrefix(t *testing.T) {
	access := assettest.Start(t, "")
	access.Prefix = "somebody-else"
	other := asset.NewRemote(access)

	check(t, other.Save(t.Context(), "file", []byte("content")))

	unfinished, err := other.Begin(t.Context(), "unfinished")
	check(t, err)

	access.Prefix = "runtime-tests/one"
	access.Client = &http.Client{Transport: fence{access}}

	store := asset.NewRemote(access)

	if report := store.Probe(t.Context(), "assets/checks/one"); !report.Passed() {
		t.Errorf("the self-test needs more than its prefix:\n%s", describe(report))
	}

	testRemote(t, access)
	check(t, store.Save(t.Context(), "left", []byte("content")))

	_, err = store.Begin(t.Context(), "left-unfinished")
	check(t, err)
	sweep(t, access)

	for _, key := range []string{"../../somebody-else/file", "../two/file"} {
		if store.Save(t.Context(), key, []byte("changed")) == nil || store.Discard(t.Context(), key) == nil {
			t.Errorf("%s was reached", key)
		}
	}

	if content := read(t, other, "file", 0); string(content) != "content" {
		t.Errorf("content = %q", content)
	}

	if _, err := other.Write(t.Context(), asset.Part{Key: "unfinished", Session: unfinished, Number: 1}, []byte("a")); err != nil {
		t.Errorf("the other upload was aborted: %v", err)
	}
}

func TestHostedStores(t *testing.T) {
	for name, service := range map[string]string{"Cloudflare R2": "R2", "Amazon S3": "S3"} {
		t.Run(name, func(t *testing.T) {
			access, _ := hosted(t, service)
			report := asset.NewRemote(access).Probe(t.Context(), "assets/checks/one")

			t.Logf("%s:\n%s", name, describe(report))

			if !report.Passed() {
				t.Error("the self-test failed")
			}

			testRemote(t, access)
		})
		t.Run(name+" with a key for imports", func(t *testing.T) {
			access, reader := hosted(t, service)

			if reader.Identifier == "" || reader.Secret == "" {
				t.Skipf("RUNTIME_TEST_%s_READ_ACCESS_KEY_ID and _READ_SECRET_ACCESS_KEY name no key", service)
			}

			testReader(t, access, reader)
		})
	}
}

func TestImportsNeedOnlyReadAccess(t *testing.T) {
	garage := assettest.StartGarage(t)

	garage.Bucket(t, "backups")
	testReader(t, garage.Key(t, "backups", "read", "write"), garage.Key(t, "backups", "read"))
}

// testReader checks that a key which can only read passes the test for imports and fails the one for everything else.
func testReader(t *testing.T, access asset.Access, reader asset.Access) {
	ctx := t.Context()

	check(t, asset.NewRemote(access).Save(ctx, "existing/backup.tar", []byte("content")))

	store := asset.NewRemote(reader)

	if report := store.Sample(ctx); !report.Holds(asset.StepList, asset.StepRead) {
		t.Errorf("sample:\n%s", describe(report))
	}

	if content := read(t, store, "existing/backup.tar", 0); string(content) != "content" {
		t.Errorf("content = %q", content)
	}

	step := find(t, store.Probe(ctx, "checks/one"), asset.StepWrite)

	if step.Outcome != failed || step.Code != "forbidden" {
		t.Errorf("a key that must only read wrote: %+v", step)
	}

	if err := store.Discard(ctx, "existing/backup.tar"); err == nil {
		t.Error("a key that must only read deleted an object")
	}

	if size, err := store.Measure(ctx, "existing/backup.tar"); err != nil || size != 7 {
		t.Errorf("the object that was read is gone: %d, %v", size, err)
	}
}

// Several purposes and servers can share a directory and test it at the same moment.
func TestLocalProbesRunAtOnce(t *testing.T) {
	store, err := asset.NewLocal(t.TempDir())
	check(t, err)

	var group sync.WaitGroup

	for _, purpose := range []string{"assets", "transfers", "backups"} {
		group.Go(func() {
			for range 20 {
				if report := store.Probe(t.Context(), purpose+"/checks/one"); !report.Passed() {
					t.Errorf("%s:\n%s", purpose, describe(report))

					return
				}
			}
		})
	}

	group.Wait()
}

func TestLocalFailuresAreNotBlamedOnTheNetwork(t *testing.T) {
	_, err := os.Open(filepath.Join(t.TempDir(), "missing"))

	if code, message := asset.Explain(err, ""); code != "store_failed" || !strings.Contains(message, "directory") {
		t.Errorf("%s: %s", code, message)
	}
}

func TestWalkReturnsKeysBelowPrefix(t *testing.T) {
	access := (&assettest.Fake{}).Serve(t)
	access.Prefix = "runtime"

	local, err := asset.NewLocal(t.TempDir())
	check(t, err)

	for name, store := range map[string]asset.Backend{"local": local, "remote": asset.NewRemote(access)} {
		for _, key := range []string{"assets/one", "assets/two/three", "assetsother/four"} {
			check(t, store.Save(t.Context(), key, []byte("content")))
		}

		// Saving does not replace what another server may already have written.
		check(t, store.Save(t.Context(), "assets/one", []byte("other")))

		if size, err := store.Measure(t.Context(), "assets/one"); err != nil || size != 7 {
			t.Errorf("%s: size %d, %v", name, size, err)
		}

		if _, err := store.Measure(t.Context(), "assets/none"); !errors.Is(err, asset.ErrMissing) {
			t.Errorf("%s: err = %v", name, err)
		}

		var found []string

		check(t, store.Walk(t.Context(), "assets", func(keys []string) error {
			found = append(found, keys...)

			return nil
		}))

		slices.Sort(found)

		if !slices.Equal(found, []string{"assets/one", "assets/two/three"}) {
			t.Errorf("%s: found %v", name, found)
		}
	}
}

func TestReadSecretHidesThePath(t *testing.T) {
	for _, path := range []string{"", "secret-in-the-wrong-place", t.TempDir()} {
		if _, err := asset.ReadSecret(path); err == nil || (path != "" && strings.Contains(err.Error(), path)) {
			t.Errorf("reading %q gave %v", path, err)
		}
	}
}
