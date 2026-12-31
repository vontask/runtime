package configuration

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

// batchLimit bounds the file bytes held while resolving many targets. One target may exceed it alone.
const batchLimit = 64 << 20

// layerKey identifies the entries of one scope. A nil environment means the general layer.
type layerKey struct {
	scope uuid.UUID

	environment uuid.UUID
}

// slotKey is what a draft's change conflicts on. Files, assets, patches, and exclusions share a family.
type slotKey struct {
	layer layerKey

	family string

	path string
}

type scope struct {
	kind generated.ScopeKind

	slug string

	lineage []uuid.UUID
}

// target is one application in one environment. A partial target is a scope without applications or a workspace without
// environments. Only overrides of mandatory entries are meaningful there, because lower layers are missing.
type target struct {
	scope uuid.UUID

	environment uuid.UUID

	partial bool
}

// snapshot holds every entry that can reach the scopes in its tree, read with a fixed number of queries however many
// entries and applications there are. File bytes are read later, in batches.
type snapshot struct {
	workspace uuid.UUID

	revision int64

	tree map[uuid.UUID]scope

	published map[layerKey][]record

	// drafted replaces published where a draft applies. It shares every layer the draft leaves alone.
	drafted map[layerKey][]record

	origins map[string]record

	// templates holds the pinned template versions. It is nil until the first resolution needs them.
	templates map[template.Reference]template.Definition
}

// resolution is what one target resolves to.
type resolution struct {
	result resolve.Result

	violations []resolve.Violation
}

// loadTree reads the seeds, everything beneath them, and their ancestors.
func loadTree(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	seeds []uuid.UUID,
) (map[uuid.UUID]scope, error) {
	const statement = `
		SELECT id, kind, slug, lineage FROM scopes
		WHERE workspace_id = $1 AND (lineage && $2 OR id IN (
			SELECT unnest(seed.lineage) FROM scopes seed WHERE seed.workspace_id = $1 AND seed.id = ANY ($2)
		))`

	rows, err := source.Query(ctx, statement, workspace, seeds)

	if err != nil {
		return nil, fmt.Errorf("read scope tree: %w", err)
	}

	var id uuid.UUID
	var item scope

	tree := map[uuid.UUID]scope{}

	_, err = pgx.ForEachRow(rows, []any{&id, &item.kind, &item.slug, &item.lineage}, func() error {
		item.lineage = slices.Clone(item.lineage)
		tree[id] = item

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read scope tree: %w", err)
	}

	return tree, nil
}

func loadSnapshot(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	revision int64,
	tree map[uuid.UUID]scope,
	environments []uuid.UUID,
) (*snapshot, error) {
	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(2) + `
		WHERE e.workspace_id = $1 AND e.scope_id = ANY ($3)
			AND (e.environment_id IS NULL OR e.environment_id = ANY ($4)) AND NOT x.deleted`

	scopes := slices.Collect(maps.Keys(tree))
	records, err := queryRecords(ctx, source, statement, workspace, revision, scopes, environments)

	if err != nil {
		return nil, err
	}

	loaded := &snapshot{
		workspace: workspace,
		revision:  revision,
		tree:      tree,
		published: map[layerKey][]record{},
		origins:   make(map[string]record, len(records)),
	}

	for _, found := range records {
		key := found.layerKey()

		loaded.published[key] = append(loaded.published[key], found)
		loaded.origins[found.sourceID()] = found
	}

	loaded.drafted = loaded.published

	return loaded, nil
}

// applyDraft overlays changes without altering the published layers.
func (snapshot *snapshot) applyDraft(changes []record) {
	replaced := map[layerKey]map[slotKey]record{}

	for _, change := range changes {
		key := change.layerKey()

		if replaced[key] == nil {
			replaced[key] = map[slotKey]record{}
		}

		replaced[key][change.slotKey()] = change
		snapshot.origins[change.sourceID()] = change
	}

	snapshot.drafted = maps.Clone(snapshot.published)

	for key, slots := range replaced {
		layer := []record{}

		for _, found := range snapshot.published[key] {
			if _, ok := slots[found.slotKey()]; !ok {
				layer = append(layer, found)
			}
		}

		for _, change := range slots {
			if !change.deleted {
				layer = append(layer, change)
			}
		}

		snapshot.drafted[key] = layer
	}
}

// findPublished returns the live entry that a change replaces.
func (snapshot *snapshot) findPublished(change record) (record, bool) {
	slot := change.slotKey()

	for _, found := range snapshot.published[slot.layer] {
		if found.slotKey() == slot {
			return found, true
		}
	}

	return record{}, false
}

// scopePath returns the readable path that the API shows, which is empty for the root.
func (snapshot *snapshot) scopePath(id uuid.UUID) string {
	lineage := snapshot.tree[id].lineage

	if len(lineage) == 0 {
		return ""
	}

	slugs := make([]string, 0, len(lineage))

	for _, ancestor := range lineage[1:] {
		slugs = append(slugs, snapshot.tree[ancestor].slug)
	}

	return strings.Join(slugs, "/")
}

// layerKeys lists a target's layers from least to most specific.
func (snapshot *snapshot) layerKeys(target target) []layerKey {
	lineage := snapshot.tree[target.scope].lineage
	keys := make([]layerKey, 0, 2*len(lineage))

	for _, ancestor := range lineage {
		keys = append(keys, layerKey{scope: ancestor})

		if target.environment != uuid.Nil {
			keys = append(keys, layerKey{scope: ancestor, environment: target.environment})
		}
	}

	return keys
}

// resolveTargets resolves each target with and without the draft. Visit runs concurrently and receives each index
// once. A caller with many targets must not keep a resolution, which would keep its content in memory.
func (snapshot *snapshot) resolveTargets(
	ctx context.Context,
	source database.Source,
	targets []target,
	visit func(index int, before resolution, after resolution),
) error {
	if err := snapshot.loadTemplates(ctx, source); err != nil {
		return err
	}

	content := map[string][]byte{}

	for start := 0; start < len(targets); {
		wanted, end := snapshot.selectBatch(targets, start)

		if err := loadContent(ctx, source, snapshot.workspace, wanted, content); err != nil {
			return err
		}

		published := snapshot.buildLayers(snapshot.published, targets[start:end], content)
		drafted := snapshot.buildLayers(snapshot.drafted, targets[start:end], content)

		var workers sync.WaitGroup

		slots := make(chan struct{}, runtime.GOMAXPROCS(0))

		for index := start; index < end && ctx.Err() == nil; index++ {
			slots <- struct{}{}

			workers.Go(func() {
				defer func() {
					<-slots
				}()

				before := snapshot.resolveTarget(targets[index], published)
				after := snapshot.resolveTarget(targets[index], drafted)

				visit(index, before, after)
			})
		}

		workers.Wait()

		if err := ctx.Err(); err != nil {
			return err
		}

		start = end
	}

	return nil
}

// selectBatch returns the file digests that a run of targets needs, stopping before they exceed the limit.
func (snapshot *snapshot) selectBatch(targets []target, start int) (map[string]bool, int) {
	var total int64

	wanted := map[string]bool{}
	counted := map[layerKey]bool{}

	for index := start; index < len(targets); index++ {
		added := map[string]int64{}
		fresh := []layerKey{}

		for _, key := range snapshot.layerKeys(targets[index]) {
			if counted[key] {
				continue
			}

			fresh = append(fresh, key)

			for _, layers := range []map[layerKey][]record{snapshot.published, snapshot.drafted} {
				for _, found := range layers[key] {
					if found.digest != nil && !wanted[*found.digest] {
						added[*found.digest] = *found.size
					}
				}
			}
		}

		for _, size := range added {
			total += size
		}

		if index > start && total > batchLimit {
			return wanted, index
		}

		for digest := range added {
			wanted[digest] = true
		}

		for _, key := range fresh {
			counted[key] = true
		}
	}

	return wanted, len(targets)
}

// loadContent makes content hold exactly the wanted blobs, keeping those an earlier batch already read.
func loadContent(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	wanted map[string]bool,
	content map[string][]byte,
) error {
	const statement = "SELECT digest, content FROM blobs WHERE workspace_id = $1 AND digest = ANY ($2)"

	maps.DeleteFunc(content, func(digest string, _ []byte) bool {
		return !wanted[digest]
	})

	missing := []string{}

	for digest := range wanted {
		if _, ok := content[digest]; !ok {
			missing = append(missing, digest)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	rows, err := source.Query(ctx, statement, workspace, missing)

	if err != nil {
		return fmt.Errorf("read file contents: %w", err)
	}

	var digest string
	var file []byte

	_, err = pgx.ForEachRow(rows, []any{&digest, &file}, func() error {
		content[digest] = file

		return nil
	})

	if err != nil {
		return fmt.Errorf("read file contents: %w", err)
	}

	if len(content) != len(wanted) {
		return fmt.Errorf("%d referenced files have no stored content", len(wanted)-len(content))
	}

	return nil
}

// buildLayers converts each layer once, so targets that inherit it share the result.
func (snapshot *snapshot) buildLayers(
	layers map[layerKey][]record,
	targets []target,
	content map[string][]byte,
) map[layerKey]resolve.Layer {
	built := map[layerKey]resolve.Layer{}

	for _, target := range targets {
		for _, key := range snapshot.layerKeys(target) {
			if _, ok := built[key]; ok || len(layers[key]) == 0 {
				continue
			}

			layer := resolve.Layer{
				ScopeID:     key.scope.String(),
				ScopePath:   snapshot.scopePath(key.scope),
				Environment: key.environment != uuid.Nil,
				Entries:     make([]resolve.Entry, 0, len(layers[key])),
			}

			for _, found := range layers[key] {
				layer.Entries = append(layer.Entries, found.resolverEntry(content))
			}

			built[key] = layer
		}
	}

	return built
}

func (snapshot *snapshot) resolveTarget(target target, layers map[layerKey]resolve.Layer) resolution {
	input := resolve.Input{
		Chain: renderIDs(snapshot.tree[target.scope].lineage), Templates: snapshot.templates,
	}

	for _, key := range snapshot.layerKeys(target) {
		if layer, ok := layers[key]; ok {
			input.Layers = append(input.Layers, layer)
		}
	}

	result, violations := resolve.Resolve(input)

	if target.partial {
		violations = slices.DeleteFunc(violations, func(violation resolve.Violation) bool {
			return violation.Code != resolve.CodeMandatory
		})
	}

	return resolution{result: result, violations: violations}
}

func (record record) layerKey() layerKey {
	key := layerKey{scope: record.scope}

	if record.environment != nil {
		key.environment = *record.environment
	}

	return key
}

func (record record) slotKey() slotKey {
	return slotKey{layer: record.layerKey(), family: record.keyFamily(), path: record.path}
}

// sourceID identifies the version to the resolver. Draft and published versions of one entry differ.
func (record record) sourceID() string {
	if record.change != nil {
		return record.change.String()
	}

	return record.entry.String()
}

func (record record) resolverEntry(content map[string][]byte) resolve.Entry {
	entry := resolve.Entry{
		ID:         record.sourceID(),
		Kind:       resolve.Kind(record.kind),
		Path:       record.path,
		Executable: record.executable,
		Template:   record.template,
		Literal:    record.literal,
		Include:    renderIDs(record.include),
		Exclude:    renderIDs(record.exclude),
		Mandatory:  record.mandatory,
	}

	if record.revision != nil {
		entry.Revision = *record.revision
	}

	switch record.kind {
	case generated.EntryKindFile:
		// The digest is left out because PostgreSQL returned these bytes for it, and hashing them for every target
		// that inherits the file would dominate the time a large preview takes.
		entry.Content = content[*record.digest]
	case generated.EntryKindPatch:
		entry.Content = record.patch
	case generated.EntryKindWorkload:
		entry.Content = record.workload
	case generated.EntryKindVariable:
		entry.Secret = record.exactSecret()
	case generated.EntryKindAsset:
		asset := record.asset

		entry.Asset = &resolve.Asset{
			ID: asset.id.String(), Version: *asset.version, Digest: *asset.digest, Size: *asset.size,
		}
	}

	return entry
}

// exactSecret pins the newest version when the entry names none.
func (record record) exactSecret() *release.Secret {
	if record.secret == nil {
		return nil
	}

	exact := &release.Secret{ID: record.secret.String()}

	if record.latest != nil {
		exact.Version = *record.latest
	}

	if record.version != nil {
		exact.Version = *record.version
	}

	return exact
}

func renderIDs(ids []uuid.UUID) []string {
	rendered := make([]string, len(ids))

	for index, id := range ids {
		rendered[index] = id.String()
	}

	return rendered
}
