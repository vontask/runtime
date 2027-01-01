package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
)

const customThemeID = "local/custom-theme"

func mapOrEmpty(value map[string]string) map[string]string {
	if value == nil {
		return map[string]string{}
	}

	return value
}

func (handler *Handler) loadTheme(
	ctx context.Context, source database.Source, versionID uuid.UUID, activeID *uuid.UUID,
) (generated.ExtensionTheme, error) {
	const query = `
		SELECT v.id, v.package_id, v.version, v.digest, v.manifest, t.tokens_light, t.tokens_dark, t.css,
			t.source_css, t.asset_count, v.created_at
		FROM extension_package_versions v
		JOIN extension_packages p ON p.id = v.package_id
		JOIN extension_theme_versions t ON t.version_id = v.id
		WHERE v.id = $1 AND v.state = 'installed' AND p.kind = 'theme'`

	var id uuid.UUID
	var packageID string
	var version string
	var digest string
	var manifestData []byte
	var lightData []byte
	var darkData []byte
	var css *string
	var sourceCSS *string
	var assetCount int
	var createdAt time.Time

	err := source.QueryRow(ctx, query, versionID).Scan(
		&id, &packageID, &version, &digest, &manifestData, &lightData, &darkData, &css, &sourceCSS, &assetCount,
		&createdAt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.ExtensionTheme{}, fault.Missing("theme")
	}

	if err != nil {
		return generated.ExtensionTheme{}, fmt.Errorf("read theme: %w", err)
	}

	var manifest extension.Manifest
	var light map[string]string
	var dark map[string]string

	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return generated.ExtensionTheme{}, fmt.Errorf("decode theme manifest: %w", err)
	}

	if err := json.Unmarshal(lightData, &light); err != nil {
		return generated.ExtensionTheme{}, fmt.Errorf("decode light tokens: %w", err)
	}

	if err := json.Unmarshal(darkData, &dark); err != nil {
		return generated.ExtensionTheme{}, fmt.Errorf("decode dark tokens: %w", err)
	}

	active := activeID != nil && *activeID == id
	theme := generated.ExtensionTheme{
		VersionID: id, PackageID: packageID, Version: version, Digest: digest, Name: manifest.Name,
		Description: manifest.Description, Publisher: manifest.Publisher.Name, Light: mapOrEmpty(light),
		Dark: mapOrEmpty(dark), CSS: css, SourceCSS: sourceCSS, AssetCount: assetCount, Active: active,
		Custom: packageID == customThemeID, CreatedAt: createdAt,
	}

	if manifest.Theme != nil && manifest.Theme.Preview != "" {
		preview := "/extensions/" + digest + "/" + manifest.Theme.Preview
		theme.PreviewURL = &preview
	}

	if manifest.Theme != nil && manifest.Theme.CSS != "" {
		cssURL := "/extensions/" + digest + "/" + manifest.Theme.CSS
		theme.CSSURL = &cssURL
	}

	return theme, nil
}

// ListExtensionThemes lists installed theme versions newest first.
func (handler *Handler) ListExtensionThemes(
	w http.ResponseWriter, r *http.Request, params generated.ListExtensionThemesParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	after, err := httpapi.Position[struct {
		CreatedAt time.Time `json:"at"`
		ID        uuid.UUID `json:"id"`
	}](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var afterAt *time.Time
	var afterID *uuid.UUID

	if after != nil {
		afterAt = &after.CreatedAt
		afterID = &after.ID
	}

	const query = `
		SELECT v.id, v.created_at
		FROM extension_package_versions v
		JOIN extension_packages p ON p.id = v.package_id
		JOIN extension_theme_versions t ON t.version_id = v.id
		WHERE v.state = 'installed' AND p.kind = 'theme'
			AND ($1::timestamptz IS NULL OR (v.created_at, v.id) < ($1::timestamptz, $2::uuid))
		ORDER BY v.created_at DESC, v.id DESC LIMIT $3`

	rows, err := handler.pool.Query(ctx, query, afterAt, afterID, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	type themeHead struct {
		CreatedAt time.Time `json:"at"`
		ID        uuid.UUID `json:"id"`
	}

	heads := make([]themeHead, 0, limit+1)

	for rows.Next() {
		var head themeHead

		if err := rows.Scan(&head.ID, &head.CreatedAt); err != nil {
			rows.Close()
			httpapi.Fail(w, r, err)

			return
		}

		heads = append(heads, head)
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		httpapi.Fail(w, r, err)

		return
	}

	rows.Close()

	state, err := loadState(ctx, handler.pool, "")

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	chosen, next, err := httpapi.Paginate(heads, limit, func(head themeHead) themeHead {
		return head
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.ExtensionTheme, 0, len(chosen))

	for _, head := range chosen {
		theme, err := handler.loadTheme(ctx, handler.pool, head.ID, state.ActiveThemeID)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		items = append(items, theme)
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ExtensionThemePage{Items: items, NextCursor: next})
}

// ActivateExtensionTheme makes one installed theme version active.
func (handler *Handler) ActivateExtensionTheme(
	w http.ResponseWriter, r *http.Request, versionID uuid.UUID,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.ExtensionThemeActivate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var activated generated.ExtensionTheme

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockPackageGraph(ctx, tx); err != nil {
			return err
		}

		current, err := loadState(ctx, tx, "FOR UPDATE")

		if err != nil {
			return err
		}

		if current.Revision != body.Revision {
			return fault.Conflict(
				"extension_state_changed",
				"The extension settings changed since you read them. Read them again.",
			)
		}

		theme, err := handler.loadTheme(ctx, tx, versionID, current.ActiveThemeID)

		if err != nil {
			return err
		}

		author := access.Current(ctx)

		const update = `UPDATE extension_settings SET active_theme_version_id = $1, revision = revision + 1,
			changed_at = now(), author_kind = $2, author_id = $3, author_name = $4 WHERE singleton`

		if _, err := tx.Exec(
			ctx, update, versionID, author.Kind, author.Identifier(), author.Name,
		); err != nil {
			return fmt.Errorf("activate theme: %w", err)
		}

		details := map[string]any{
			"versionId": versionID, "packageId": theme.PackageID, "version": theme.Version,
			"digest": theme.Digest, "revision": current.Revision + 1,
		}

		if current.ActiveThemeID != nil {
			details["previousVersionId"] = *current.ActiveThemeID
		}

		if err := writeAudit(ctx, tx, "theme.activated", "theme", versionID, details); err != nil {
			return err
		}

		activated = theme
		activated.Active = true

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, activated)
}

// DeactivateExtensionTheme clears the active theme.
func (handler *Handler) DeactivateExtensionTheme(
	w http.ResponseWriter, r *http.Request, params generated.DeactivateExtensionThemeParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.ExtensionState

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockPackageGraph(ctx, tx); err != nil {
			return err
		}

		current, err := loadState(ctx, tx, "FOR UPDATE")

		if err != nil {
			return err
		}

		if current.Revision != params.Revision {
			return fault.Conflict(
				"extension_state_changed",
				"The extension settings changed since you read them. Read them again.",
			)
		}

		details := map[string]any{"revision": current.Revision + 1}

		if current.ActiveThemeID != nil {
			if theme, err := handler.loadTheme(ctx, tx, *current.ActiveThemeID, current.ActiveThemeID); err == nil {
				details["previousPackageId"] = theme.PackageID
				details["previousVersion"] = theme.Version
				details["previousDigest"] = theme.Digest
			}

			details["previousVersionId"] = *current.ActiveThemeID
		}

		author := access.Current(ctx)

		const update = `UPDATE extension_settings SET active_theme_version_id = NULL, revision = revision + 1,
			changed_at = now(), author_kind = $1, author_id = $2, author_name = $3 WHERE singleton`

		if _, err := tx.Exec(ctx, update, author.Kind, author.Identifier(), author.Name); err != nil {
			return fmt.Errorf("deactivate theme: %w", err)
		}

		if err := writeAudit(ctx, tx, "theme.deactivated", "theme", uuid.Nil, details); err != nil {
			return err
		}

		updated, err := loadState(ctx, tx, "")

		if err != nil {
			return err
		}

		result = describeState(updated, handler.options.Disabled)

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

func nextCustomVersion(previous []string) (string, error) {
	var highest extension.Version

	for _, text := range previous {
		parsed, err := extension.ParseVersion(text)

		if err != nil {
			continue
		}

		if !highest.Valid() || parsed.Compare(highest) > 0 {
			highest = parsed
		}
	}

	if !highest.Valid() {
		return "1.0.0", nil
	}

	return fmt.Sprintf("%d.%d.%d", highest.Major(), highest.Minor(), highest.Patch()+1), nil
}

// CreateCustomTheme creates a new immutable version of local/custom-theme.
func (handler *Handler) CreateCustomTheme(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.ExtensionCustomTheme

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.ExtensionTheme

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", customThemeID); err != nil {
			return fmt.Errorf("lock custom theme: %w", err)
		}

		light := map[string]string{}
		dark := map[string]string{}
		cssSource := ""

		const previousQuery = `
			SELECT t.tokens_light, t.tokens_dark, t.source_css
			FROM extension_package_versions v
			JOIN extension_theme_versions t ON t.version_id = v.id
			WHERE v.package_id = $1
			ORDER BY v.created_at DESC, v.id DESC LIMIT 1`

		var lightData []byte
		var darkData []byte
		var previousCSS *string

		err := tx.QueryRow(ctx, previousQuery, customThemeID).Scan(&lightData, &darkData, &previousCSS)

		if err == nil {
			_ = json.Unmarshal(lightData, &light)
			_ = json.Unmarshal(darkData, &dark)

			if previousCSS != nil {
				cssSource = *previousCSS
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read previous custom theme: %w", err)
		}

		if body.Light != nil {
			light = *body.Light
		}

		if body.Dark != nil {
			dark = *body.Dark
		}

		if body.CSS != nil {
			cssSource = *body.CSS
		}

		light = mapOrEmpty(light)
		dark = mapOrEmpty(dark)

		var invalidCSS []string
		paths := []string{extension.ManifestPath, "theme.css"}

		_, cssProblems := extension.ValidateCSS([]byte(cssSource), paths, "/")

		if len(cssProblems) > 0 {
			for _, problem := range cssProblems {
				invalidCSS = append(invalidCSS, "line "+strconv.Itoa(problem.Line)+": "+problem.Message)
			}

			return fault.New(
				http.StatusUnprocessableEntity, "theme_invalid",
				"The custom theme CSS is not valid: "+strings.Join(invalidCSS, "; "),
			).Detailed(map[string]any{"problems": cssProblems})
		}

		const versionsQuery = "SELECT version FROM extension_package_versions WHERE package_id = $1"

		rows, err := tx.Query(ctx, versionsQuery, customThemeID)

		if err != nil {
			return fmt.Errorf("read custom theme versions: %w", err)
		}

		var previousVersions []string

		for rows.Next() {
			var text string

			if err := rows.Scan(&text); err != nil {
				rows.Close()

				return fmt.Errorf("read custom theme version: %w", err)
			}

			previousVersions = append(previousVersions, text)
		}

		if err := rows.Err(); err != nil {
			rows.Close()

			return fmt.Errorf("read custom theme versions: %w", err)
		}

		rows.Close()

		version, err := nextCustomVersion(previousVersions)

		if err != nil {
			return err
		}

		manifest := &extension.Manifest{
			API: extension.APIVersion, ID: customThemeID, Name: "Custom theme", Version: version,
			Kind: extension.KindTheme, Runtime: ">=0.0.0-0", Publisher: extension.Publisher{Name: "Local"},
			Description: "A theme created in the dashboard from custom CSS and tokens.",
			Theme: &extension.Theme{
				Tokens: extension.ThemeTokens{Light: light, Dark: dark}, CSS: "theme.css",
			},
		}

		manifestData, err := encodeManifest(manifest)

		if err != nil {
			return err
		}

		files := []extension.File{
			{Path: extension.ManifestPath, Data: manifestData},
			{Path: "theme.css", Data: []byte(cssSource)},
		}

		content, err := extension.BuildArchive(files)

		if err != nil {
			return invalidArchive(err)
		}

		archive, err := extension.OpenArchive(content)

		if err != nil {
			return invalidArchive(err)
		}

		versionID, inserted, err := handler.persistArchive(ctx, tx, archive, content, nil)

		if err != nil {
			return err
		}

		if !inserted {
			return fault.Conflict("version_exists", "Another custom theme version was created at the same moment.")
		}

		state, err := loadState(ctx, tx, "")

		if err != nil {
			return err
		}

		created, err = handler.loadTheme(ctx, tx, versionID, state.ActiveThemeID)

		if err != nil {
			return err
		}

		details := map[string]any{
			"versionId": versionID, "packageId": customThemeID, "version": version,
			"digest": archive.Digest, "revision": state.Revision,
		}

		return writeAudit(ctx, tx, "theme.customised", "theme", versionID, details)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

// ValidateCustomTheme checks custom theme CSS without storing a version, so a live preview never applies CSS that the
// server would refuse when saving. It changes nothing; the audit record holds only the outcome and problem count.
func (handler *Handler) ValidateCustomTheme(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.ExtensionCustomTheme

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	cssSource := ""
	if body.CSS != nil {
		cssSource = *body.CSS
	}

	paths := []string{extension.ManifestPath, "theme.css"}
	rewritten, cssProblems := extension.ValidateCSS([]byte(cssSource), paths, "/")
	problems := make([]generated.ExtensionCSSProblem, 0, len(cssProblems))

	for _, problem := range cssProblems {
		problems = append(problems, generated.ExtensionCSSProblem{Line: problem.Line, Message: problem.Message})
	}

	result := generated.ExtensionThemeValidation{Valid: len(problems) == 0, Problems: problems}

	if result.Valid {
		css := string(rewritten)
		result.CSS = &css
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		details := map[string]any{
			"valid": result.Valid, "problemCount": len(problems), "cssBytes": len(cssSource),
		}

		return writeAudit(ctx, tx, "theme.validation_requested", "theme", uuid.Nil, details)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// ExportExtensionTheme returns the archive of an installed theme version.
func (handler *Handler) ExportExtensionTheme(w http.ResponseWriter, r *http.Request, versionID uuid.UUID) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	const query = `
		SELECT v.id, v.digest, v.manifest
		FROM extension_package_versions v
		JOIN extension_packages p ON p.id = v.package_id
		JOIN extension_theme_versions t ON t.version_id = v.id
		WHERE v.id = $1 AND v.state = 'installed' AND p.kind = 'theme'`

	var id uuid.UUID
	var digest string
	var manifestData []byte

	err := handler.pool.QueryRow(ctx, query, versionID).Scan(&id, &digest, &manifestData)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("theme"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var manifest extension.Manifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	content, err := loadArchiveBytes(ctx, handler.pool, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	filename := strings.ReplaceAll(manifest.ID, "/", "-") + "-" + manifest.Version + ".vrpkg"
	header := w.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	header.Set("ETag", `"`+digest+`"`)
	header.Set("Content-Length", strconv.Itoa(len(content)))

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	w.WriteHeader(http.StatusOK)

	_, _ = w.Write(content)
}

// GetActiveTheme returns the active theme for the dashboard. It is public and revalidates with an entity tag.
func (handler *Handler) GetActiveTheme(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if handler.options.Disabled {
		httpapi.Fail(w, r, fault.Missing("theme"))

		return
	}

	const query = `
		SELECT s.revision, v.id, v.package_id, v.version, v.digest, v.manifest, t.tokens_light, t.tokens_dark, t.css
		FROM extension_settings s
		JOIN extension_package_versions v ON v.id = s.active_theme_version_id AND v.state = 'installed'
		JOIN extension_theme_versions t ON t.version_id = v.id
		WHERE s.singleton AND s.enabled`

	var revision int64
	var versionID uuid.UUID
	var packageID string
	var version string
	var digest string
	var manifestData []byte
	var lightData []byte
	var darkData []byte
	var css *string

	err := handler.pool.QueryRow(ctx, query).Scan(
		&revision, &versionID, &packageID, &version, &digest, &manifestData, &lightData, &darkData, &css,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("theme"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var manifest extension.Manifest
	var light map[string]string
	var dark map[string]string

	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := json.Unmarshal(lightData, &light); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := json.Unmarshal(darkData, &dark); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	active := generated.ExtensionActiveTheme{
		VersionID: versionID, PackageID: packageID, Version: version, Digest: digest, Revision: revision,
		Light: mapOrEmpty(light), Dark: mapOrEmpty(dark), CSS: css,
	}

	if manifest.Theme != nil && manifest.Theme.Preview != "" {
		preview := "/extensions/" + digest + "/" + manifest.Theme.Preview
		active.PreviewURL = &preview
	}

	if manifest.Theme != nil && manifest.Theme.CSS != "" {
		cssURL := "/extensions/" + digest + "/" + manifest.Theme.CSS
		active.CSSURL = &cssURL
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%d", versionID.String(), digest, revision)))
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	header := w.Header()
	header.Set("ETag", etag)
	header.Set("Cache-Control", "no-cache")

	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, active)
}
