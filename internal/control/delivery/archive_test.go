package delivery_test

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/delivery"
)

// front is an HTTPS address before a store, whose answers a test can lose after the store has acted.
type front struct {
	*receiver

	mutex sync.Mutex

	// severed loses the answer to a write and to everything after it.
	severed bool

	lost bool

	writes []http.Header
}

func before(t *testing.T, access asset.Access) *front {
	t.Helper()

	target, err := url.Parse(access.Endpoint)

	if err != nil {
		t.Fatal(err)
	}

	proxy := &httputil.ReverseProxy{Rewrite: func(request *httputil.ProxyRequest) {
		request.SetURL(target)

		// The signature covers the name that the client used.
		request.Out.Host = request.In.Host
	}}

	front := &front{receiver: &receiver{}}

	front.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		front.mutex.Lock()

		defer front.mutex.Unlock()

		if r.Method == http.MethodPut {
			front.writes = append(front.writes, r.Header.Clone())
			front.lost = front.lost || front.severed
		}

		if front.lost {
			proxy.ServeHTTP(httptest.NewRecorder(), r)

			panic(http.ErrAbortHandler)
		}

		proxy.ServeHTTP(w, r)
	}))

	t.Cleanup(front.Close)

	return front
}

func (front *front) sever(severed bool) {
	front.mutex.Lock()

	defer front.mutex.Unlock()

	front.severed, front.lost = severed, false
}

// bucket registers a destination that writes to the bucket below a prefix.
func (f *fixture) bucket(address string, access asset.Access, settings string) uuid.UUID {
	f.Helper()

	id := uuid.New()

	f.execute(
		`INSERT INTO audit_destinations (id, kind, name, url, storage) VALUES ($1, 's3', $2, $3,
			jsonb_build_object('bucket', $4::text, 'region', $5::text, 'accessKeyId', $6::text, 'prefix', 'trail',
				'pathStyle', true) || $7::jsonb)`,
		id, id.String(), address, access.Bucket, access.Region, access.Identifier, settings,
	)
	f.execute("INSERT INTO audit_positions (destination_id, chain) VALUES ($1, $2)", id, uuid.Nil)
	f.authorise(id, access.Secret)

	return id
}

// objects reads every object of the store, unpacked, by its key.
func objects(t *testing.T, access asset.Access) map[string][]byte {
	t.Helper()

	// The destination has its own prefix, so look at the whole bucket.
	access.Prefix = ""

	store := asset.NewRemote(access)
	found := map[string][]byte{}

	err := store.Walk(t.Context(), "", func(keys []string) error {
		for _, key := range keys {
			object, err := store.Open(t.Context(), key, 0)

			if err != nil {
				return err
			}

			reader, err := gzip.NewReader(object)

			if err != nil {
				return err
			}

			if found[key], err = io.ReadAll(reader); err != nil {
				return err
			}

			_ = object.Close()
		}

		return nil
	})

	if err != nil {
		t.Fatal(err)
	}

	return found
}

func keys(found map[string][]byte) []string {
	var names []string

	for name := range found {
		names = append(names, strings.TrimPrefix(name, "trail/"+uuid.Nil.String()+"/"))
	}

	slices.Sort(names)

	return names
}

func TestBucketKeepsEveryBatchOnce(t *testing.T) {
	f := prepare(t)
	access := assettest.Start(t, "")
	target := before(t, access)
	pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})

	f.bucket(target.URL, access, "{}")
	f.record(3)

	// The store takes the object, and its answer and every later one are lost. More records arrive meanwhile.
	target.sever(true)
	f.drain(pump, "https")

	if f.code() != "unreachable" || len(objects(t, access)) != 1 {
		t.Fatalf("got %q and %v", f.code(), keys(objects(t, access)))
	}

	f.record(2)
	target.sever(false)
	f.execute("UPDATE audit_positions SET next_at = now()")
	f.drain(pump, "https")

	found := objects(t, access)
	want := []string{
		"00000000000000000001-00000000000000000003.ndjson.gz", "00000000000000000004-00000000000000000005.ndjson.gz",
	}

	if f.code() != "" || !slices.Equal(keys(found), want) {
		t.Fatalf("got %q and %v", f.code(), keys(found))
	}

	first := "trail/" + uuid.Nil.String() + "/" + want[0]

	for index, line := range split(t, found[first]) {
		if line.Chain != "installation" || line.Sequence != int64(index+1) || line.Type != "record" {
			t.Errorf("line %d is %+v", index, line)
		}
	}

	// A repeat of a batch finds its own object and writes nothing.
	written := len(target.writes)

	f.execute("UPDATE audit_positions SET sequence = 0, pending = 3, next_at = now()")
	f.drain(pump, "https")

	if f.code() != "" || len(target.writes) != written {
		t.Errorf("a repeat ended with %q after %d writes", f.code(), len(target.writes)-written)
	}

	// Somebody replaced an object. It stays as it is, and delivery reports it.
	access.Prefix = ""

	store := asset.NewRemote(access)

	if err := store.Discard(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	if err := store.Save(t.Context(), first, []byte("forged")); err != nil {
		t.Fatal(err)
	}

	f.execute("UPDATE audit_positions SET sequence = 0, pending = 3, next_at = now()")
	f.drain(pump, "https")

	if f.code() != "object_conflict" || len(target.writes) != written ||
		f.count("SELECT sequence FROM audit_positions") != 0 {
		t.Errorf("a forged object ended with %q", f.code())
	}

	object, err := store.Open(t.Context(), first, 0)

	if err != nil {
		t.Fatal(err)
	}

	defer object.Close()

	if content, _ := io.ReadAll(object); string(content) != "forged" {
		t.Errorf("the object was replaced with %q", content)
	}

	if strings.Contains(f.logs.String(), access.Secret) {
		t.Error("the secret key is logged")
	}
}

func TestBucketAsksForLocksAndKeepsNetworkRules(t *testing.T) {
	f := prepare(t)
	fake := &assettest.Fake{}
	access := fake.Serve(t)
	target := before(t, access)

	id := f.bucket(target.URL, access, `{"lockDays": 30, "lockMode": "compliance"}`)

	f.record(1)
	f.drain(f.pump(delivery.Options{Roots: target.roots()}), "https")

	if f.code() != "address_forbidden" || len(fake.Keys()) != 0 {
		t.Fatalf("a private address ended with %q", f.code())
	}

	f.execute("UPDATE audit_positions SET next_at = now() WHERE destination_id = $1", id)
	f.drain(f.pump(delivery.Options{Networks: loopback, Roots: target.roots()}), "https")

	if f.code() != "" || len(fake.Keys()) != 1 {
		t.Fatalf("got %q and %v", f.code(), fake.Keys())
	}

	header := target.writes[0]

	if header.Get("X-Amz-Object-Lock-Mode") != "COMPLIANCE" || header.Get("X-Amz-Object-Lock-Retain-Until-Date") == "" ||
		header.Get("Content-Md5") == "" || header.Get("If-None-Match") != "*" {
		t.Errorf("the write had %v", header)
	}
}
