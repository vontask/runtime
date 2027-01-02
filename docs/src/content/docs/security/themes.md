---
title: Themes
description: Installing, previewing, creating, and safely recovering from dashboard themes.
status: experimental
sidebar:
    order: 10
---

Themes are experimental. They are installed extension packages, the extension interface `v0alpha1` carries no
compatibility guarantee, and a theme may stop working after a Runtime update. Runtime behaves exactly as before when
no theme is installed.

A theme changes the look of the dashboard for everyone on one installation: its light and dark colour tokens and an
optional style sheet with local images and fonts. A theme cannot run scripts or load remote resources. One theme is
active at a time, and **Settings**, **Extension packages** is where an installation administrator manages themes and other
extension packages.

## Order of precedence

Colours reach the dashboard in a fixed order. Product defaults come first, an active theme replaces them, and a
branding accent chosen under **Settings**, **Branding** still takes priority over a theme accent. A theme that fails to
load, or is removed, leaves the product defaults in place.

## Install and activate a theme

1. Open **Settings**, then **Extension packages**, and choose **Install package**.
2. Choose a `.vrpkg` archive or drop it on the dialog. Runtime inspects it before installing anything. Check the
   theme's name, version, publisher, digest and signature, and any problem that prevents installation.
3. Continue to confirmation and choose **Install package**. Installing does not activate the theme.
4. Open the **Themes** tab. Each card previews the theme's light and dark tokens, and its packaged preview image when
   it has one.
5. Choose **Activate** to make the theme active for the installation, or **Try it** to preview it only in your browser.

The command line offers the same package and theme operations. Inspect and install an archive first; installation does
not activate it either:

```cli
runtime extension inspect aurora-1.0.0.vrpkg
```

```cli
runtime extension install aurora-1.0.0.vrpkg
```

Then list the installed theme versions, using the version identifier that the list shows:

```cli
runtime extension themes list
```

```cli
runtime extension themes activate <version-id>
```

Activation carries the revision of the extension settings that the command read. Pass `--revision` with the value you
read earlier when you want the change to fail if somebody else has changed the settings since then.

## Try a theme without activating it

**Try it** applies a theme only in your browser. A bar at the top of the dashboard says which theme you are trying and
when the preview ends. A preview lasts at most thirty minutes, ends when you sign out, and offers **Keep theme** to
activate it for the installation or **End preview** to return to what was active before. Other people never see your
preview. Choosing **End try** on the card ends a preview as well.

There is no command-line preview, because a preview belongs to one browser session. Preview is disabled while safe
mode is on.

To stop an active theme for everyone, choose **Deactivate** in the **Themes** tab, or run the command. The product
defaults apply again immediately, and the theme stays installed so you can activate it later.

```cli
runtime extension themes deactivate
```

## Export a theme

Choose **Export** on any installed theme card to download its `.vrpkg` archive, or write it to a file from the command
line. You can keep the archive as a backup or inspect it before installing it on another installation. A custom theme
created in the dashboard can be exported in the same way.

```cli
runtime extension themes export <version-id> --file aurora-1.0.0.vrpkg
```

## Create a custom theme

Open the **Theme editor** tab to edit the custom theme, `local/custom-theme`. No previous version is needed; the editor
starts from the product defaults, and **Reset to product defaults** discards your draft changes.

- **Tokens** are the colour values for the light and dark modes. Each has a colour picker and a text field that accepts
  any CSS colour the browser understands.
- **Contrast feedback** shows the WCAG contrast ratio for body text, soft and muted text, button labels, links, and rail
  text in each mode, and marks every pair that falls below the AA threshold of 4.5 to 1 for ordinary text or 3 to 1
  for large text and interface parts.
- **Stylesheet** is optional CSS for the theme. `@import` is refused, and every URL must be a local file of the package
  or an allowed data URL for an image or font. The server validates the style sheet as you type and reports problems by
  line number. The live preview uses the style sheet only after the server accepts it.
- **Live preview** applies your unsaved draft only in your browser, with a bar that offers **Stop preview**. Nobody else
  sees the draft until you save and activate it.
- **Save as new version** stores an immutable new version of the custom theme. Saving does not activate it. Open the
  **Themes** tab to try or activate the saved version.

The command line creates the same custom theme version from a stylesheet file and an optional JSON file holding
`light` and `dark` token maps. Omitted token maps and CSS are carried over from the previous custom version:

```cli
runtime extension themes custom brand.css --tokens brand-tokens.json
```

## Recover with safe mode

If a theme makes the dashboard difficult or impossible to use, add `?safe-mode=1` to the address in your browser, for
example `https://runtime.example/tidewater/settings/extensions?safe-mode=1`. Safe mode works on every address,
including the sign-in page, and stays on while you move around that tab. Pressing Alt and Shift and S enters safe mode
from any dashboard page.

In safe mode the dashboard loads neither a theme nor any plugin, and uses its own styles. A bar across the top explains
that safe mode is on and offers **Extension settings** to reach the management screens and **Leave safe mode** to
return. A theme cannot style or hide this bar because the theme is never loaded in safe mode. On the sign-in, setup,
and reset pages, follow **Open safe mode** beside the form; account holders can also open it from the account menu in
the top corner of the dashboard. Then deactivate the theme under **Settings**, **Extension packages**, **Themes**.

Administrators and server operators have recovery paths that do not depend on the dashboard at all. They are
described under [Recovering extensions](/docs/runtime/security/plugins#recovering-extensions).

## Command line and API

The same theme endpoints are available to installation administrators. Reading the active theme is public because the
dashboard needs it before the first paint; it answers `204 No Content` when no theme is active or extensions are off:

```api
GET /api/v1/extensions/theme/active
```

The remaining theme operations require an installation administrator session. Activation and deactivation carry the
revision of the extension settings that was read, so two administrators cannot silently overwrite each other:

```api
POST /api/v1/extensions/themes/{versionId}/activate
```

```api
DELETE /api/v1/extensions/themes/active?revision=7
```

Creating a custom theme version, validating CSS without saving, and exporting an installed version use these endpoints:

```api
POST /api/v1/extensions/themes/custom
```

```api
POST /api/v1/extensions/themes/validate
```

```api
GET /api/v1/extensions/themes/{versionId}/export
```

Every theme change writes an audit record. Validation changes nothing and records only the outcome and the number of
problems, never the style sheet text.

## Related pages

- [Branding](/docs/runtime/security/branding) sets the installation name, colours, and images that a theme does not
  replace.
- [Plugins and packages](/docs/runtime/security/plugins) covers package installation, publisher keys, and extension
  recovery.
- [Extension packages](/docs/runtime/reference/extension-packages) describes the manifest that a theme package
  contains.
