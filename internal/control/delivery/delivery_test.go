package delivery_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/secrets"
)

type object = map[string]any

const credential = "canary-credential-51c0"

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

type line struct {
	Type string

	Chain string

	Sequence int64

	Record json.RawMessage
}

// receiver is an HTTPS endpoint that keeps what it accepted.
type receiver struct {
	*httptest.Server

	mutex sync.Mutex

	// answer decides the status of a request. Nil accepts it.
	answer func(w http.ResponseWriter, r *http.Request) bool

	requests int

	lines []line

	headers http.Header
}

func listen(t *testing.T) *receiver {
	t.Helper()

	receiver := &receiver{}

	receiver.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, _ := io.ReadAll(r.Body)

		receiver.mutex.Lock()

		defer receiver.mutex.Unlock()

		receiver.requests++
		receiver.headers = r.Header
		r.Body = io.NopCloser(bytes.NewReader(content))

		if receiver.answer != nil && receiver.answer(w, r) {
			return
		}

		receiver.lines = append(receiver.lines, split(t, content)...)
	}))

	// Refused handshakes are part of some tests.
	receiver.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)

	t.Cleanup(receiver.Close)

	return receiver
}

func (receiver *receiver) respond(answer func(w http.ResponseWriter, r *http.Request) bool) {
	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	receiver.answer = answer
}

func (receiver *receiver) roots() *x509.CertPool {
	pool := x509.NewCertPool()

	pool.AddCert(receiver.Certificate())

	return pool
}

// sequences fails when a sequence is missing and returns how often each arrived.
func (receiver *receiver) sequences(t *testing.T, through int64) map[int64]int {
	t.Helper()

	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	seen := map[int64]int{}

	for _, line := range receiver.lines {
		seen[line.Sequence]++
	}

	for sequence := range through {
		if seen[sequence+1] == 0 {
			t.Fatalf("record %d of %d was never delivered", sequence+1, through)
		}
	}

	return seen
}

func split(t testing.TB, content []byte) []line {
	t.Helper()

	var lines []line

	for text := range bytes.Lines(content) {
		var decoded line

		if err := json.Unmarshal(text, &decoded); err != nil {
			t.Errorf("%q: %v", text, err)
		}

		lines = append(lines, decoded)
	}

	return lines
}

// journal is a log that several servers write.
type journal struct {
	mutex sync.Mutex

	content bytes.Buffer
}

func (journal *journal) Write(content []byte) (int, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.Write(content)
}

func (journal *journal) String() string {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.String()
}

type fixture struct {
	*testing.T

	pool *pgxpool.Pool

	vault *secrets.Vault

	sealer *audit.Sealer

	logs *journal

	logger *slog.Logger
}

func prepare(t *testing.T) *fixture {
	t.Helper()

	logs := &journal{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	pool := databasetest.Open(t)

	ring, err := keyring.New(pool, func() ([][]byte, error) {
		return [][]byte{make([]byte, 32)}, nil
	}, logger)

	if err != nil {
		t.Fatal(err)
	}

	vault := secrets.NewVault(ring)
	sealer := audit.NewSealer(pool, ring, logger)

	sealer.Protect(delivery.Guard)

	return &fixture{t, pool, vault, sealer, logs, logger}
}

func (f *fixture) pump(options delivery.Options) *delivery.Pump {
	return delivery.NewPump(f.pool, f.vault, options, f.logger)
}

// record writes and seals records of the installation.
func (f *fixture) record(total int) {
	f.Helper()

	err := database.Transact(f.Context(), f.pool, func(tx pgx.Tx) error {
		for index := range total {
			err := audit.Write(f.Context(), tx, audit.Record{
				Action: "thing.changed", Kind: "thing", Details: object{"index": index},
			})

			if err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		f.Fatal(err)
	}

	if err := f.sealer.Seal(f.Context()); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) execute(statement string, arguments ...any) {
	f.Helper()

	if _, err := f.pool.Exec(f.Context(), statement, arguments...); err != nil {
		f.Fatalf("%s: %v", statement, err)
	}
}

func (f *fixture) count(statement string, arguments ...any) int64 {
	f.Helper()

	var total int64

	if err := f.pool.QueryRow(f.Context(), statement, arguments...).Scan(&total); err != nil {
		f.Fatalf("%s: %v", statement, err)
	}

	return total
}

// register adds a destination without the checks of the API, which have their own test.
func (f *fixture) register(url string) uuid.UUID {
	f.Helper()

	id := uuid.New()

	f.execute("INSERT INTO audit_destinations (id, kind, name, url) VALUES ($1, 'https', $2, $3)", id, id.String(), url)
	f.execute("INSERT INTO audit_positions (destination_id, chain) VALUES ($1, $2)", id, uuid.Nil)

	return id
}

func (f *fixture) drain(pump *delivery.Pump, kind string) {
	f.Helper()

	if err := pump.Drain(f.Context(), kind); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) code() string {
	f.Helper()

	var code *string

	if err := f.pool.QueryRow(f.Context(), "SELECT code FROM audit_positions").Scan(&code); err != nil {
		f.Fatal(err)
	}

	if code == nil {
		return ""
	}

	return *code
}

func TestFailuresDelayRecordsButLoseNone(t *testing.T) {
	f := prepare(t)
	target := listen(t)
	pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})

	f.register(target.URL)
	f.record(1200)
	target.respond(func(w http.ResponseWriter, _ *http.Request) bool {
		// The body repeats a secret, which must not reach a log or a record.
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, credential)

		return true
	})

	for range 3 {
		f.drain(pump, "https")
		f.execute("UPDATE audit_positions SET next_at = now()")
	}

	if target.requests != 3 || f.code() != "rejected" ||
		f.count("SELECT count(*) FROM audit_positions WHERE failing_since IS NOT NULL AND status = 503") != 1 {
		t.Errorf("%d attempts ended with %q", target.requests, f.code())
	}

	if f.count("SELECT count(*) FROM audits WHERE action = 'destination.failed'") != 1 {
		t.Error("the failure is not recorded once")
	}

	// Writers and the sealer do not wait for the endpoint.
	f.record(5)
	target.respond(nil)
	f.drain(pump, "https")

	if f.code() != "" || f.count("SELECT count(*) FROM audits WHERE action = 'destination.recovered'") != 1 {
		t.Error("the recovery is not visible")
	}

	f.record(1)
	f.drain(pump, "https")

	head := f.count("SELECT max(sequence) FROM audit_seals")

	for sequence, times := range target.sequences(t, head) {
		if times != 1 {
			t.Errorf("record %d arrived %d times", sequence, times)
		}
	}

	if strings.Contains(f.logs.String(), credential) {
		t.Error("the answer of the endpoint was logged")
	}
}

// The endpoint accepts a batch and the server dies before it stores that. The batch must arrive again.
func TestUnconfirmedBatchesAreRepeated(t *testing.T) {
	f := prepare(t)
	target := listen(t)
	pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})

	f.register(target.URL)
	f.record(10)

	stopping, stop := context.WithCancel(t.Context())

	target.respond(func(http.ResponseWriter, *http.Request) bool {
		stop()

		return false
	})

	_ = pump.Drain(stopping, "https")

	target.respond(nil)

	if f.count("SELECT sequence FROM audit_positions") != 0 {
		t.Fatal("the position moved without a stored confirmation")
	}

	// Until the lease ends no other server takes over.
	f.drain(pump, "https")

	if target.requests != 1 {
		t.Fatal("a leased batch was sent by another server")
	}

	f.execute("UPDATE audit_positions SET leased_until = now() - interval '1 second'")
	f.drain(pump, "https")

	if seen := target.sequences(t, 10); seen[1] != 2 || f.count("SELECT sequence FROM audit_positions") != 10 {
		t.Errorf("record 1 arrived %d times", seen[1])
	}
}

func TestReplicasDeliverEachBatchOnce(t *testing.T) {
	f := prepare(t)
	target := listen(t)

	f.register(target.URL)
	f.record(3000)

	var group sync.WaitGroup

	for range 6 {
		pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})

		group.Go(func() {
			if err := pump.Drain(t.Context(), "https"); err != nil {
				t.Error(err)
			}
		})
	}

	group.Wait()
	f.drain(f.pump(delivery.Options{Networks: loopback, Roots: target.roots()}), "https")

	for sequence, times := range target.sequences(t, 3000) {
		if times != 1 {
			t.Fatalf("record %d arrived %d times", sequence, times)
		}
	}
}

func TestUnsafeEndpointsAreRefused(t *testing.T) {
	target := listen(t)
	plain := httptest.NewServer(http.NotFoundHandler())

	t.Cleanup(plain.Close)

	for name, test := range map[string]struct {
		url string

		options delivery.Options

		answer func(http.ResponseWriter, *http.Request) bool

		code string
	}{
		"private address": {target.URL, delivery.Options{Roots: target.roots()}, nil, "address_forbidden"},
		// The name passes every check of the URL and only resolves to a private address.
		"name of a private address": {
			strings.Replace(target.URL, "127.0.0.1", "localhost", 1), delivery.Options{Roots: target.roots()}, nil,
			"address_forbidden",
		},
		"unknown certificate": {target.URL, delivery.Options{Networks: loopback}, nil, "tls_failed"},
		"no TLS": {
			strings.Replace(plain.URL, "http:", "https:", 1), delivery.Options{Networks: loopback}, nil, "tls_failed",
		},
		"nobody listens": {
			"https://127.0.0.1:1", delivery.Options{Networks: loopback}, nil, "unreachable",
		},
		"redirect": {
			target.URL, delivery.Options{Networks: loopback, Roots: target.roots()},
			func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/elsewhere" {
					t.Error("the redirect was followed")
				}

				http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)

				return true
			}, "redirected",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := prepare(t)

			target.respond(test.answer)
			f.register(test.url)
			f.record(1)
			f.drain(f.pump(test.options), "https")

			if code := f.code(); code != test.code || f.count("SELECT sequence FROM audit_positions") != 0 {
				t.Errorf("got %q, want %q", code, test.code)
			}
		})
	}
}

func TestStreamHoldsEveryLogAndSurvivesACrash(t *testing.T) {
	f := prepare(t)
	path := filepath.Join(t.TempDir(), "audit.ndjson")
	pump := f.pump(delivery.Options{Stream: path})

	f.record(700)

	if err := pump.Announce(t.Context()); err != nil {
		t.Fatal(err)
	}

	f.drain(pump, "stream")

	// A crash leaves part of a line, and the position was not stored.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)

	if err != nil {
		t.Fatal(err)
	}

	_, err = file.WriteString(`{"type":"record","cha`)

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	if err != nil {
		t.Fatal(err)
	}

	f.record(3)
	f.drain(pump, "stream")

	content, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	torn := 0
	seen := map[int64]bool{}

	for text := range bytes.Lines(content) {
		var decoded line

		if json.Unmarshal(text, &decoded) != nil {
			torn++

			continue
		}

		seen[decoded.Sequence] = true
	}

	if torn != 1 || len(seen) != 703 {
		t.Errorf("%d lines are torn and %d records arrived", torn, len(seen))
	}

	// Pruning waits for a stream that a server still writes, and not for one that was given up.
	f.record(1)

	if through, err := delivery.Guard(t.Context(), f.pool, uuid.Nil); err != nil || through != 703 {
		t.Errorf("the guard is at %d: %v", through, err)
	}

	f.execute("UPDATE audit_destinations SET seen_at = now() - interval '2 days'")

	if through, err := delivery.Guard(t.Context(), f.pool, uuid.Nil); err != nil || through != math.MaxInt64 {
		t.Errorf("the guard is at %d: %v", through, err)
	}

	broken := f.pump(delivery.Options{Stream: filepath.Join(t.TempDir(), "missing", "audit.ndjson")})

	f.drain(broken, "stream")

	if f.code() != "write_failed" {
		t.Errorf("a stream that cannot be written gave %q", f.code())
	}
}

func TestUndeliveredRecordsAreNotPruned(t *testing.T) {
	f := prepare(t)
	target := listen(t)
	pump := f.pump(delivery.Options{Networks: loopback, Roots: target.roots()})
	id := f.register(target.URL)

	f.record(4)
	f.drain(pump, "https")
	f.execute("UPDATE audit_positions SET sequence = 2")

	through, err := delivery.Guard(t.Context(), f.pool, uuid.Nil)

	if err != nil || through != 2 {
		t.Errorf("the guard is at %d: %v", through, err)
	}

	// Someone who disables a destination decides not to wait for it.
	f.execute("UPDATE audit_destinations SET enabled = false WHERE id = $1", id)

	if through, err := delivery.Guard(t.Context(), f.pool, uuid.Nil); err != nil || through != math.MaxInt64 {
		t.Errorf("the guard is at %d: %v", through, err)
	}
}
