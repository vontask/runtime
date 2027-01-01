// Package branding owns the installation's identity: its name, colours, images, and public defaults.
package branding

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	// DefaultApplicationName is the product's name when no application name is configured.
	DefaultApplicationName = "Vontask Runtime"

	// imagePath is the prefix of the address at which a branding image is served.
	imagePath = "/api/v1/branding/image/"

	// imagePolicy stops scripts even when a browser opens an SVG image directly.
	imagePolicy = "default-src 'none'; style-src 'unsafe-inline'; sandbox"

	// imageCache keeps a digest address immutable forever.
	imageCache = "public, max-age=31536000, immutable"

	maxSupportURLLength = 2048
)

// Handler serves the installation's branding to everyone and changes it for installation administrators.
type Handler struct {
	pool *pgxpool.Pool
}

// NewHandler serves branding from the given pool. It starts nothing.
func NewHandler(pool *pgxpool.Pool) *Handler {
	return &Handler{pool: pool}
}

// ApplicationName returns the configured application name, or an empty string when the product default applies.
func ApplicationName(ctx context.Context, source database.Source) (string, error) {
	var name *string

	err := source.QueryRow(ctx, "SELECT application_name FROM branding WHERE singleton").Scan(&name)

	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("read branding: %w", err)
	}

	if name == nil {
		return "", nil
	}

	return strings.TrimSpace(*name), nil
}

// authorize allows only a signed-in installation administrator to change branding.
func (handler *Handler) authorize(ctx context.Context) error {
	if !access.Current(ctx).Administrator {
		return fault.Forbidden("Only an installation administrator can change branding.")
	}

	return nil
}

func imageAddress(digest string) string {
	return imagePath + digest
}

func loadBranding(ctx context.Context, source database.Source) (generated.Branding, error) {
	const statement = `
		SELECT revision, application_name, short_name, accent_light, accent_dark, support_url, support_label,
			sign_in_message
		FROM branding WHERE singleton`

	var (
		item            generated.Branding
		applicationName *string
		shortName       *string
		accentLight     *string
		accentDark      *string
		supportURL      *string
		supportLabel    *string
		signInMessage   *string
	)

	err := source.QueryRow(ctx, statement).Scan(
		&item.Revision, &applicationName, &shortName, &accentLight, &accentDark, &supportURL, &supportLabel,
		&signInMessage,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		item.Revision = 1
	} else if err != nil {
		return generated.Branding{}, fmt.Errorf("read branding: %w", err)
	}

	item.ApplicationName = applicationName
	item.ShortName = shortName
	item.AccentLight = accentLight
	item.AccentDark = accentDark
	item.SupportURL = supportURL
	item.SupportLabel = supportLabel
	item.SignInMessage = signInMessage

	images, err := loadImages(ctx, source)

	if err != nil {
		return generated.Branding{}, err
	}

	for _, image := range images {
		placeImage(&item, image)
	}

	return item, nil
}

type storedImageRow struct {
	kind        generated.BrandingImageKind
	contentType generated.BrandingImageContentType
	digest      string
	width       int
	height      int
}

func loadImages(ctx context.Context, source database.Source) ([]storedImageRow, error) {
	const statement = `SELECT kind, digest, content_type, width, height FROM branding_images ORDER BY kind`

	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("read branding images: %w", err)
	}

	defer rows.Close()

	var images []storedImageRow

	for rows.Next() {
		var image storedImageRow
		var kind, contentType string

		if err := rows.Scan(&kind, &image.digest, &contentType, &image.width, &image.height); err != nil {
			return nil, fmt.Errorf("read branding image: %w", err)
		}

		image.kind = generated.BrandingImageKind(kind)
		image.contentType = generated.BrandingImageContentType(contentType)
		images = append(images, image)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read branding images: %w", err)
	}

	return images, nil
}

func placeImage(item *generated.Branding, image storedImageRow) {
	described := &generated.BrandingImage{
		Digest:      image.digest,
		ContentType: image.contentType,
		Width:       image.width,
		Height:      image.height,
		URL:         imageAddress(image.digest),
	}

	switch image.kind {
	case generated.LogoLight:
		item.LogoLight = described
	case generated.LogoDark:
		item.LogoDark = described
	case generated.Mark:
		item.Mark = described
	case generated.Favicon:
		item.Favicon = described
	}
}

type brandingFields struct {
	applicationName *string
	shortName       *string
	accentLight     *string
	accentDark      *string
	supportURL      *string
	supportLabel    *string
	signInMessage   *string
}

func trimmedField(value *string, maximum int, allowNewlines bool) (*string, error) {
	if value == nil {
		return nil, nil
	}

	trimmed := strings.TrimSpace(*value)

	if trimmed == "" {
		return nil, nil
	}

	if len([]rune(trimmed)) > maximum {
		return nil, fault.Invalid("A branding text is longer than the contract allows.")
	}

	for _, symbol := range trimmed {
		if symbol == '\n' || symbol == '\t' {
			if allowNewlines {
				continue
			}

			return nil, fault.Invalid("A branding text contains a control character.")
		}

		if unicode.IsControl(symbol) {
			return nil, fault.Invalid("A branding text contains a control character.")
		}
	}

	return &trimmed, nil
}

func accentField(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}

	trimmed := strings.ToLower(strings.TrimSpace(*value))

	if trimmed == "" {
		return nil, nil
	}

	if len(trimmed) != 7 || trimmed[0] != '#' {
		return nil, fault.Invalid("An accent colour is written as a six-digit hexadecimal colour such as #007fff.")
	}

	if _, err := strconv.ParseUint(trimmed[1:], 16, 32); err != nil {
		return nil, fault.Invalid("An accent colour is written as a six-digit hexadecimal colour such as #007fff.")
	}

	return &trimmed, nil
}

func supportField(value *string) (*string, error) {
	trimmed, err := trimmedField(value, maxSupportURLLength, false)

	if err != nil || trimmed == nil {
		return trimmed, err
	}

	parsed, err := url.Parse(*trimmed)

	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || strings.ContainsAny(*trimmed, " \t\r\n") {
		return nil, fault.Invalid("The support link must be an HTTP or HTTPS address without a user or password.")
	}

	return trimmed, nil
}

func validateFields(body generated.BrandingPut) (brandingFields, error) {
	var fields brandingFields
	var err error

	if fields.applicationName, err = trimmedField(body.ApplicationName, 80, false); err != nil {
		return fields, err
	}

	if fields.shortName, err = trimmedField(body.ShortName, 40, false); err != nil {
		return fields, err
	}

	if fields.accentLight, err = accentField(body.AccentLight); err != nil {
		return fields, err
	}

	if fields.accentDark, err = accentField(body.AccentDark); err != nil {
		return fields, err
	}

	if fields.supportURL, err = supportField(body.SupportURL); err != nil {
		return fields, err
	}

	if fields.supportLabel, err = trimmedField(body.SupportLabel, 80, false); err != nil {
		return fields, err
	}

	if fields.signInMessage, err = trimmedField(body.SignInMessage, 500, true); err != nil {
		return fields, err
	}

	return fields, nil
}

// GetBranding serves the installation's public branding.
func (handler *Handler) GetBranding(w http.ResponseWriter, r *http.Request) {
	item, err := loadBranding(r.Context(), handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusOK, item)
}

// SetBranding replaces the text and colour fields of the branding.
func (handler *Handler) SetBranding(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := handler.authorize(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.BrandingPut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	fields, err := validateFields(body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	const statement = `
		UPDATE branding SET revision = revision + 1, application_name = $2, short_name = $3, accent_light = $4,
			accent_dark = $5, support_url = $6, support_label = $7, sign_in_message = $8, updated_at = now(),
			author_kind = $9, author_id = $10, author_name = $11
		WHERE singleton AND revision = $1`

	author := access.Current(ctx)

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(
			ctx, statement, body.Revision, fields.applicationName, fields.shortName, fields.accentLight,
			fields.accentDark, fields.supportURL, fields.supportLabel, fields.signInMessage, author.Kind,
			author.Identifier(), author.Name,
		)

		if err != nil {
			return fmt.Errorf("store branding: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return fault.Conflict(
				"branding_changed", "Somebody has changed the branding since you read it. Read it again.",
			)
		}

		details := map[string]any{
			"revision": body.Revision + 1, "applicationName": fields.applicationName, "shortName": fields.shortName,
			"accentLight": fields.accentLight, "accentDark": fields.accentDark, "supportUrl": fields.supportURL,
			"supportLabel": fields.supportLabel, "signInMessage": fields.signInMessage,
		}

		return audit.Write(ctx, tx, audit.Record{Action: "branding.updated", Kind: "branding", Details: details})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondBranding(w, r)
}

// ResetBranding restores every field to the product default and removes every image.
func (handler *Handler) ResetBranding(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := handler.authorize(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	author := access.Current(ctx)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const statement = `
			UPDATE branding SET revision = revision + 1, application_name = NULL, short_name = NULL,
				accent_light = NULL, accent_dark = NULL, support_url = NULL, support_label = NULL,
				sign_in_message = NULL, updated_at = now(), author_kind = $1, author_id = $2, author_name = $3
			RETURNING revision`

		var revision int

		if err := tx.QueryRow(ctx, statement, author.Kind, author.Identifier(), author.Name).Scan(&revision); err != nil {
			return fmt.Errorf("reset branding: %w", err)
		}

		if _, err := tx.Exec(ctx, "DELETE FROM branding_images"); err != nil {
			return fmt.Errorf("clear branding images: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "branding.reset", Kind: "branding", Details: map[string]any{"revision": revision},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondBranding(w, r)
}

// UploadBrandingImage stores an image for one slot after checking its content.
func (handler *Handler) UploadBrandingImage(w http.ResponseWriter, r *http.Request, kind generated.BrandingImageKind) {
	ctx := r.Context()

	if err := handler.authorize(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	content, err := io.ReadAll(io.LimitReader(r.Body, maxImageBytes+1))

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read branding image: %w", err))

		return
	}

	if len(content) > maxImageBytes {
		httpapi.Fail(w, r, tooLargeImage())

		return
	}

	image, err := inspectImage(content)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	const store = `
		INSERT INTO branding_images (kind, digest, content_type, width, height, bytes, content, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now())
		ON CONFLICT (kind) DO UPDATE SET digest = EXCLUDED.digest, content_type = EXCLUDED.content_type,
			width = EXCLUDED.width, height = EXCLUDED.height, bytes = EXCLUDED.bytes, content = EXCLUDED.content,
			updated_at = now()`

	const bump = `
		UPDATE branding SET revision = revision + 1, updated_at = now(), author_kind = $1, author_id = $2,
			author_name = $3
		RETURNING revision`

	author := access.Current(ctx)

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(
			ctx, store, string(kind), image.digest, image.contentType, image.width, image.height, len(image.content),
			image.content,
		); err != nil {
			return fmt.Errorf("store branding image: %w", err)
		}

		var revision int

		if err := tx.QueryRow(ctx, bump, author.Kind, author.Identifier(), author.Name).Scan(&revision); err != nil {
			return fmt.Errorf("record branding image: %w", err)
		}

		details := map[string]any{
			"kind": kind, "digest": image.digest, "contentType": image.contentType, "width": image.width,
			"height": image.height, "bytes": len(image.content), "revision": revision,
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "branding.image_uploaded", Kind: "branding", Details: details,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondBranding(w, r)
}

// RemoveBrandingImage deletes the image of one slot and returns that slot to the product default.
func (handler *Handler) RemoveBrandingImage(w http.ResponseWriter, r *http.Request, kind generated.BrandingImageKind) {
	ctx := r.Context()

	if err := handler.authorize(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	const bump = `
		UPDATE branding SET revision = revision + 1, updated_at = now(), author_kind = $1, author_id = $2,
			author_name = $3
		RETURNING revision`

	author := access.Current(ctx)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM branding_images WHERE kind = $1", string(kind))

		if err != nil {
			return fmt.Errorf("remove branding image: %w", err)
		}

		var revision int

		if err := tx.QueryRow(ctx, bump, author.Kind, author.Identifier(), author.Name).Scan(&revision); err != nil {
			return fmt.Errorf("record branding image removal: %w", err)
		}

		details := map[string]any{"kind": kind, "removed": tag.RowsAffected() > 0, "revision": revision}

		return audit.Write(ctx, tx, audit.Record{
			Action: "branding.image_removed", Kind: "branding", Details: details,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondBranding(w, r)
}

// GetBrandingImage serves an image by the digest of its content. The address is public and immutable.
func (handler *Handler) GetBrandingImage(w http.ResponseWriter, r *http.Request, digest string) {
	const statement = "SELECT content_type, content FROM branding_images WHERE digest = $1 LIMIT 1"

	var contentType string
	var content []byte

	err := handler.pool.QueryRow(r.Context(), statement, digest).Scan(&contentType, &content)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("branding image"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read branding image: %w", err))

		return
	}

	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Length", strconv.Itoa(len(content)))
	header.Set("Cache-Control", imageCache)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", imagePolicy)
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("ETag", `"`+digest+`"`)

	w.WriteHeader(http.StatusOK)

	_, _ = w.Write(content)
}

func (handler *Handler) respondBranding(w http.ResponseWriter, r *http.Request) {
	item, err := loadBranding(r.Context(), handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusOK, item)
}
