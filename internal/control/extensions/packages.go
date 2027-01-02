package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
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
	"github.com/vontask/runtime/internal/update"
)

type existingVersion struct {
	ID     uuid.UUID
	Digest string
	State  string
}

type evaluation struct {
	inspection generated.ExtensionInspection
	trustedKey *uuid.UUID
}

type packagePosition struct {
	CreatedAt time.Time `json:"at"`
	ID        string    `json:"id"`
}

func readArchiveBody(r *http.Request) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(r.Body, extension.MaxArchiveBytes+1))

	if err != nil {
		var limit *http.MaxBytesError

		if errors.As(err, &limit) {
			return nil, fault.New(http.StatusRequestEntityTooLarge, "body_too_large", "The archive is larger than 32 MiB.")
		}

		return nil, fault.Invalid("The request body could not be read.")
	}

	if len(content) > extension.MaxArchiveBytes {
		return nil, fault.New(http.StatusRequestEntityTooLarge, "body_too_large", "The archive is larger than 32 MiB.")
	}

	return content, nil
}

func invalidArchive(err error) error {
	var invalid *extension.ValidationError

	if errors.As(err, &invalid) {
		return fault.New(
			http.StatusUnprocessableEntity, "invalid_package", "The package archive or manifest is not valid.",
		).Detailed(map[string]any{"problems": invalid.Problems})
	}

	return fault.New(
		http.StatusUnprocessableEntity, "invalid_package", "The file is not a valid .vrpkg extension package: "+err.Error(),
	)
}

func publisherOf(packageID string) string {
	publisher, _, _ := strings.Cut(packageID, "/")

	return publisher
}

func (handler *Handler) trustedKey(
	ctx context.Context, source database.Source, publisher string, signature *extension.Signature,
) (*uuid.UUID, error) {
	if signature == nil {
		return nil, nil
	}

	const find = `SELECT id, public_key FROM extension_publisher_keys
		WHERE publisher = $1 AND fingerprint = $2 AND revoked_at IS NULL
		ORDER BY created_at DESC LIMIT 1`

	var id uuid.UUID
	var publicKey string

	err := source.QueryRow(ctx, find, publisher, signature.KeyID).Scan(&id, &publicKey)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read trusted publisher key: %w", err)
	}

	parsed, err := extension.ParsePublicKey([]byte(publicKey))

	if err != nil {
		return nil, fmt.Errorf("parse trusted publisher key: %w", err)
	}

	if extension.KeyID(parsed) != signature.KeyID {
		return nil, nil
	}

	return &id, nil
}

func (handler *Handler) signatureInfo(
	ctx context.Context, source database.Source, manifest *extension.Manifest, signature *extension.Signature,
) (generated.ExtensionSignatureInfo, error) {
	info := generated.ExtensionSignatureInfo{Signed: signature != nil}

	if signature == nil {
		return info, nil
	}

	algorithm := signature.Algorithm
	keyID := signature.KeyID
	publicKey := signature.PublicKey
	info.Algorithm = &algorithm
	info.KeyID = &keyID
	info.PublicKey = &publicKey

	key, err := handler.trustedKey(ctx, source, publisherOf(manifest.ID), signature)

	if err != nil {
		return generated.ExtensionSignatureInfo{}, err
	}

	if key != nil {
		info.Trusted = true
		info.PublisherKeyID = key
	}

	return info, nil
}

func managedManifest(manifest *extension.Manifest) generated.ExtensionManifest {
	converted := generated.ExtensionManifest{
		API: manifest.API, ID: manifest.ID, Name: manifest.Name, Version: manifest.Version,
		Kind: generated.ExtensionKind(manifest.Kind), Runtime: manifest.Runtime,
		Description: manifest.Description,
		Publisher:   generated.ExtensionPublisher{Name: manifest.Publisher.Name},
	}

	if manifest.Publisher.URL != "" {
		url := manifest.Publisher.URL
		converted.Publisher.URL = &url
	}

	if manifest.Publisher.Email != "" {
		email := manifest.Publisher.Email
		converted.Publisher.Email = &email
	}

	if manifest.License != "" {
		license := manifest.License
		converted.License = &license
	}

	if manifest.Dependencies != nil {
		dependencies := make(map[string]string, len(manifest.Dependencies))

		for name, versionRange := range manifest.Dependencies {
			dependencies[name] = versionRange
		}

		converted.Dependencies = &dependencies
	}

	if manifest.Backend != "" {
		backend := manifest.Backend
		converted.Backend = &backend
	}

	if manifest.Dashboard != nil {
		dashboard := generated.ExtensionDashboard{}

		if manifest.Dashboard.Entry != "" {
			entry := manifest.Dashboard.Entry
			dashboard.Entry = &entry
		}

		if len(manifest.Dashboard.ExtensionPoints) > 0 {
			points := make([]generated.ExtensionExtensionPoint, len(manifest.Dashboard.ExtensionPoints))

			for index, point := range manifest.Dashboard.ExtensionPoints {
				convertedPoint := generated.ExtensionExtensionPoint{
					ID: point.ID, Type: string(point.Type), Title: point.Title, Entry: point.Entry,
				}

				if point.Icon != "" {
					icon := point.Icon
					convertedPoint.Icon = &icon
				}

				if point.Navigation != "" {
					navigation := point.Navigation
					convertedPoint.Navigation = &navigation
				}

				points[index] = convertedPoint
			}

			dashboard.ExtensionPoints = &points
		}

		converted.Dashboard = &dashboard
	}

	if manifest.Requests != nil {
		requests := generated.ExtensionRequestsDeclaration{}
		permissions := append([]string{}, manifest.Requests.Permissions...)
		hosts := append([]string{}, manifest.Requests.OutboundHosts...)
		events := append([]string{}, manifest.Requests.Events...)
		schedules := make([]generated.ExtensionScheduleRequest, len(manifest.Requests.Schedules))
		requests.Permissions = &permissions
		requests.OutboundHosts = &hosts
		requests.Events = &events

		for index, item := range manifest.Requests.Schedules {
			schedules[index] = generated.ExtensionScheduleRequest{
				Name: item.Name, Cron: item.Cron, TimeZone: item.TimeZone,
			}
		}

		requests.Schedules = &schedules

		if manifest.Requests.Storage != nil {
			bytes := manifest.Requests.Storage.Bytes
			requests.Storage = &generated.ExtensionStorageRequest{Bytes: &bytes}
		}

		if manifest.Requests.MemoryBytes != 0 {
			memory := manifest.Requests.MemoryBytes
			requests.MemoryBytes = &memory
		}

		if manifest.Requests.DeadlineSeconds != 0 {
			deadline := manifest.Requests.DeadlineSeconds
			requests.DeadlineSeconds = &deadline
		}

		converted.Requests = &requests
	}

	if manifest.Settings != nil {
		settings := make(map[string]generated.ExtensionSetting, len(manifest.Settings))

		for name, setting := range manifest.Settings {
			raw, _ := json.Marshal(setting)
			var value generated.ExtensionSetting

			if json.Unmarshal(raw, &value) == nil {
				settings[name] = value
			}
		}

		converted.Settings = &settings
	}

	if manifest.Theme != nil {
		converted.Theme = &generated.ExtensionThemeDefinition{
			Tokens: generated.ExtensionThemeTokens{
				Light: manifest.Theme.Tokens.Light, Dark: manifest.Theme.Tokens.Dark,
			},
		}

		if manifest.Theme.CSS != "" {
			css := manifest.Theme.CSS
			converted.Theme.CSS = &css
		}

		if manifest.Theme.Preview != "" {
			preview := manifest.Theme.Preview
			converted.Theme.Preview = &preview
		}
	}

	return converted
}

func requestSummary(manifest *extension.Manifest) generated.ExtensionRequestSummary {
	summary := generated.ExtensionRequestSummary{
		Permissions: []string{}, OutboundHosts: []string{}, Events: []string{},
		Schedules: []generated.ExtensionScheduleRequest{},
	}

	if manifest.Kind == extension.KindPlugin {
		summary.StorageBytes = extension.DefaultStorageBytes
	}

	if manifest.Requests == nil {
		return summary
	}

	requests := manifest.Requests
	summary.Permissions = append(summary.Permissions, requests.Permissions...)
	summary.OutboundHosts = append(summary.OutboundHosts, requests.OutboundHosts...)
	summary.Events = append(summary.Events, requests.Events...)

	for _, item := range requests.Schedules {
		summary.Schedules = append(summary.Schedules, generated.ExtensionScheduleRequest{
			Name: item.Name, Cron: item.Cron, TimeZone: item.TimeZone,
		})
	}

	if manifest.Kind == extension.KindPlugin && requests.Storage != nil {
		summary.StorageBytes = requests.Storage.EffectiveBytes()
	}

	if manifest.Backend != "" {
		memory := requests.EffectiveMemoryBytes()
		deadline := int(requests.EffectiveDeadline().Seconds())
		summary.MemoryBytes = &memory
		summary.DeadlineSeconds = &deadline
	}

	return summary
}

func (handler *Handler) compatibility(manifest *extension.Manifest) (generated.ExtensionCompatibility, *generated.ExtensionBlocker) {
	compatibility := generated.ExtensionCompatibility{
		ServerVersion: handler.options.Version, RuntimeRange: manifest.Runtime, Warnings: []string{},
	}

	if _, err := update.ParseVersion(handler.options.Version); err != nil {
		compatibility.Development = true
		compatibility.Compatible = true
		compatibility.Warnings = append(
			compatibility.Warnings,
			"This server is a development build without a release version, so the runtime range "+
				manifest.Runtime+" was accepted without checking.",
		)

		return compatibility, nil
	}

	serverVersion, err := extension.ParseVersion(handler.options.Version)

	if err != nil {
		compatibility.Development = true
		compatibility.Compatible = true
		compatibility.Warnings = append(
			compatibility.Warnings,
			"This server version "+handler.options.Version+" is not a release version, so the runtime range "+
				manifest.Runtime+" was accepted without checking.",
		)

		return compatibility, nil
	}

	versionRange, err := extension.ParseRange(manifest.Runtime)
	compatible := err == nil && versionRange.MatchesServerVersion(serverVersion)
	compatibility.Compatible = compatible

	if compatible {
		return compatibility, nil
	}

	blocker := generated.ExtensionBlocker{
		Code: "runtime_incompatible", Field: new("/runtime"),
		Message: "The package requires Runtime " + manifest.Runtime + ", but this server is " + handler.options.Version + ".",
	}

	return compatibility, &blocker
}

func installedReleases(ctx context.Context, source database.Source) ([]extension.PackageRelease, error) {
	const query = `SELECT package_id, version, manifest->'dependencies' FROM extension_package_versions
		WHERE state = 'installed' ORDER BY package_id, version`

	rows, err := source.Query(ctx, query)

	if err != nil {
		return nil, fmt.Errorf("read installed packages: %w", err)
	}

	defer rows.Close()

	var releases []extension.PackageRelease

	for rows.Next() {
		var release extension.PackageRelease
		var dependencies []byte

		if err := rows.Scan(&release.ID, &release.Version, &dependencies); err != nil {
			return nil, fmt.Errorf("read installed package: %w", err)
		}

		if len(dependencies) > 0 && string(dependencies) != "null" {
			if err := json.Unmarshal(dependencies, &release.Dependencies); err != nil {
				return nil, fmt.Errorf("read installed dependencies: %w", err)
			}
		}

		releases = append(releases, release)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read installed packages: %w", err)
	}

	return releases, nil
}

func (handler *Handler) resolve(
	ctx context.Context, source database.Source, manifest *extension.Manifest,
) (generated.ExtensionResolution, *generated.ExtensionBlocker, error) {
	releases, err := installedReleases(ctx, source)

	if err != nil {
		return generated.ExtensionResolution{}, nil, err
	}

	candidate := extension.PackageRelease{
		ID: manifest.ID, Version: manifest.Version, Dependencies: manifest.Dependencies,
	}

	found := false

	for index, release := range releases {
		if release.ID == candidate.ID && release.Version == candidate.Version {
			releases[index] = candidate
			found = true
		}
	}

	if !found {
		releases = append(releases, candidate)
	}

	requirements := []extension.Requirement{{ID: manifest.ID, Range: "=" + manifest.Version, Source: manifest.ID}}
	resolved, err := extension.Resolve(releases, requirements)

	if err != nil {
		var failure *extension.ResolutionError
		code := "dependency_error"
		message := err.Error()

		if errors.As(err, &failure) {
			code = failure.Code
			message = failure.Message
		}

		resolution := generated.ExtensionResolution{
			Packages: []generated.ExtensionResolvedPackage{}, Code: &code, Message: &message,
		}
		blocker := &generated.ExtensionBlocker{
			Code: "dependency_" + code, Field: new("/dependencies"), Message: message,
		}

		return resolution, blocker, nil
	}

	packages := make([]generated.ExtensionResolvedPackage, len(resolved.Packages))

	for index, item := range resolved.Packages {
		packages[index] = generated.ExtensionResolvedPackage{ID: item.ID, Version: item.Version}
	}

	return generated.ExtensionResolution{Packages: packages}, nil, nil
}

func findExisting(ctx context.Context, source database.Source, packageID, version string) (*existingVersion, error) {
	const query = `SELECT id, digest, state FROM extension_package_versions WHERE package_id = $1 AND version = $2`

	var found existingVersion

	err := source.QueryRow(ctx, query, packageID, version).Scan(&found.ID, &found.Digest, &found.State)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read package version: %w", err)
	}

	return &found, nil
}

func (handler *Handler) evaluate(
	ctx context.Context,
	source database.Source,
	archive *extension.Archive,
	confirmUnsigned bool,
	state stateRecord,
) (evaluation, error) {
	manifest := archive.Manifest
	blockers := make([]generated.ExtensionBlocker, 0)
	compatibility, compatibleBlocker := handler.compatibility(manifest)

	if compatibleBlocker != nil {
		blockers = append(blockers, *compatibleBlocker)
	}

	keyID, err := handler.trustedKey(ctx, source, publisherOf(manifest.ID), archive.Signature)

	if err != nil {
		return evaluation{}, err
	}

	signature := generated.ExtensionSignatureInfo{Signed: archive.Signature != nil}

	if archive.Signature != nil {
		algorithm := archive.Signature.Algorithm
		signatureKeyID := archive.Signature.KeyID
		publicKey := archive.Signature.PublicKey
		signature.Algorithm = &algorithm
		signature.KeyID = &signatureKeyID
		signature.PublicKey = &publicKey

		if keyID != nil {
			signature.Trusted = true
			signature.PublisherKeyID = keyID
		}
	}

	trusted := keyID != nil
	requiresConfirmation := false

	if !trusted && !state.SignaturesRequired {
		requiresConfirmation = !confirmUnsigned

		if !confirmUnsigned {
			message := "The package is unsigned or its signer is not trusted. Confirm the unsigned installation to continue."
			if archive.Signature != nil {
				message = "The package was signed by a key that is not trusted for this publisher. Confirm the unsigned installation to continue."
			}

			blockers = append(blockers, generated.ExtensionBlocker{
				Code: "unsigned_confirmation_required", Field: new("/signature"), Message: message,
			})
		}
	}

	if !trusted && state.SignaturesRequired {
		blockers = append(blockers, generated.ExtensionBlocker{
			Code: "signature_required", Field: new("/signature"),
			Message: "This installation requires packages signed by a trusted publisher key.",
		})
	}

	existing, err := findExisting(ctx, source, manifest.ID, manifest.Version)

	if err != nil {
		return evaluation{}, err
	}

	alreadyInstalled := false

	if existing != nil {
		switch {
		case existing.Digest != archive.Digest:
			blockers = append(blockers, generated.ExtensionBlocker{
				Code: "version_immutable", Field: new("/version"),
				Message: "Version " + manifest.Version + " of " + manifest.ID +
					" already exists with another archive. A version is immutable.",
			})
		case existing.State == "removed":
			blockers = append(blockers, generated.ExtensionBlocker{
				Code: "version_removed", Field: new("/version"),
				Message: "Version " + manifest.Version + " of " + manifest.ID +
					" was removed. A removed version cannot return.",
			})
		default:
			alreadyInstalled = true
			requiresConfirmation = false
			blockers = blockers[:0]
		}
	}

	resolution := generated.ExtensionResolution{Packages: []generated.ExtensionResolvedPackage{}}

	if !alreadyInstalled {
		var resolutionBlocker *generated.ExtensionBlocker

		resolution, resolutionBlocker, err = handler.resolve(ctx, source, manifest)

		if err != nil {
			return evaluation{}, err
		}

		if resolutionBlocker != nil {
			blockers = append(blockers, *resolutionBlocker)
		}
	}

	inspection := generated.ExtensionInspection{
		Digest: archive.Digest, SizeBytes: int64(archive.SizeBytes),
		ExpandedBytes: expandedBytes(archive), FileCount: len(archive.Files),
		Manifest: managedManifest(manifest), Signature: signature, Requests: requestSummary(manifest),
		Compatibility: compatibility, Resolution: resolution, Blockers: blockers,
		Installable: len(blockers) == 0, RequiresConfirmation: requiresConfirmation, AlreadyInstalled: alreadyInstalled,
	}

	return evaluation{inspection: inspection, trustedKey: keyID}, nil
}

func expandedBytes(archive *extension.Archive) int64 {
	var total int64

	for _, file := range archive.Files {
		total += int64(len(file.Data))
	}

	return total
}

// InspectExtensionPackage reports what an archive contains and what prevents installing it.
func (handler *Handler) InspectExtensionPackage(
	w http.ResponseWriter, r *http.Request, params generated.InspectExtensionPackageParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	content, err := readArchiveBody(r)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	archive, err := extension.OpenArchive(content)

	if err != nil {
		httpapi.Fail(w, r, invalidArchive(err))

		return
	}

	confirm := params.ConfirmUnsigned != nil && *params.ConfirmUnsigned

	var result generated.ExtensionInspection

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		state, err := loadState(ctx, tx, "")

		if err != nil {
			return err
		}

		evaluated, err := handler.evaluate(ctx, tx, archive, confirm, state)

		if err != nil {
			return err
		}

		result = evaluated.inspection

		details := map[string]any{
			"packageId": archive.Manifest.ID, "version": archive.Manifest.Version, "digest": archive.Digest,
			"sizeBytes": archive.SizeBytes, "confirmUnsigned": confirm,
			"installable": result.Installable, "requiresConfirmation": result.RequiresConfirmation,
		}

		return writeAudit(ctx, tx, "extension.package_inspected", "extension", uuid.Nil, details)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// InstallExtensionPackage installs an archive whose digest repeats what inspection reported.
func (handler *Handler) InstallExtensionPackage(
	w http.ResponseWriter, r *http.Request, params generated.InstallExtensionPackageParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	content, err := readArchiveBody(r)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if extension.ArchiveDigest(content) != params.Digest {
		httpapi.Fail(w, r, fault.Conflict(
			"digest_mismatch", "The archive does not have the digest that inspection reported.",
		))

		return
	}

	archive, err := extension.OpenArchive(content)

	if err != nil {
		httpapi.Fail(w, r, invalidArchive(err))

		return
	}

	confirm := params.ConfirmUnsigned != nil && *params.ConfirmUnsigned

	var installed *generated.ExtensionPackageVersion

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockPackageGraph(ctx, tx); err != nil {
			return err
		}

		state, err := loadState(ctx, tx, "FOR SHARE")

		if err != nil {
			return err
		}

		existing, err := findExisting(ctx, tx, archive.Manifest.ID, archive.Manifest.Version)

		if err != nil {
			return err
		}

		if existing != nil && existing.Digest == archive.Digest && existing.State == "installed" {
			loaded, err := handler.loadVersion(ctx, tx, existing.ID)

			if err != nil {
				return err
			}

			installed = &loaded

			return nil
		}

		if existing != nil {
			if existing.Digest != archive.Digest {
				return fault.Conflict(
					"version_immutable", "Version "+archive.Manifest.Version+" of "+archive.Manifest.ID+
						" already exists with another archive. A version is immutable.",
				)
			}

			return fault.Conflict(
				"version_removed", "Version "+archive.Manifest.Version+" of "+archive.Manifest.ID+
					" was removed. A removed version cannot return.",
			)
		}

		evaluated, err := handler.evaluate(ctx, tx, archive, confirm, state)

		if err != nil {
			return err
		}

		if !evaluated.inspection.Installable {
			return fault.New(
				http.StatusConflict, "package_blocked", "The package cannot be installed: "+
					evaluated.inspection.Blockers[0].Message,
			).Detailed(map[string]any{"blockers": evaluated.inspection.Blockers})
		}

		versionID, inserted, err := handler.persistArchive(ctx, tx, archive, content, evaluated.trustedKey)

		if err != nil {
			return err
		}

		if !inserted {
			latest, err := findExisting(ctx, tx, archive.Manifest.ID, archive.Manifest.Version)

			if err != nil {
				return err
			}

			if latest == nil || latest.Digest != archive.Digest || latest.State != "installed" {
				return fault.Conflict(
					"version_immutable", "Version "+archive.Manifest.Version+" of "+archive.Manifest.ID+
						" was installed concurrently with another archive.",
				)
			}

			loaded, err := handler.loadVersion(ctx, tx, latest.ID)

			if err != nil {
				return err
			}

			installed = &loaded

			return nil
		}

		details := map[string]any{
			"packageId": archive.Manifest.ID, "version": archive.Manifest.Version, "digest": archive.Digest,
			"sizeBytes": archive.SizeBytes, "kind": string(archive.Manifest.Kind), "confirmUnsigned": confirm,
			"signed": archive.Signature != nil,
		}

		if evaluated.trustedKey != nil {
			details["publisherKeyId"] = *evaluated.trustedKey
		}

		if archive.Signature != nil {
			details["keyId"] = archive.Signature.KeyID
		}

		if err := writeAudit(
			ctx, tx, "extension.package.installed", "extension", versionID, details,
		); err != nil {
			return err
		}

		loaded, err := handler.loadVersion(ctx, tx, versionID)

		if err != nil {
			return err
		}

		installed = &loaded

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, installed)
}

func encodeManifest(manifest *extension.Manifest) ([]byte, error) {
	encoded, err := json.Marshal(manifest)

	if err != nil {
		return nil, fmt.Errorf("encode manifest: %w", err)
	}

	return encoded, nil
}

func (handler *Handler) persistArchive(
	ctx context.Context, tx pgx.Tx, archive *extension.Archive, content []byte, trustedKey *uuid.UUID,
) (uuid.UUID, bool, error) {
	manifest := archive.Manifest
	publisher := publisherOf(manifest.ID)
	_, name, _ := strings.Cut(manifest.ID, "/")

	const insertPackage = `INSERT INTO extension_packages (id, publisher, name, kind)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET id = extension_packages.id
		RETURNING kind`

	var storedKind string

	if err := tx.QueryRow(
		ctx, insertPackage, manifest.ID, publisher, name, string(manifest.Kind),
	).Scan(&storedKind); err != nil {
		return uuid.Nil, false, fmt.Errorf("store package: %w", err)
	}

	if storedKind != string(manifest.Kind) {
		return uuid.Nil, false, fault.Conflict(
			"package_kind_changed", "The package identity already exists with another kind.",
		)
	}

	manifestData, err := encodeManifest(manifest)

	if err != nil {
		return uuid.Nil, false, err
	}

	var signatureData []byte

	if archive.Signature != nil {
		signatureData, err = json.Marshal(archive.Signature)

		if err != nil {
			return uuid.Nil, false, fmt.Errorf("encode signature: %w", err)
		}
	}

	versionID, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, false, fmt.Errorf("create version ID: %w", err)
	}

	author := access.Current(ctx)

	const insertVersion = `INSERT INTO extension_package_versions (id, package_id, version, digest, manifest,
		size_bytes, expanded_bytes, file_count, signature, publisher_key_id, state, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'installed', $11, $12, $13)
		ON CONFLICT (package_id, version) DO NOTHING
		RETURNING id`

	var returned uuid.UUID

	err = tx.QueryRow(
		ctx, insertVersion, versionID, manifest.ID, manifest.Version, archive.Digest, manifestData,
		archive.SizeBytes, expandedBytes(archive), len(archive.Files), nullableBytes(signatureData), trustedKey,
		author.Kind, author.Identifier(), author.Name,
	).Scan(&returned)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}

	if err != nil {
		return uuid.Nil, false, fmt.Errorf("store package version: %w", err)
	}

	const insertChunk = `INSERT INTO extension_package_chunks (version_id, position, content) VALUES ($1, $2, $3)`

	for position, offset := 0, 0; offset < len(content); position, offset = position+1, offset+(1<<20) {
		end := min(offset+(1<<20), len(content))

		if _, err := tx.Exec(ctx, insertChunk, versionID, position, content[offset:end]); err != nil {
			return uuid.Nil, false, fmt.Errorf("store archive chunk: %w", err)
		}
	}

	const insertFile = `INSERT INTO extension_package_files (version_id, path, digest, size_bytes, media_type)
		VALUES ($1, $2, $3, $4, $5)`

	for _, file := range archive.Files {
		sum := sha256.Sum256(file.Data)

		if _, err := tx.Exec(
			ctx, insertFile, versionID, file.Path, hex.EncodeToString(sum[:]), len(file.Data),
			mediaTypeFor(file.Path),
		); err != nil {
			return uuid.Nil, false, fmt.Errorf("store package file: %w", err)
		}
	}

	const insertDependency = `INSERT INTO extension_package_dependencies (version_id, dependency_id, version_range)
		VALUES ($1, $2, $3)`

	dependencyNames := make([]string, 0, len(manifest.Dependencies))

	for dependency := range manifest.Dependencies {
		dependencyNames = append(dependencyNames, dependency)
	}

	sort.Strings(dependencyNames)

	for _, dependency := range dependencyNames {
		if _, err := tx.Exec(
			ctx, insertDependency, versionID, dependency, manifest.Dependencies[dependency],
		); err != nil {
			return uuid.Nil, false, fmt.Errorf("store package dependency: %w", err)
		}
	}

	if err := storeRequests(ctx, tx, versionID, manifest); err != nil {
		return uuid.Nil, false, err
	}

	if manifest.Kind == extension.KindTheme {
		if err := storeTheme(ctx, tx, versionID, archive); err != nil {
			return uuid.Nil, false, err
		}
	}

	return versionID, true, nil
}

func storeRequests(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, manifest *extension.Manifest) error {
	const insertRequest = `INSERT INTO extension_package_requests (version_id, kind, value) VALUES ($1, $2, $3)`

	add := func(kind, value string) error {
		_, err := tx.Exec(ctx, insertRequest, versionID, kind, value)

		if err != nil {
			return fmt.Errorf("store package request: %w", err)
		}

		return nil
	}

	if manifest.Requests == nil {
		return nil
	}

	requests := manifest.Requests

	for _, permission := range requests.Permissions {
		if err := add("permission", permission); err != nil {
			return err
		}
	}

	for _, host := range requests.OutboundHosts {
		if err := add("outbound_host", host); err != nil {
			return err
		}
	}

	for _, event := range requests.Events {
		if err := add("event", event); err != nil {
			return err
		}
	}

	for _, schedule := range requests.Schedules {
		encoded, err := json.Marshal(generated.ExtensionScheduleRequest{
			Name: schedule.Name, Cron: schedule.Cron, TimeZone: schedule.TimeZone,
		})

		if err != nil {
			return fmt.Errorf("encode schedule request: %w", err)
		}

		if err := add("schedule", string(encoded)); err != nil {
			return err
		}
	}

	if requests.Storage != nil {
		if err := add("storage", strconv.FormatInt(requests.Storage.EffectiveBytes(), 10)); err != nil {
			return err
		}
	}

	return nil
}

func storeTheme(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, archive *extension.Archive) error {
	manifest := archive.Manifest
	theme := manifest.Theme

	light, err := json.Marshal(theme.Tokens.Light)

	if err != nil {
		return fmt.Errorf("encode light tokens: %w", err)
	}

	dark, err := json.Marshal(theme.Tokens.Dark)

	if err != nil {
		return fmt.Errorf("encode dark tokens: %w", err)
	}

	var sourceCSS *string
	var rewrittenCSS *string
	assetCount := 0

	for _, file := range archive.Files {
		if strings.HasPrefix(file.Path, "assets/") {
			assetCount++
		}
	}

	if theme.CSS != "" {
		content, found := archive.File(theme.CSS)

		if !found {
			return fmt.Errorf("theme stylesheet %s is missing", theme.CSS)
		}

		paths := make([]string, len(archive.Files))

		for index, file := range archive.Files {
			paths[index] = file.Path
		}

		rewritten, problems := extension.ValidateCSS(content, paths, "/extensions/"+archive.Digest+"/")

		if len(problems) > 0 {
			return fault.New(
				http.StatusUnprocessableEntity, "theme_invalid",
				"The theme stylesheet is not valid at line "+strconv.Itoa(problems[0].Line)+": "+problems[0].Message,
			).Detailed(map[string]any{"problems": problems})
		}

		source := string(content)
		target := string(rewritten)
		sourceCSS = &source
		rewrittenCSS = &target
	}

	const insertTheme = `INSERT INTO extension_theme_versions (version_id, tokens_light, tokens_dark, css, source_css,
		asset_count) VALUES ($1, $2, $3, $4, $5, $6)`

	if _, err := tx.Exec(ctx, insertTheme, versionID, light, dark, rewrittenCSS, sourceCSS, assetCount); err != nil {
		return fmt.Errorf("store theme version: %w", err)
	}

	return nil
}

func nullableBytes(value []byte) any {
	if len(value) == 0 {
		return nil
	}

	return value
}

func (handler *Handler) loadVersion(
	ctx context.Context, source database.Source, versionID uuid.UUID,
) (generated.ExtensionPackageVersion, error) {
	const query = `SELECT id, package_id, version, digest, manifest, size_bytes, expanded_bytes, file_count,
		signature, state, author_kind, author_id, author_name, created_at
		FROM extension_package_versions WHERE id = $1`

	var id uuid.UUID
	var packageID string
	var version string
	var digest string
	var manifestData []byte
	var sizeBytes int64
	var expanded int64
	var fileCount int
	var signatureData []byte
	var state string
	var authorKind string
	var authorID *uuid.UUID
	var authorName string
	var createdAt time.Time

	err := source.QueryRow(ctx, query, versionID).Scan(
		&id, &packageID, &version, &digest, &manifestData, &sizeBytes, &expanded, &fileCount, &signatureData,
		&state, &authorKind, &authorID, &authorName, &createdAt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.ExtensionPackageVersion{}, fault.Missing("package version")
	}

	if err != nil {
		return generated.ExtensionPackageVersion{}, fmt.Errorf("read package version: %w", err)
	}

	var manifest extension.Manifest

	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return generated.ExtensionPackageVersion{}, fmt.Errorf("decode stored manifest: %w", err)
	}

	var signature *extension.Signature

	if len(signatureData) > 0 && string(signatureData) != "null" {
		var decoded extension.Signature

		if err := json.Unmarshal(signatureData, &decoded); err != nil {
			return generated.ExtensionPackageVersion{}, fmt.Errorf("decode stored signature: %w", err)
		}

		signature = &decoded
	}

	signatureInfo, err := handler.signatureInfo(ctx, source, &manifest, signature)

	if err != nil {
		return generated.ExtensionPackageVersion{}, err
	}

	kind := generated.ExtensionKind(manifest.Kind)
	managed := managedManifest(&manifest)
	createdBy := generated.Actor{Kind: generated.ActorKind(authorKind), ID: authorID, Name: authorName}
	compatibility, _ := handler.compatibility(&manifest)

	return generated.ExtensionPackageVersion{
		VersionID: id, PackageID: packageID, Version: version, Kind: kind, Digest: digest, SizeBytes: sizeBytes,
		ExpandedBytes: expanded, FileCount: fileCount, State: generated.ExtensionPackageVersionState(state),
		Signature: signatureInfo, Manifest: &managed, Compatibility: &compatibility, CreatedBy: &createdBy,
		CreatedAt: createdAt,
	}, nil
}

func loadArchiveBytes(ctx context.Context, source database.Source, versionID uuid.UUID) ([]byte, error) {
	const query = "SELECT content FROM extension_package_chunks WHERE version_id = $1 ORDER BY position"

	rows, err := source.Query(ctx, query, versionID)

	if err != nil {
		return nil, fmt.Errorf("read archive chunks: %w", err)
	}

	defer rows.Close()

	var content []byte

	for rows.Next() {
		var chunk []byte

		if err := rows.Scan(&chunk); err != nil {
			return nil, fmt.Errorf("read archive chunk: %w", err)
		}

		content = append(content, chunk...)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read archive chunks: %w", err)
	}

	if len(content) == 0 {
		return nil, fault.Missing("package archive")
	}

	return content, nil
}

func (handler *Handler) loadDependants(
	ctx context.Context, source database.Source, packageID string,
) ([]generated.ExtensionDependant, error) {
	const query = `
		SELECT v.id, v.package_id, v.version, d.version_range
		FROM extension_package_dependencies d
		JOIN extension_package_versions v ON v.id = d.version_id
		WHERE d.dependency_id = $1 AND v.state = 'installed'
		ORDER BY v.package_id, v.version`

	rows, err := source.Query(ctx, query, packageID)

	if err != nil {
		return nil, fmt.Errorf("read package dependants: %w", err)
	}

	defer rows.Close()

	dependants := make([]generated.ExtensionDependant, 0)

	for rows.Next() {
		var id uuid.UUID
		var dependentID string
		var version string
		var versionRange string

		if err := rows.Scan(&id, &dependentID, &version, &versionRange); err != nil {
			return nil, fmt.Errorf("read package dependant: %w", err)
		}

		dependants = append(dependants, generated.ExtensionDependant{
			PackageID: dependentID, Version: version, VersionID: id, Range: versionRange,
		})
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read package dependants: %w", err)
	}

	return dependants, nil
}

func (handler *Handler) collectUses(
	ctx context.Context, source database.Source, versionID uuid.UUID, packageID string, version string, extra bool,
) ([]generated.ExtensionVersionUse, error) {
	uses := make([]generated.ExtensionVersionUse, 0)
	name := packageID + "@" + version

	var active bool

	if err := source.QueryRow(
		ctx, `SELECT coalesce(active_theme_version_id = $1, false) FROM extension_settings WHERE singleton`, versionID,
	).Scan(&active); err != nil {
		return nil, fmt.Errorf("read active theme: %w", err)
	}

	if active {
		uses = append(uses, generated.ExtensionVersionUse{
			Kind: "active_theme", ID: &versionID, Name: name, Version: new(version),
			Detail: new("The active theme cannot be removed."),
		})
	}

	const activations = `
		SELECT a.id, a.state, a.workspace_id FROM extension_activations a
		WHERE a.version_id = $1 OR a.previous_version_id = $1 OR a.pending_version_id = $1
		UNION
		SELECT a.id, a.state, a.workspace_id FROM extension_activation_versions av
		JOIN extension_activations a ON a.id = av.activation_id
		WHERE av.version_id = $1`

	rows, err := source.Query(ctx, activations, versionID)

	if err != nil {
		return nil, fmt.Errorf("read activation uses: %w", err)
	}

	for rows.Next() {
		var id uuid.UUID
		var state string
		var workspace uuid.UUID

		if err := rows.Scan(&id, &state, &workspace); err != nil {
			rows.Close()

			return nil, fmt.Errorf("read activation use: %w", err)
		}

		uses = append(uses, generated.ExtensionVersionUse{
			Kind: "activation", ID: &id, Name: state, Version: new(version),
			Detail: new("Workspace " + workspace.String()),
		})
	}

	if err := rows.Err(); err != nil {
		rows.Close()

		return nil, fmt.Errorf("read activation uses: %w", err)
	}

	rows.Close()

	if extra && handler.options.Usage != nil {
		reported, err := handler.options.Usage.VersionUsers(ctx, source, versionID)

		if err != nil {
			return nil, err
		}

		for _, user := range reported {
			item := generated.ExtensionVersionUse{Kind: user.Kind, Name: user.Name}

			if user.ID != uuid.Nil {
				id := user.ID
				item.ID = &id
			}

			if user.Detail != "" {
				detail := user.Detail
				item.Detail = &detail
			}

			uses = append(uses, item)
		}
	}

	return uses, nil
}

func (handler *Handler) loadPackage(
	ctx context.Context, source database.Source, packageID string,
) (generated.ExtensionPackage, error) {
	const query = `SELECT id, publisher, name, kind, created_at FROM extension_packages WHERE id = $1`

	var id string
	var publisher string
	var name string
	var kind string
	var createdAt time.Time

	err := source.QueryRow(ctx, query, packageID).Scan(&id, &publisher, &name, &kind, &createdAt)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.ExtensionPackage{}, fault.Missing("package")
	}

	if err != nil {
		return generated.ExtensionPackage{}, fmt.Errorf("read package: %w", err)
	}

	const versions = `SELECT id FROM extension_package_versions WHERE package_id = $1
		ORDER BY created_at DESC, id DESC`

	rows, err := source.Query(ctx, versions, packageID)

	if err != nil {
		return generated.ExtensionPackage{}, fmt.Errorf("read package versions: %w", err)
	}

	var versionIDs []uuid.UUID

	for rows.Next() {
		var versionID uuid.UUID

		if err := rows.Scan(&versionID); err != nil {
			rows.Close()

			return generated.ExtensionPackage{}, fmt.Errorf("read package version: %w", err)
		}

		versionIDs = append(versionIDs, versionID)
	}

	if err := rows.Err(); err != nil {
		rows.Close()

		return generated.ExtensionPackage{}, fmt.Errorf("read package versions: %w", err)
	}

	rows.Close()

	items := make([]generated.ExtensionPackageVersion, 0, len(versionIDs))
	usedBy := make([]generated.ExtensionVersionUse, 0)

	for _, versionID := range versionIDs {
		loaded, err := handler.loadVersion(ctx, source, versionID)

		if err != nil {
			return generated.ExtensionPackage{}, err
		}

		items = append(items, loaded)

		if loaded.State == generated.ExtensionPackageVersionStateInstalled {
			uses, err := handler.collectUses(ctx, source, versionID, packageID, loaded.Version, false)

			if err != nil {
				return generated.ExtensionPackage{}, err
			}

			usedBy = append(usedBy, uses...)
		}
	}

	dependants, err := handler.loadDependants(ctx, source, packageID)

	if err != nil {
		return generated.ExtensionPackage{}, err
	}

	return generated.ExtensionPackage{
		ID: id, Publisher: publisher, Name: name, Kind: generated.ExtensionKind(kind), CreatedAt: createdAt,
		Versions: items, Dependants: dependants, UsedBy: &usedBy,
	}, nil
}

// ListExtensionPackages lists packages newest first.
func (handler *Handler) ListExtensionPackages(
	w http.ResponseWriter, r *http.Request, params generated.ListExtensionPackagesParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit((*int)(params.Limit))
	after, err := httpapi.Position[packagePosition]((*string)(params.Cursor))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var afterAt *time.Time
	var afterID *string

	if after != nil {
		afterAt = &after.CreatedAt
		afterID = &after.ID
	}

	const query = `
		SELECT id, publisher, name, kind, created_at FROM extension_packages
		WHERE $1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::text)
		ORDER BY created_at DESC, id DESC LIMIT $3`

	rows, err := handler.pool.Query(ctx, query, afterAt, afterID, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	heads := make([]packagePosition, 0, limit+1)
	details := map[string]generated.ExtensionPackage{}

	for rows.Next() {
		var position packagePosition
		var publisher string
		var name string
		var kind string

		if err := rows.Scan(&position.ID, &publisher, &name, &kind, &position.CreatedAt); err != nil {
			rows.Close()
			httpapi.Fail(w, r, err)

			return
		}

		heads = append(heads, position)
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		httpapi.Fail(w, r, err)

		return
	}

	rows.Close()

	chosen, next, err := httpapi.Paginate(heads, limit, func(item packagePosition) packagePosition {
		return item
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.ExtensionPackage, 0, len(chosen))

	for _, head := range chosen {
		loaded, err := handler.loadPackage(ctx, handler.pool, head.ID)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		details[head.ID] = loaded
		items = append(items, loaded)
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ExtensionPackagePage{
		Items: items, NextCursor: (*generated.Cursor)(next),
	})
}

// GetExtensionPackage reads one package with all its versions and dependants.
func (handler *Handler) GetExtensionPackage(
	w http.ResponseWriter, r *http.Request, packageID generated.ExtensionPackageID,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := handler.loadPackage(ctx, handler.pool, packageID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

// RemoveExtensionPackageVersion removes a version that nothing uses and keeps its tombstone.
func (handler *Handler) RemoveExtensionPackageVersion(
	w http.ResponseWriter,
	r *http.Request,
	packageID generated.ExtensionPackageID,
	version string,
	params generated.RemoveExtensionPackageVersionParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	deleteStorage := params.DeleteStorage != nil && *params.DeleteStorage

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockPackageGraph(ctx, tx); err != nil {
			return err
		}

		const find = `SELECT id, digest, state FROM extension_package_versions
			WHERE package_id = $1 AND version = $2 FOR UPDATE`

		var versionID uuid.UUID
		var digest string
		var state string

		err := tx.QueryRow(ctx, find, packageID, version).Scan(&versionID, &digest, &state)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("package version")
		}

		if err != nil {
			return fmt.Errorf("read package version: %w", err)
		}

		if state != "installed" {
			return fault.Missing("package version")
		}

		uses, err := handler.collectUses(ctx, tx, versionID, packageID, version, true)

		if err != nil {
			return err
		}

		allDependants, err := handler.loadDependants(ctx, tx, packageID)

		if err != nil {
			return err
		}

		removingVersion, err := extension.ParseVersion(version)

		if err != nil {
			return fmt.Errorf("parse stored version: %w", err)
		}

		const remainingQuery = `SELECT version FROM extension_package_versions
			WHERE package_id = $1 AND state = 'installed' AND id <> $2`

		rows, err := tx.Query(ctx, remainingQuery, packageID, versionID)

		if err != nil {
			return fmt.Errorf("read remaining versions: %w", err)
		}

		var remaining []extension.Version

		for rows.Next() {
			var text string

			if err := rows.Scan(&text); err != nil {
				rows.Close()

				return fmt.Errorf("read remaining version: %w", err)
			}

			if parsed, err := extension.ParseVersion(text); err == nil {
				remaining = append(remaining, parsed)
			}
		}

		if err := rows.Err(); err != nil {
			rows.Close()

			return fmt.Errorf("read remaining versions: %w", err)
		}

		rows.Close()

		dependants := make([]generated.ExtensionDependant, 0)

		for _, dependant := range allDependants {
			if dependant.VersionID == versionID {
				continue
			}

			versionRange, err := extension.ParseRange(dependant.Range)

			if err != nil || !versionRange.Matches(removingVersion) {
				continue
			}

			satisfied := slices.ContainsFunc(remaining, versionRange.Matches)

			if !satisfied {
				dependants = append(dependants, dependant)
			}
		}

		blockers := make([]generated.ExtensionBlocker, 0)

		if len(dependants) > 0 {
			names := make([]string, len(dependants))

			for index, dependant := range dependants {
				names[index] = dependant.PackageID + "@" + dependant.Version + " (" + dependant.Range + ")"
			}

			blockers = append(blockers, generated.ExtensionBlocker{
				Code: "dependants", Message: "Other installed packages depend on this version: " + strings.Join(names, ", ") + ".",
				Dependants: &dependants,
			})
		}

		if len(uses) > 0 {
			blockers = append(blockers, generated.ExtensionBlocker{
				Code: "version_in_use", Message: "Activations, the active theme, or other users still use this version.",
				Uses: &uses,
			})
		}

		if len(blockers) > 0 {
			message := blockers[0].Message

			return fault.New(http.StatusConflict, "version_in_use", message).Detailed(map[string]any{
				"blockers": blockers, "uses": uses, "dependants": dependants,
			})
		}

		if _, err := tx.Exec(
			ctx, `UPDATE extension_package_versions SET state = 'removed' WHERE id = $1`, versionID,
		); err != nil {
			return fmt.Errorf("mark version removed: %w", err)
		}

		if _, err := tx.Exec(ctx, `DELETE FROM extension_package_chunks WHERE version_id = $1`, versionID); err != nil {
			return fmt.Errorf("delete archive chunks: %w", err)
		}

		if _, err := tx.Exec(ctx, `DELETE FROM extension_package_files WHERE version_id = $1`, versionID); err != nil {
			return fmt.Errorf("delete package files: %w", err)
		}

		if deleteStorage {
			if _, err := tx.Exec(
				ctx, `DELETE FROM extension_storage WHERE package_id = $1 AND activation_id IS NULL`, packageID,
			); err != nil {
				return fmt.Errorf("delete package storage: %w", err)
			}
		}

		details := map[string]any{
			"packageId": packageID, "version": version, "digest": digest, "deleteStorage": deleteStorage,
		}

		return writeAudit(ctx, tx, "extension.package.removed", "extension", versionID, details)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
