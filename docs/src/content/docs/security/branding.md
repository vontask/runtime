---
title: Branding
description: Naming an installation, choosing its colours and images, and linking to your own support pages.
status: available
sidebar:
    order: 9
---

Branding changes how Runtime presents itself to the people who use your installation. It applies to the whole
installation, including the sign-in page, so you can show your organisation's name and support details instead of the
product name. Everything is optional: an empty field uses the product default.

Open **Settings**, then **Branding**, as an installation administrator. The screen shows the application shell and the
sign-in page in both themes as you edit, before you save anything.

## Names and messages

- **Application name** appears in the shell, on the sign-in and setup pages, in the browser title, and as the issuer
  of new authenticator enrolments. Existing authenticator enrolments keep working.
- **Short name** is used in tight spaces such as the icon rail. When it is empty, the application name is used.
- **Support link** and **Support link label** add a link beside the sign-in and setup forms. The address must use
  HTTP or HTTPS.
- **Sign-in message** is plain text shown above the sign-in form, such as a notice for people joining from a new
  identity provider. Line breaks are kept, and HTML is never interpreted.

Branding is separate from [themes](/docs/runtime/security/themes). A theme supplies its own colours, but a light or
dark accent chosen here still takes priority over the theme's accent, so your organisation's colour remains in use
whichever theme is active.

## Colours

The light and dark themes each have their own accent colour. Product defaults are near-black surfaces with azure
`#007fff` accents. When you choose a colour, Runtime derives hover, subtle, and foreground tones from it so that text
meets WCAG AA contrast in that theme. If the colour has to be adjusted for contrast, the screen says which tone was
changed. **Use default** returns a theme to the product accent.

## Images

You can upload a logo for light backgrounds, a logo for dark backgrounds, a square mark, and a favicon. Drag a file
onto its card or choose one. Runtime recognises images by their content, not their file name: PNG, WebP, SVG, and ICO
are accepted up to 512 KiB and 2048 pixels on each side.

Serving the images at an address that includes their content digest allows browsers to cache them for a year. Each
response also carries a content security policy that stops scripts, and SVG images that contain scripts, event
handlers, foreign objects, or external references are refused when uploaded. If a branding image cannot be loaded,
Runtime shows its built-in mark instead.

## Command line and API

The same settings are available through the command line for an installation administrator:

```cli
runtime branding get
```

```cli
runtime branding set --application-name "Northwind Cloud" --short-name Northwind --accent-light "#0055cc" --accent-dark "#66aaff" --support-url https://support.example.com --support-label "Contact support"
```

```cli
runtime branding upload logoLight logo-light.png
```

```cli
runtime branding set --sign-in-message "Use your company account to continue."
```

```cli
runtime branding remove logoLight
```

```cli
runtime branding reset
```

```cli
runtime branding download <digest> --file logo-light.png
```

`set` changes only the flags you name; a flag with an empty value clears that field. Uploads accept a file path or
`-` for standard input. Resetting returns every field to the product default and removes every image. `get` shows
the current fields, revision, and image digests, and `download` retrieves an image by its digest.

The API exposes the same operations. Reading branding is public because the sign-in page needs it:

```api
GET /api/v1/branding
```

Changes require a signed-in installation administrator. The update carries the revision that was read, so two people
editing at once do not silently overwrite each other:

```api
PUT /api/v1/branding
Content-Type: application/json

{
  "revision": 1,
  "applicationName": "Northwind Cloud",
  "accentLight": "#0055cc"
}
```
