package storage_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/storage"
)

type remotes = map[asset.Purpose]asset.Access

func check(t testing.TB, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func openDepot(t *testing.T, pool *pgxpool.Pool, configured settings.Storage) *storage.Depot {
	t.Helper()

	depot, err := storage.New(pool, storage.Options{Storage: configured}, slog.New(slog.DiscardHandler))
	check(t, err)

	return depot
}

func assign(profile string, purposes ...asset.Purpose) map[asset.Purpose]string {
	assigned := map[asset.Purpose]string{}

	for _, purpose := range purposes {
		assigned[purpose] = profile
	}

	return assigned
}

func expectCode(t *testing.T, err error, code string) {
	t.Helper()

	var known *fault.Error

	if !errors.As(err, &known) || known.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func store(t *testing.T, place storage.Place, content string) string {
	t.Helper()

	key := place.Key(uuid.New(), "object")
	session, err := place.Begin(t.Context(), key)
	check(t, err)
	tag, err := place.Write(t.Context(), asset.Part{Key: key, Session: session, Number: 1}, []byte(content))
	check(t, err)
	check(t, place.Finish(t.Context(), asset.Whole{
		Key: key, Session: session, Tags: []string{tag}, Size: int64(len(content)),
	}))

	return key
}

func TestPurposesShareProfileWithoutReachingEachOther(t *testing.T) {
	pool := databasetest.Open(t)
	garage := assettest.StartGarage(t)

	garage.Bucket(t, "shared")

	access := remotes{
		asset.PurposeAssets:    garage.Key(t, "shared", "read", "write"),
		asset.PurposeTransfers: garage.Key(t, "shared", "read", "write"),
	}
	depot := openDepot(t, pool, settings.Storage{
		Profiles: map[string]settings.Profile{"shared": {Remotes: access}},
		Purposes: assign("shared", asset.PurposeAssets, asset.PurposeTransfers),
	})
	ctx := t.Context()
	assets, err := depot.Shelf(asset.PurposeAssets).Assign(ctx)
	check(t, err)
	transfers, err := depot.Shelf(asset.PurposeTransfers).Assign(ctx)
	check(t, err)

	key := store(t, assets, "content")

	if !strings.HasPrefix(key, "assets/") || !strings.HasPrefix(transfers.Key(uuid.New(), "x"), "transfers/") {
		t.Fatalf("key = %s", key)
	}

	for name, attempt := range map[string]func() error{
		"open":    func() error { _, err := transfers.Open(ctx, key, 0); return err },
		"measure": func() error { _, err := transfers.Measure(ctx, key); return err },
		"locate":  func() error { _, err := transfers.Locate(ctx, key, ""); return err },
		"begin":   func() error { _, err := transfers.Begin(ctx, key); return err },
		"write":   func() error { _, err := transfers.Write(ctx, asset.Part{Key: key, Number: 1}, nil); return err },
		"finish":  func() error { return transfers.Finish(ctx, asset.Whole{Key: key}) },
		"discard": func() error { return transfers.Discard(ctx, key) },
		"climb":   func() error { return transfers.Discard(ctx, "transfers/../"+key) },
		"marker":  func() error { return assets.Discard(ctx, "assets/installation") },
	} {
		if err := attempt(); err == nil {
			t.Errorf("%s reached what does not belong to the purpose", name)
		}
	}

	if size, err := assets.Measure(ctx, key); err != nil || size != 7 {
		t.Fatalf("the object of assets is gone: %d, %v", size, err)
	}

	address, err := assets.Locate(ctx, key, "")
	check(t, err)

	if !strings.Contains(address, access[asset.PurposeAssets].Identifier) {
		t.Error("the address was not signed with the credentials of assets")
	}

	_, err = depot.Shelf(asset.PurposeBackups).Find(ctx, "shared")
	expectCode(t, err, "storage_missing")
	_, err = depot.Shelf(asset.PurposeBackups).Assign(ctx)
	expectCode(t, err, "storage_missing")
}

func TestPurposesInSeparateBuckets(t *testing.T) {
	pool := databasetest.Open(t)
	garage := assettest.StartGarage(t)
	configured := settings.Storage{
		Profiles: map[string]settings.Profile{},
		Purposes: map[asset.Purpose]string{asset.PurposeAssets: "versioned", asset.PurposeBackups: "archive"},
	}

	garage.Bucket(t, "one")
	garage.Bucket(t, "two")
	garage.Bucket(t, "panel")

	configured.Profiles["versioned"] = settings.Profile{Remotes: remotes{
		asset.PurposeAssets: garage.Key(t, "one", "read", "write"),
	}}
	configured.Profiles["archive"] = settings.Profile{Remotes: remotes{
		asset.PurposeBackups: garage.Key(t, "two", "read", "write"),
	}}
	configured.Profiles["panel"] = settings.Profile{Remotes: remotes{
		asset.PurposeImports: garage.Key(t, "panel", "read"),
	}}

	check(t, asset.NewRemote(garage.Key(t, "panel", "read", "write")).Save(t.Context(), "old/backup.tar", []byte("old")))

	depot := openDepot(t, pool, configured)
	ctx := t.Context()

	for _, purpose := range []asset.Purpose{asset.PurposeAssets, asset.PurposeBackups} {
		place, err := depot.Shelf(purpose).Assign(ctx)
		check(t, err)

		if key := store(t, place, "content"); place.Profile != configured.Purposes[purpose] {
			t.Errorf("%s went to %s in %s", purpose, key, place.Profile)
		}
	}

	_, err := depot.Shelf(asset.PurposeAssets).Find(ctx, "archive")
	expectCode(t, err, "asset_storage_missing")
	_, err = depot.Shelf(asset.PurposeAssets).Find(ctx, "panel")
	expectCode(t, err, "asset_storage_missing")

	panel, err := depot.Shelf(asset.PurposeImports).Find(ctx, "panel")
	check(t, err)
	body, err := panel.Open(ctx, "old/backup.tar", 0)
	check(t, err)

	content, err := io.ReadAll(body)
	_ = body.Close()

	if err != nil || string(content) != "old" {
		t.Fatalf("content = %q, %v", content, err)
	}

	if panel.Discard(ctx, "old/backup.tar") == nil {
		t.Error("an import deleted what it reads")
	}

	checks, err := depot.Check(ctx, "")
	check(t, err)

	if len(checks) != 3 {
		t.Fatalf("checks = %+v", checks)
	}

	for _, result := range checks {
		if !result.Report.Passed() {
			t.Errorf("%s for %s failed: %+v", result.Profile, result.Purpose, result.Report.Steps)
		}

		if result.Purpose == asset.PurposeImports && len(result.Report.Steps) != 3 {
			t.Errorf("imports were tested with %+v", result.Report.Steps)
		}
	}
}

func TestForeignPrefixIsRefused(t *testing.T) {
	pool := databasetest.Open(t)
	fake := &assettest.Fake{}
	access := fake.Serve(t)

	check(t, asset.NewRemote(access).Save(t.Context(), "assets/installation", []byte(uuid.NewString())))

	depot := openDepot(t, pool, settings.Storage{
		Profiles: map[string]settings.Profile{"files": {Remotes: remotes{asset.PurposeAssets: access}}},
		Purposes: assign("files", asset.PurposeAssets),
	})
	_, err := depot.Shelf(asset.PurposeAssets).Assign(t.Context())
	expectCode(t, err, "storage_foreign")

	checks, err := depot.Check(t.Context(), "files")
	check(t, err)

	if steps := checks[0].Report.Steps; len(steps) != 1 || steps[0].Code != "storage_foreign" {
		t.Errorf("steps = %+v", steps)
	}

	if keys := fake.Keys(); len(keys) != 1 {
		t.Errorf("something was written below the foreign prefix: %v", keys)
	}
}

func TestDirectUploadsNeedStoreThatVerifies(t *testing.T) {
	for name, test := range map[string]struct {
		careless bool
		allowed  bool
		direct   bool
	}{
		"verifying":    {allowed: true, direct: true},
		"careless":     {allowed: true, careless: true},
		"switched off": {},
	} {
		t.Run(name, func(t *testing.T) {
			access := (&assettest.Fake{Careless: test.careless}).Serve(t)
			depot := openDepot(t, databasetest.Open(t), settings.Storage{
				Profiles: map[string]settings.Profile{
					"files": {Remotes: remotes{asset.PurposeAssets: access}, Direct: test.allowed},
				},
				Purposes: assign("files", asset.PurposeAssets),
			})
			shelf := depot.Shelf(asset.PurposeAssets)
			place, err := shelf.Assign(t.Context())
			check(t, err)

			if place.Direct {
				t.Error("direct uploads were offered before the first test")
			}

			checks, err := depot.Check(t.Context(), "")
			check(t, err)

			place, err = shelf.Assign(t.Context())
			check(t, err)

			if place.Direct != test.direct || checks[0].Direct != test.direct || !checks[0].Report.Passed() {
				t.Errorf("direct = %v, checks = %+v", place.Direct, checks[0])
			}
		})
	}
}

func TestLocalInstallationIsComplete(t *testing.T) {
	directory := t.TempDir()
	depot := openDepot(t, databasetest.Open(t), settings.Storage{
		Profiles: map[string]settings.Profile{"disk": {Directory: directory}},
		Purposes: assign("disk", asset.PurposeAssets, asset.PurposeTransfers, asset.PurposeBackups),
	})

	for _, purpose := range []asset.Purpose{asset.PurposeAssets, asset.PurposeTransfers, asset.PurposeBackups} {
		place, err := depot.Shelf(purpose).Assign(t.Context())
		check(t, err)

		key := store(t, place, "content")

		if _, err := os.Stat(filepath.Join(directory, "objects", filepath.FromSlash(key))); err != nil {
			t.Error(err)
		}
	}

	checks, err := depot.Check(t.Context(), "")
	check(t, err)

	for _, result := range checks {
		if !result.Report.Passed() || result.Direct || result.Bucket {
			t.Errorf("check = %+v", result)
		}
	}

	if len(checks) != 3 {
		t.Errorf("checks = %d", len(checks))
	}
}

func TestChangedSecretIsUsedWithoutRestart(t *testing.T) {
	garage := assettest.StartGarage(t)

	garage.Bucket(t, "files")

	access := garage.Key(t, "files", "read", "write")
	right := access.Secret

	access.File = filepath.Join(t.TempDir(), "secret")
	access.Secret = strings.Repeat("0", len(right))

	check(t, os.WriteFile(access.File, []byte(access.Secret), 0o600))

	depot := openDepot(t, databasetest.Open(t), settings.Storage{
		Profiles: map[string]settings.Profile{"files": {Remotes: remotes{asset.PurposeAssets: access}}},
		Purposes: assign("files", asset.PurposeAssets),
	})
	shelf := depot.Shelf(asset.PurposeAssets)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})

	go func() {
		depot.Run(ctx)
		close(ended)
	}()

	defer func() {
		cancel()
		<-ended
	}()

	_, err := shelf.Assign(ctx)
	expectCode(t, err, "storage_unavailable")
	check(t, os.WriteFile(access.File, []byte(right), 0o600))

	for start := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		if _, err = shelf.Assign(ctx); err == nil {
			break
		}

		if time.Since(start) > 10*time.Second {
			t.Fatalf("the new secret is not in use after 10 seconds: %v", err)
		}
	}
}

func TestMigrationKeepsExistingObjects(t *testing.T) {
	const before, after = 131, 140

	pool := databasetest.Open(t)
	connection := stdlib.OpenDBFromPool(pool)

	t.Cleanup(func() { _ = connection.Close() })

	provider, err := goose.NewProvider(goose.DialectPostgres, connection, os.DirFS("../database/migrations"))
	check(t, err)
	_, err = provider.DownTo(t.Context(), before)
	check(t, err)
	pool.Reset()

	run := func(statement string, arguments ...any) {
		t.Helper()

		_, err := pool.Exec(t.Context(), statement, arguments...)
		check(t, err)
	}

	digest := "ab" + strings.Repeat("c", 62)
	space, root, id := uuid.New(), uuid.New(), uuid.New()

	run(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, 'main', 'Main', $2))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($2, $1, 'root', '', 'Main', ARRAY[$2::uuid])`,
		space, root)
	run("INSERT INTO asset_objects (id, workspace_id, digest, size) VALUES ($1, $2, $3, 1)", id, space, digest)
	run(`INSERT INTO asset_uploads (id, workspace_id, scope_id, name, digest, size, part_size, author_kind, author_id,
			author_name, expires_at)
		VALUES ($1, $2, $3, 'x', $4, 1, 1, 'user', $1, 'x', now())`, id, space, root, digest)

	_, err = provider.UpTo(t.Context(), after)
	check(t, err)
	pool.Reset()

	expected := strings.Join([]string{space.String(), "ab", digest, id.String()}, "/")

	for _, table := range []string{"asset_objects", "asset_uploads"} {
		var profile, key string

		check(t, pool.QueryRow(t.Context(), "SELECT profile, key FROM "+table).Scan(&profile, &key))

		if profile != "assets" || key != expected {
			t.Errorf("%s: %s in %s", table, key, profile)
		}
	}
}
