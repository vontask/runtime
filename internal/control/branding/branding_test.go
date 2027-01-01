package branding_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
)

func pointer(value string) *string {
	return &value
}

func decodeJSON(content []byte, target any) error {
	return json.Unmarshal(content, target)
}

func raw(
	t *testing.T, caller *controltest.Caller, method string, path string, contentType string, content []byte,
) controltest.Response {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), method, caller.URL+"/api/v1"+path, bytes.NewReader(content))

	if err != nil {
		t.Fatal(err)
	}

	caller.Authorise(request)

	request.Header.Set("Content-Type", contentType)

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return controltest.Response{Status: response.StatusCode, Header: response.Header, Body: body}
}

func pngBytes(t *testing.T) []byte {
	t.Helper()

	canvas := image.NewRGBA(image.Rect(0, 0, 32, 32))

	canvas.Set(0, 0, color.RGBA{R: 0, G: 127, B: 255, A: 255})

	var buffer bytes.Buffer

	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatal(err)
	}

	return buffer.Bytes()
}

func auditCount(t *testing.T, pool *pgxpool.Pool, action string, outcome string) int {
	t.Helper()

	var count int

	err := pool.QueryRow(
		t.Context(),
		"SELECT count(*) FROM audits WHERE resource_kind = 'branding' AND action = $1 AND outcome = $2",
		action, outcome,
	).Scan(&count)

	if err != nil {
		t.Fatal(err)
	}

	return count
}

func nonAdministrator(t *testing.T, control *controltest.Control) *controltest.Caller {
	t.Helper()

	hash, err := identity.Hash(context.Background(), controltest.Password)

	if err != nil {
		t.Fatal(err)
	}

	id, err := uuid.NewV7()

	if err != nil {
		t.Fatal(err)
	}

	_, err = control.Pool.Exec(
		t.Context(),
		`INSERT INTO users (id, email, name, password_hash, administrator) VALUES ($1, $2, $3, $4, false)`,
		id, "person@example.com", "Person", hash,
	)

	if err != nil {
		t.Fatal(err)
	}

	return control.Enter(t, "person@example.com")
}

func TestBrandingIsPublicAndChangesHaveAVersionAndAnAuditRecord(t *testing.T) {
	control := controltest.Start(t)
	anonymous := control.Anonymous()
	initial := controltest.Expect[generated.Branding](t, anonymous, http.StatusOK, http.MethodGet, "/branding", nil)

	if initial.Revision != 1 || initial.ApplicationName != nil || initial.Mark != nil || initial.AccentLight != nil {
		t.Fatalf("defaults: %+v", initial)
	}

	admin := control.Setup(t)
	person := nonAdministrator(t, control)

	body := generated.BrandingPut{
		Revision: 1, ApplicationName: pointer("  Acme Cloud  "), ShortName: pointer("Acme"),
		AccentLight: pointer("#0055CC"), AccentDark: pointer("#66aaff"),
		SupportURL: pointer("https://support.example.com/help"), SupportLabel: pointer("Contact support"),
		SignInMessage: pointer("Use your work account.\nAsk an administrator for access."),
	}

	controltest.Refuse(t, person, "forbidden", http.MethodPut, "/branding", body)
	controltest.Refuse(t, anonymous, "unauthenticated", http.MethodPut, "/branding", body)
	controltest.Refuse(t, person, "forbidden", http.MethodPost, "/branding/reset", nil)

	updated := controltest.Expect[generated.Branding](t, admin, http.StatusOK, http.MethodPut, "/branding", body)

	if updated.Revision != 2 || updated.ApplicationName == nil || *updated.ApplicationName != "Acme Cloud" ||
		updated.ShortName == nil || *updated.ShortName != "Acme" || updated.AccentLight == nil ||
		*updated.AccentLight != "#0055cc" || updated.AccentDark == nil || *updated.AccentDark != "#66aaff" ||
		updated.SupportURL == nil || *updated.SupportURL != "https://support.example.com/help" ||
		updated.SignInMessage == nil || !strings.Contains(*updated.SignInMessage, "\n") {
		t.Fatalf("updated: %+v", updated)
	}

	if count := auditCount(t, control.Pool, "branding.updated", "succeeded"); count != 1 {
		t.Fatalf("successful update audits: %d", count)
	}

	if count := auditCount(t, control.Pool, "branding.updated", "denied"); count < 1 {
		t.Fatalf("denied update audits: %d", count)
	}

	controltest.Refuse(t, admin, "branding_changed", http.MethodPut, "/branding", body)
	controltest.Refuse(t, admin, "invalid_request", http.MethodPut, "/branding",
		generated.BrandingPut{Revision: 2, SupportURL: pointer("javascript:alert(1)")})
	controltest.Refuse(t, admin, "invalid_request", http.MethodPut, "/branding",
		generated.BrandingPut{Revision: 2, AccentLight: pointer("#12345")})

	second := controltest.Join(t, control)
	visible := controltest.Expect[generated.Branding](
		t, second.Anonymous(), http.StatusOK, http.MethodGet, "/branding", nil,
	)

	if visible.Revision != 2 || visible.ApplicationName == nil || *visible.ApplicationName != "Acme Cloud" {
		t.Fatalf("second server: %+v", visible)
	}

	cleared := controltest.Expect[generated.Branding](
		t, admin, http.StatusOK, http.MethodPut, "/branding", generated.BrandingPut{Revision: 2},
	)

	if cleared.Revision != 3 || cleared.ApplicationName != nil || cleared.ShortName != nil ||
		cleared.AccentLight != nil || cleared.AccentDark != nil || cleared.SupportURL != nil ||
		cleared.SupportLabel != nil || cleared.SignInMessage != nil {
		t.Fatalf("cleared: %+v", cleared)
	}

	reset := controltest.Expect[generated.Branding](t, admin, http.StatusOK, http.MethodPost, "/branding/reset", nil)

	if reset.Revision != 4 || reset.ApplicationName != nil || reset.ShortName != nil || reset.AccentLight != nil ||
		reset.SupportURL != nil || reset.SignInMessage != nil {
		t.Fatalf("reset: %+v", reset)
	}

	if count := auditCount(t, control.Pool, "branding.reset", "succeeded"); count != 1 {
		t.Fatalf("reset audits: %d", count)
	}
}

func TestBrandingImagesAreCheckedStoredAndServedSafely(t *testing.T) {
	control := controltest.Start(t)
	admin := control.Setup(t)
	anonymous := control.Anonymous()
	person := nonAdministrator(t, control)

	content := pngBytes(t)
	digest := sha256.Sum256(content)

	controltest.Refuse(t, person, "forbidden", http.MethodPut, "/branding/images/mark", nil)
	controltest.Refuse(t, anonymous, "unauthenticated", http.MethodPut, "/branding/images/mark", nil)

	response := raw(t, admin, http.MethodPut, "/branding/images/mark", "image/svg+xml", content)

	if response.Status != http.StatusOK {
		t.Fatalf("upload: %d %s", response.Status, response.Body)
	}

	var uploaded generated.Branding
	if err := decodeJSON(response.Body, &uploaded); err != nil {
		t.Fatal(err)
	}

	if uploaded.Mark == nil || uploaded.Mark.Digest != hex.EncodeToString(digest[:]) ||
		uploaded.Mark.ContentType != generated.ImagePng || uploaded.Mark.Width != 32 || uploaded.Mark.Height != 32 ||
		uploaded.Mark.URL != "/api/v1/branding/image/"+uploaded.Mark.Digest {
		t.Fatalf("uploaded: %+v", uploaded.Mark)
	}

	if count := auditCount(t, control.Pool, "branding.image_uploaded", "succeeded"); count != 1 {
		t.Fatalf("upload audits: %d", count)
	}

	served := raw(t, anonymous, http.MethodGet, "/branding/image/"+uploaded.Mark.Digest, "application/octet-stream", nil)

	if served.Status != http.StatusOK || !bytes.Equal(served.Body, content) {
		t.Fatalf("served: %d with %d bytes", served.Status, len(served.Body))
	}

	if served.Header.Get("Content-Type") != "image/png" ||
		served.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		served.Header.Get("X-Content-Type-Options") != "nosniff" ||
		served.Header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; sandbox" {
		t.Fatalf("headers: %v", served.Header)
	}

	refused := raw(t, admin, http.MethodPut, "/branding/images/favicon", "image/svg+xml",
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" onload="alert(1)"/>`))

	if refused.Status != http.StatusUnprocessableEntity || !strings.Contains(string(refused.Body), "branding_image_refused") {
		t.Fatalf("unsafe svg: %d %s", refused.Status, refused.Body)
	}

	tooLarge := raw(t, admin, http.MethodPut, "/branding/images/favicon", "image/png",
		bytes.Repeat([]byte{1}, (512<<10)+1))

	if tooLarge.Status != http.StatusRequestEntityTooLarge ||
		!strings.Contains(string(tooLarge.Body), "branding_image_too_large") {
		t.Fatalf("large image: %d %s", tooLarge.Status, tooLarge.Body)
	}

	current := controltest.Expect[generated.Branding](t, anonymous, http.StatusOK, http.MethodGet, "/branding", nil)

	if current.Mark == nil || current.Favicon != nil || current.Revision != 2 {
		t.Fatalf("after refusals: %+v", current)
	}

	removed := controltest.Expect[generated.Branding](
		t, admin, http.StatusOK, http.MethodDelete, "/branding/images/mark", nil,
	)

	if removed.Mark != nil || removed.Revision != 3 {
		t.Fatalf("removed: %+v", removed)
	}

	missing := raw(t, anonymous, http.MethodGet, "/branding/image/"+uploaded.Mark.Digest, "application/octet-stream", nil)

	if missing.Status != http.StatusNotFound || !strings.Contains(string(missing.Body), "not_found") {
		t.Fatalf("removed image: %d %s", missing.Status, missing.Body)
	}

	if count := auditCount(t, control.Pool, "branding.image_removed", "succeeded"); count != 1 {
		t.Fatalf("removal audits: %d", count)
	}

	controltest.Expect[generated.Branding](t, admin, http.StatusOK, http.MethodPost, "/branding/reset", nil)

	resetMissing := raw(t, anonymous, http.MethodGet, "/branding/image/"+hex.EncodeToString(digest[:]), "application/octet-stream", nil)

	if resetMissing.Status != http.StatusNotFound {
		t.Fatalf("image survived reset: %d", resetMissing.Status)
	}
}

func TestSecondFactorIssuerFollowsTheApplicationName(t *testing.T) {
	control := controltest.Start(t)
	admin := control.Setup(t)

	controltest.Expect[generated.Branding](t, admin, http.StatusOK, http.MethodPut, "/branding",
		generated.BrandingPut{Revision: 1, ApplicationName: pointer("Acme Cloud")})

	setup := controltest.Expect[generated.SecondFactorSetup](
		t, admin, http.StatusCreated, http.MethodPost, "/me/second-factors",
		map[string]any{"kind": "totp", "name": "Phone"},
	)

	if setup.URI == nil || !strings.Contains(*setup.URI, "issuer=Acme+Cloud") ||
		!strings.Contains(*setup.URI, "Acme%20Cloud") {
		t.Fatalf("issuer address: %v", setup.URI)
	}
}
