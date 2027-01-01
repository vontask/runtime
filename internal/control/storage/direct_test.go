package storage_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const directPart = 16 << 20

// gate stands between the server and a store, and can hold back whatever reads an object.
type gate struct {
	mutex sync.Mutex

	closed chan struct{}

	ranges []string
}

func (gate *gate) serve(t *testing.T, access asset.Access) asset.Access {
	t.Helper()

	target, err := url.Parse(access.Endpoint)
	check(t, err)

	proxy := &httputil.ReverseProxy{Rewrite: func(request *httputil.ProxyRequest) {
		request.SetURL(target)
		// The signature covers the name of the host.
		request.Out.Host = request.In.Host
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == get && strings.Contains(r.URL.Path, "/assets/") && !r.URL.Query().Has("uploadId") {
			gate.mutex.Lock()
			closed := gate.closed
			gate.ranges = append(gate.ranges, r.Header.Get("Range"))
			gate.mutex.Unlock()

			if closed != nil {
				select {
				case <-closed:
				case <-r.Context().Done():
					return
				}
			}
		}

		proxy.ServeHTTP(w, r)
	}))

	t.Cleanup(server.Close)

	access.Endpoint = server.URL

	return access
}

func (gate *gate) shut() func() {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()

	closed := make(chan struct{})
	gate.closed = closed

	return sync.OnceFunc(func() {
		gate.mutex.Lock()
		defer gate.mutex.Unlock()

		gate.closed = nil
		close(closed)
	})
}

// saw reports whether somebody read from the given byte to the end.
func (gate *gate) saw(start int64) bool {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()

	return slices.Contains(gate.ranges, "bytes="+strconv.FormatInt(start, 10)+"-")
}

// stores runs a test against each real server.
func stores(t *testing.T, run func(t *testing.T, access asset.Access)) {
	t.Run("versity", func(t *testing.T) { run(t, assettest.Start(t, "")) })

	t.Run("garage", func(t *testing.T) {
		garage := assettest.StartGarage(t)

		garage.Bucket(t, "uploads")
		run(t, garage.Key(t, "uploads", "read", "write"))
	})
}

func generate(seed byte, size int) []byte {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(content)

	return content
}

func piece(content []byte, offset int64) []byte {
	return content[offset:min(offset+directPart, int64(len(content)))]
}

func (site *site) begin(t *testing.T, name string, content []byte, digest string) generated.Upload {
	t.Helper()

	return controltest.Expect[generated.Upload](t, site.root, 201, post, site.prefix+"/uploads", object{
		"scopeId": site.scope, "name": name, "digest": digest, "size": len(content),
	})
}

func fingerprint(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

func (site *site) request(content []byte, offsets ...int64) object {
	parts := []object{}

	for _, offset := range offsets {
		sum := md5.Sum(piece(content, offset))
		parts = append(parts, object{"offset": offset, "digest": base64.StdEncoding.EncodeToString(sum[:])})
	}

	return object{"parts": parts}
}

// offered waits for the self-test of the profile, before which a server offers no storage.
func (site *site) offered(t *testing.T, id uuid.UUID) {
	t.Helper()

	eventually(t, "storage is not offered", func() bool {
		return controltest.Expect[generated.Upload](
			t, site.root, 200, get, site.prefix+"/uploads/"+id.String(), nil,
		).Direct
	})
}

// invite returns addresses, whose signatures must not appear anywhere from then on.
func (site *site) invite(t *testing.T, id uuid.UUID, content []byte, offsets ...int64) generated.TransferAddressList {
	t.Helper()

	site.offered(t, id)

	body, err := json.Marshal(site.request(content, offsets...))
	check(t, err)

	// Two requests in one second get the same signature, which the usual caller would take for a leak.
	request, err := http.NewRequestWithContext(
		t.Context(), post, site.URL+"/api/v1"+site.prefix+"/transfers/"+id.String()+"/addresses", bytes.NewReader(body),
	)
	check(t, err)
	site.root.Authorise(request)
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)
	check(t, err)

	defer response.Body.Close()

	if response.StatusCode != 200 || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, headers %v", response.StatusCode, response.Header)
	}

	var issued generated.TransferAddressList

	check(t, json.NewDecoder(response.Body).Decode(&issued))

	for _, item := range issued.Items {
		parsed, err := url.Parse(item.URL)
		check(t, err)

		signature := parsed.Query().Get("X-Amz-Signature")

		if signature == "" {
			t.Fatal("an address without a signature")
		}

		site.Seeds().Add(signature)
	}

	return issued
}

// deliver sends content to storage as a browser would, without any credential of the server.
func deliver(t *testing.T, address generated.TransferAddress, content []byte) int {
	t.Helper()

	// A store that refuses content may leave it unread without closing the connection, and then nobody answers.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	sent := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) { sent = true },
	})

	request, err := http.NewRequestWithContext(ctx, put, address.URL, bytes.NewReader(content))
	check(t, err)

	for name, value := range address.Headers {
		if !strings.EqualFold(name, "Content-Length") {
			request.Header.Set(name, value)
		}
	}

	response, err := http.DefaultClient.Do(request)

	// A store may close the connection before it has read content that it refuses.
	if err != nil {
		t.Logf("storage gave no answer, although all content was sent = %t: %v", sent, errors.Unwrap(err))

		return 0
	}

	_ = response.Body.Close()

	return response.StatusCode
}

func (site *site) send(t *testing.T, id uuid.UUID, content []byte, offsets ...int64) {
	t.Helper()

	issued := site.invite(t, id, content, offsets...)

	if len(issued.Items) != len(offsets) {
		t.Fatalf("%d addresses for %d parts", len(issued.Items), len(offsets))
	}

	for _, item := range issued.Items {
		if status := deliver(t, item, piece(content, item.Offset)); status != 200 {
			t.Fatalf("the part at %d returned %d", item.Offset, status)
		}
	}
}

func (site *site) relay(t *testing.T, id uuid.UUID, offset int64, content []byte) {
	t.Helper()

	address := fmt.Sprintf("%s/api/v1%s/uploads/%s/content?offset=%d", site.URL, site.prefix, id, offset)
	request, err := http.NewRequestWithContext(t.Context(), put, address, bytes.NewReader(content))
	check(t, err)
	site.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)
	check(t, err)

	_ = response.Body.Close()

	if response.StatusCode != 200 {
		t.Fatalf("the relayed part returned %d", response.StatusCode)
	}
}

func (site *site) complete(t *testing.T, id uuid.UUID) generated.AssetVersion {
	t.Helper()

	return controltest.Expect[generated.AssetVersion](
		t, site.root, 201, post, site.prefix+"/uploads/"+id.String()+"/complete", nil,
	)
}

// eventually waits for something that a server does in the background.
func eventually(t *testing.T, what string, reached func() bool) {
	t.Helper()

	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if reached() {
			return
		}
	}

	t.Fatal(what)
}

// verdict waits until the server has judged a version.
func (site *site) verdict(t *testing.T, version generated.AssetVersion) generated.AssetVersion {
	t.Helper()

	path := fmt.Sprintf("%s/assets/%s/versions", site.prefix, version.AssetID)

	eventually(t, "the version is still being verified", func() bool {
		listed := controltest.Expect[generated.AssetVersionPage](t, site.root, 200, get, path, nil)

		for _, item := range listed.Items {
			if item.Version == version.Version {
				version = item
			}
		}

		examining := version.Examination != nil && *version.Examination == generated.AssetExaminationPending

		return *version.Verification == generated.AssetVerificationFailed ||
			*version.Verification == generated.AssetVerificationConfirmed && !examining
	})

	return version
}

func (site *site) refer(t *testing.T, version generated.AssetVersion) (string, object) {
	t.Helper()

	draft := controltest.Expect[generated.Draft](t, site.root, 201, post, site.prefix+"/drafts", object{"title": "Draft"})

	return site.prefix + "/drafts/" + draft.ID.String(), object{
		"scopeId": site.scope, "kind": "asset", "path": "world.zip",
		"asset": object{"id": version.AssetID, "version": version.Version},
	}
}

// leftovers returns the objects and unfinished uploads in a store.
func leftovers(t *testing.T, access asset.Access) []string {
	t.Helper()

	client := dial(access)
	objects, err := client.ListObjectsV2(t.Context(), &s3.ListObjectsV2Input{Bucket: &access.Bucket})
	check(t, err)
	uploads, err := client.ListMultipartUploads(t.Context(), &s3.ListMultipartUploadsInput{Bucket: &access.Bucket})
	check(t, err)

	var found []string

	for _, item := range objects.Contents {
		found = append(found, *item.Key)
	}

	for _, item := range uploads.Uploads {
		found = append(found, "unfinished "+*item.Key)
	}

	// What the self-test and the record of the installation need is not left over.
	return slices.DeleteFunc(found, func(key string) bool {
		return strings.Contains(key, "assets/checks/") || strings.HasSuffix(key, "assets/installation")
	})
}

func dial(access asset.Access) *s3.Client {
	return s3.New(s3.Options{
		Region: access.Region, BaseEndpoint: &access.Endpoint, UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(access.Identifier, access.Secret, ""),
	})
}

// tidy lets every address expire and starts a server, whose first act is to clean up.
func (site *site) tidy(t *testing.T) {
	t.Helper()

	_, err := site.Pool.Exec(t.Context(), "UPDATE transfers SET addressed_until = now() - interval '1 second'")
	check(t, err)

	site.join(t, nothing)

	eventually(t, "the object of a finished transfer is still recorded", func() bool {
		var waiting int

		const statement = "SELECT count(*) FROM transfers WHERE finished_at IS NOT NULL AND object_key IS NOT NULL"

		check(t, site.Pool.QueryRow(t.Context(), statement).Scan(&waiting))

		return waiting == 0
	})
}

func nothing(*settings.Settings) {}

func TestDirectUploadIsVerifiedBeforePublication(t *testing.T) {
	stores(t, func(t *testing.T, access asset.Access) {
		barrier := &gate{}
		site := openSite(t, assetsIn(barrier.serve(t, access)))
		content := generate(1, 2*directPart+1000)
		upload := site.begin(t, "world.zip", content, fingerprint(content))

		if upload.PartSize != directPart {
			t.Fatalf("upload = %+v", upload)
		}

		issued := site.invite(t, upload.ID, content, 0, directPart, 2*directPart)

		if len(issued.Items) != 3 || len(issued.Held) != 0 {
			t.Fatalf("%d addresses, held %v", len(issued.Items), issued.Held)
		}

		// The address is bound to both the digest and the size of its part.
		wrong := slices.Clone(piece(content, 0))
		wrong[7]++

		if status := deliver(t, issued.Items[0], wrong); status == 200 {
			t.Fatal("the store took a part with another digest")
		}

		if status := deliver(t, issued.Items[0], piece(content, 0)[:1000]); status == 200 {
			t.Fatal("the store took a part of another size")
		}

		for _, index := range []int{0, 2} {
			if status := deliver(t, issued.Items[index], piece(content, issued.Items[index].Offset)); status != 200 {
				t.Fatalf("part %d returned %d", index, status)
			}
		}

		parts := controltest.Expect[generated.TransferParts](
			t, site.root, 200, get, site.prefix+"/transfers/"+upload.ID.String()+"/parts", nil,
		)

		if len(parts.Received) != 2 || parts.Received[1].Offset != 2*directPart || parts.Received[1].Size != 1000 {
			t.Fatalf("received = %+v", parts.Received)
		}

		controltest.Refuse(t, site.root, "upload_offset", post, site.prefix+"/uploads/"+upload.ID.String()+"/complete", nil)

		// Another server continues the interrupted upload, and gives no address for what is there.
		other := site.join(t, nothing)
		resumed := other.begin(t, "world.zip", content, fingerprint(content))

		if resumed.ID != upload.ID || resumed.Received != directPart {
			t.Fatalf("resumed = %+v", resumed)
		}

		issued = other.invite(t, upload.ID, content, 0, directPart, 2*directPart)

		if len(issued.Items) != 1 || !slices.Equal(issued.Held, []int64{0, 2 * directPart}) {
			t.Fatalf("%d addresses, held %v", len(issued.Items), issued.Held)
		}

		if status := deliver(t, issued.Items[0], piece(content, directPart)); status != 200 {
			t.Fatalf("the last part returned %d", status)
		}

		open := barrier.shut()

		defer open()

		version := other.complete(t, upload.ID)

		if again := site.complete(t, upload.ID); again.AssetID != version.AssetID || again.Version != version.Version {
			t.Fatalf("completing again returned %+v", again)
		}

		if version.Available || *version.Verification != generated.AssetVerificationDeclared {
			t.Fatalf("version = %+v", version)
		}

		if response := site.root.Send(t, get, site.path(version), nil); response.Status < 400 {
			t.Fatalf("content that nobody verified was served with %d", response.Status)
		}

		draft, change := site.refer(t, version)

		controltest.Expect[any](t, site.root, 200, put, draft+"/changes", change)

		preview := controltest.Expect[generated.Preview](t, site.root, 200, get, draft+"/preview", nil)

		if len(*preview.PendingAssets) != 1 || len(preview.Violations) != 0 {
			t.Fatalf("preview = %+v", preview)
		}

		failure := controltest.Refuse(t, site.root, "asset_unverified", post, draft+"/publish", object{})

		if !strings.Contains(failure.Message, "world.zip v1") {
			t.Errorf("message = %s", failure.Message)
		}

		controltest.Refuse(
			t, site.root, "transfer_verifying", http.MethodDelete, site.prefix+"/transfers/"+upload.ID.String(), nil,
		)
		controltest.Refuse(
			t, site.root, "transfer_verifying", post, site.prefix+"/transfers/"+upload.ID.String()+"/addresses",
			site.request(content, 0),
		)

		open()

		if version = site.verdict(t, version); *version.Verification != generated.AssetVerificationConfirmed {
			t.Fatalf("version = %+v", version)
		}

		controltest.Expect[any](t, site.root, 201, post, draft+"/publish", object{})
		site.reads(t, version, string(content))

		if len(audited(t, site.Pool, "asset.confirmed")) != 1 {
			t.Error("the verification was not audited")
		}

		site.tidy(t)

		if found := leftovers(t, access); len(found) != 1 {
			t.Errorf("storage holds %v", found)
		}
	})
}

func TestWrongContentNeverBecomesUsable(t *testing.T) {
	stores(t, func(t *testing.T, access asset.Access) {
		site := openSite(t, assetsIn(access))
		content := generate(2, directPart+1000)
		upload := site.begin(t, "world.zip", content, strings.Repeat("ab", 32))

		site.send(t, upload.ID, content, 0, directPart)

		draft := ""
		version := site.complete(t, upload.ID)
		draft, change := site.refer(t, version)

		// The verification may be quicker than this request, which then fails for the same reason.
		early := site.root.Send(t, put, draft+"/changes", change)

		version = site.verdict(t, version)

		if *version.Verification != generated.AssetVerificationFailed || *version.Failure != "digest_mismatch" || version.Available {
			t.Fatalf("version = %+v", version)
		}

		if early.Status == 200 {
			controltest.Expect[generated.Preview](t, site.root, 200, get, draft+"/preview", nil)

			if response := site.root.Send(t, post, draft+"/publish", object{}); response.Status != 409 && response.Status != 422 {
				t.Fatalf("publication returned %d: %s", response.Status, response.Body)
			}
		}

		controltest.Refuse(t, site.root, "asset_unavailable", put, draft+"/changes", change)

		if response := site.root.Send(t, get, site.path(version), nil); response.Status < 400 {
			t.Fatalf("wrong content was served with %d", response.Status)
		}

		site.tidy(t)

		if found := leftovers(t, access); len(found) != 0 {
			t.Errorf("storage holds %v", found)
		}

		// The same file under its true digest is unaffected.
		again := site.begin(t, "world.zip", content, fingerprint(content))

		site.send(t, again.ID, content, 0, directPart)

		if version = site.verdict(t, site.complete(t, again.ID)); version.Version != 2 || !version.Available {
			t.Fatalf("version = %+v", version)
		}
	})
}

func TestAnotherServerFinishesTheVerification(t *testing.T) {
	const size = 4*directPart + 1000

	barrier := &gate{}
	access := barrier.serve(t, assettest.Start(t, ""))
	site := openSite(t, func(configured *settings.Settings) {
		assetsIn(access)(configured)

		configured.Transfers.Rate = 8 << 20
	})
	content := generate(3, size)
	upload := site.begin(t, "world.zip", content, fingerprint(content))

	site.send(t, upload.ID, content, 0, directPart, 2*directPart, 3*directPart, 4*directPart)

	version := site.complete(t, upload.ID)
	verified := int64(0)
	saved := func() bool {
		check(t, site.Pool.QueryRow(t.Context(), "SELECT verified FROM transfers WHERE id = $1", upload.ID).Scan(&verified))

		return verified > 0
	}

	eventually(t, "no progress was saved", saved)
	site.Stop()
	saved()

	if verified >= size {
		t.Fatal("the first server had already finished")
	}

	// A server that dies cannot release its claim, unlike the one that was stopped here.
	_, err := site.Pool.Exec(t.Context(), `
		UPDATE transfer_ends SET claimed_until = clock_timestamp() + interval '3 seconds'
		WHERE transfer_id = $1 AND side = 'target'`, upload.ID)
	check(t, err)

	lapses := time.Now().Add(3 * time.Second)
	other := site.join(t, nothing)
	version = other.verdict(t, version)

	if *version.Verification != generated.AssetVerificationConfirmed || time.Now().Before(lapses.Add(-time.Second)) {
		t.Fatalf("version = %+v", version)
	}

	if !barrier.saw(verified) {
		t.Errorf("the second server did not continue at %d", verified)
	}

	other.reads(t, version, string(content))
}

func TestCancelledDirectUploadLeavesNothing(t *testing.T) {
	stores(t, func(t *testing.T, access asset.Access) {
		site := openSite(t, assetsIn(access))
		content := generate(4, 2*directPart)
		upload := site.begin(t, "world.zip", content, fingerprint(content))
		issued := site.invite(t, upload.ID, content, 0, directPart)

		if status := deliver(t, issued.Items[0], piece(content, 0)); status != 200 {
			t.Fatalf("the part returned %d", status)
		}

		if len(leftovers(t, access)) != 1 {
			t.Fatal("the unfinished upload cannot be seen")
		}

		controltest.Expect[any](t, site.root, 204, http.MethodDelete, site.prefix+"/uploads/"+upload.ID.String(), nil)
		site.tidy(t)

		if found := leftovers(t, access); len(found) != 0 {
			t.Errorf("storage holds %v", found)
		}

		if status := deliver(t, issued.Items[1], piece(content, directPart)); status == 200 {
			t.Error("the address still works")
		}

		if found := leftovers(t, access); len(found) != 0 {
			t.Errorf("storage holds %v after the refused part", found)
		}
	})
}

func TestExpiredAddressIsReplaced(t *testing.T) {
	stores(t, func(t *testing.T, access asset.Access) {
		site := openSite(t, assetsIn(access))
		content := generate(5, directPart+1000)
		upload := site.begin(t, "world.zip", content, fingerprint(content))

		site.send(t, upload.ID, content, directPart)

		var key, session string

		check(t, site.Pool.QueryRow(
			t.Context(), "SELECT object_key, session FROM transfers WHERE id = $1", upload.ID,
		).Scan(&key, &session))

		// The same request as the server signs, with a shorter life.
		sum := md5.Sum(piece(content, 0))
		signed, err := s3.NewPresignClient(dial(access)).PresignUploadPart(t.Context(), &s3.UploadPartInput{
			Bucket: &access.Bucket, Key: aws.String(strings.TrimPrefix(access.Prefix+"/"+key, "/")), UploadId: &session,
			PartNumber: aws.Int32(1), ContentLength: aws.Int64(directPart),
			ContentMD5: aws.String(base64.StdEncoding.EncodeToString(sum[:])),
		}, s3.WithPresignExpires(time.Second))
		check(t, err)

		time.Sleep(2500 * time.Millisecond)

		expired := generated.TransferAddress{
			URL: signed.URL, Headers: map[string]string{"Content-MD5": base64.StdEncoding.EncodeToString(sum[:])},
		}

		if status := deliver(t, expired, piece(content, 0)); status == 200 {
			t.Fatalf("the expired address returned %d", status)
		}

		site.send(t, upload.ID, content, 0)

		if version := site.verdict(t, site.complete(t, upload.ID)); !version.Available {
			t.Fatalf("version = %+v", version)
		}
	})
}

func TestPartsFallBackToTheServer(t *testing.T) {
	stores(t, func(t *testing.T, access asset.Access) {
		site := openSite(t, assetsIn(access))
		content := generate(6, 3*directPart)
		upload := site.begin(t, "world.zip", content, fingerprint(content))

		site.send(t, upload.ID, content, 0, 2*directPart)
		site.relay(t, upload.ID, directPart, piece(content, directPart))

		found := controltest.Expect[generated.Upload](t, site.root, 200, get, site.prefix+"/uploads/"+upload.ID.String(), nil)

		if found.Received != found.Size {
			t.Fatalf("received %d of %d", found.Received, found.Size)
		}

		version := site.verdict(t, site.complete(t, upload.ID))

		if !version.Available {
			t.Fatalf("version = %+v", version)
		}

		site.reads(t, version, string(content))
	})
}

func TestDirectUploadsNeedPermission(t *testing.T) {
	access := (&assettest.Fake{}).Serve(t)
	content := generate(7, directPart+1000)

	for name, change := range map[string]func(*settings.Settings){
		"profile": func(configured *settings.Settings) {
			assetsIn(access)(configured)

			profile := configured.Storage.Profiles["files"]
			profile.Direct = false
			configured.Storage.Profiles["files"] = profile
		},
		"routes": func(configured *settings.Settings) {
			assetsIn(access)(configured)

			configured.Transfers.Storage = false
		},
		"directory": nothing,
	} {
		t.Run(name, func(t *testing.T) {
			site := openSite(t, change)
			upload := site.begin(t, "world.zip", content, fingerprint(content))

			if upload.Direct {
				t.Error("the upload offers storage")
			}

			controltest.Refuse(
				t, site.root, "transfer_unsupported", post, site.prefix+"/transfers/"+upload.ID.String()+"/addresses",
				site.request(content, 0),
			)
			site.relay(t, upload.ID, 0, piece(content, 0))
			site.relay(t, upload.ID, directPart, piece(content, directPart))

			version := site.complete(t, upload.ID)

			if *version.Verification != generated.AssetVerificationConfirmed || !version.Available {
				t.Errorf("version = %+v", version)
			}
		})
	}
}

// Releases take their assets from revisions, which cannot refer to such a version. The lock refuses it all the same.
func TestReleaseRefusesUnverifiedAssets(t *testing.T) {
	site := openSite(t, nothing)
	version := site.upload(t, "one.jar", "first")
	draft, change := site.refer(t, version)
	environment := controltest.Expect[generated.Environment](
		t, site.root, 201, post, site.prefix+"/environments", object{"slug": "live", "name": "Live"},
	).ID

	controltest.Expect[any](t, site.root, 200, put, draft+"/changes", change)
	controltest.Expect[any](t, site.root, 201, post, draft+"/publish", object{})

	_, err := site.Pool.Exec(t.Context(), "UPDATE asset_versions SET verification = 'declared', object_id = NULL")
	check(t, err)

	controltest.Refuse(t, site.root, "asset_unverified", post, site.prefix+"/releases", object{
		"applicationId": site.scope, "environmentId": environment,
	})

	tx, err := site.Pool.Begin(t.Context())
	check(t, err)

	defer func() { _ = tx.Rollback(t.Context()) }()

	if err := configuration.HoldAssets(t.Context(), tx, []uuid.UUID{version.AssetID}, []int{version.Version}); err == nil {
		t.Error("an unverified version was held")
	}
}

func TestDashboardMayConnectOnlyToOfferedStorage(t *testing.T) {
	access := (&assettest.Fake{}).Serve(t)
	policy := func(change func(*settings.Settings)) string {
		site := controltest.Start(t, change, func(configured *settings.Settings) { configured.Dashboard = "../../../web" })
		response, err := http.Get(site.URL)
		check(t, err)

		_ = response.Body.Close()

		return response.Header.Get("Content-Security-Policy")
	}

	if found := policy(assetsIn(access)); !strings.HasSuffix(found, "connect-src 'self' "+access.Endpoint) {
		t.Errorf("policy = %s", found)
	}

	if found := policy(nothing); !strings.HasSuffix(found, "connect-src 'self'") {
		t.Errorf("policy = %s", found)
	}
}
