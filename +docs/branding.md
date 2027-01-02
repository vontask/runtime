# Branding

Branding is the identity that an installation shows to everyone who reaches it. It is separate from themes and
packages: a fresh installation has no theme or plugin, and branding still names the shell, sign-in page, setup page,
document title, favicon, and the issuer of new authenticator enrolments.

## Storage and API

`internal/control/branding` owns the settings and images. Both live in PostgreSQL (`branding` and `branding_images`,
migrations 00230 and 00231) so every server serves the same identity and no writable directory is required.

- `GET /branding` is public because the sign-in and setup pages need it. It returns only the branding fields and image
  addresses. An absent field means the product default applies: `Vontask Runtime`, short name `Runtime` when the
  application name is unset, and azure `#007fff` for both accents.
- `PUT /branding` replaces the text and colour fields. `revision` is required and a stale one fails with
  `branding_changed`. Absent or null fields clear to the product default. Images keep their slots.
- `POST /branding/reset` clears every field and removes every image.
- `PUT /branding/images/{kind}` accepts `logoLight`, `logoDark`, `mark`, or `favicon`, as `application/octet-stream`.
- `DELETE /branding/images/{kind}` removes one image.
- `GET /branding/image/{digest}` serves an image by the SHA-256 digest of its content. It is public, cached
  immutably, sent with `X-Content-Type-Options: nosniff` and the policy
  `default-src 'none'; style-src 'unsafe-inline'; sandbox`.

Every change requires a signed-in installation administrator (the same `Administrator` flag as updates and identity
providers). Each change writes an audit record in the same transaction: `branding.updated`, `branding.reset`,
`branding.image_uploaded`, or `branding.image_removed`. A failed audit write rolls the change back.

## Images

Images are recognised by content: PNG, WebP, SVG, or ICO, at most 512 KiB and at most 2048 pixels on each side.
ICO entries are at most 256 pixels. SVG is parsed with a strict XML reader and refused when it contains a document type
declaration, a script or active element (`script`, `foreignObject`, `iframe`, `object`, `embed`, handler or animation
elements), an event-handler attribute, a non-fragment reference in `href`, `src`, or `xml:base`, or a style that
imports or fetches anything outside a local fragment. The content security policy on the image response is the second
barrier for a browser that opens the image directly.

The dashboard uses an image only as `<img>` or the icon link, so SVG never runs a script in the page. When a branding
image fails to load, `BrandMark` and `BrandLogo` fall back to the built-in mark.

## Accent tokens

`web/src/features/branding/tokens.ts` derives all accent tokens for both themes from the chosen colours and applies
them as inline custom properties on the document root, which outranks product defaults in `web/src/styles/index.css`
and later theme tokens. Tokens are `--azure`, `--mark`, `--action`, `--action-hover`, `--on-action`, `--here`,
`--here-wash`, and `--ansi-blue`. Buttons keep the chosen colour under white text where that is
readable and under near-black text otherwise, as for azure, and darken only the few tones that suit neither; links and highlights are moved just enough to keep at least 4.5:1 contrast against the
theme surfaces and the subtle wash. The derivation reports when it adjusted the chosen colour so the dashboard can
say so. Without a custom accent for a theme, no inline tokens are set and the style sheet defaults remain.

## Dashboard and flash of identity

`web/src/features/branding` holds the settings screen at **Settings**, **Branding**, its live light and dark previews of
the shell and sign-in page, colour feedback, and image picker and drop cards. `BrandingProvider` waits for the public
branding and falls back to the product defaults when the request fails, so the default identity does not flash before
the configured one. `web/public/branding.js` is a separate same-origin script, allowed by the existing content security
policy, that sets the browser tab title and favicon before the application mounts. No inline script or relaxed policy
is needed.

## Command line

`runtime branding get`, `set`, `upload <kind> <file>`, `remove <kind>`, `reset`, and `download <digest>` cover the
endpoints. `set` changes only the named flags and keeps the rest; an empty value clears that field.

## Tests

- `internal/control/branding/image_test.go`: format recognition, dimensions, content size, and every SVG refusal case.
- `internal/control/branding/branding_test.go`: public read, defaults, optimistic version, reset, permission, audit,
  images and their response headers, several servers, and the authenticator issuer.
- `internal/command/branding_test.go` and `internal/command/command_test.go`: every branding command against the
  contract.
- `web/tests/unit/branding.test.ts`: colour derivation, WCAG AA contrast in both themes, adjustment messages, and
  defaults.
- `web/tests/visual/branding-screens.ts` with `screens.spec.ts`: the branding screen and its accessibility check.
