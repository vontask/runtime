---
title: Plugins and packages
description: Installing extension packages, trusting publishers, activating plugins in a workspace, and recovering from a faulty extension.
status: experimental
sidebar:
    order: 11
---

Extensions are experimental. Every extension interface, package, and SDK uses the API version `v0alpha1`, which carries
no compatibility guarantee, and a package may stop working after a Runtime update. Runtime behaves exactly as it does
without extensions when none is installed or when extensions are switched off.

An extension arrives as one package that adds a theme or a plugin to one installation. A theme changes the dashboard's
appearance; see [Themes](/docs/runtime/security/themes). A plugin can add a WebAssembly backend, dashboard pages and
panels, or both. Packages are installed for the whole installation by an installation administrator, and a plugin is
then activated in a workspace by someone who may manage that workspace.

## Install a package

Open **Settings**, then **Extension packages**, and choose **Install package**. Choose a `.vrpkg` archive or
drop it on the dialog. Runtime inspects the archive before installing anything and shows:

- the package name, identity, kind, version, publisher, and description;
- its SHA-256 digest and whether it carries an Ed25519 signature that a trusted key vouches for;
- whether its Runtime version range and dependencies fit this installation;
- what it requests: Runtime permissions, outbound hosts, events, schedules, storage, and backend limits;
- every problem that prevents installation.

Review the digest, publisher, requests, and problems. Continue to confirmation and choose **Install package**.
Installing makes the version available to the installation; it does not activate a plugin in any workspace or
activate a theme.

The command line performs the same inspection and installation. Both commands require an installation administrator:

```cli
runtime extension inspect acme-server-status-1.2.0.vrpkg
```

```cli
runtime extension install acme-server-status-1.2.0.vrpkg
```

Installation repeats the digest that inspection reported and refuses an archive whose content has changed in between.
Pass `--digest <digest>` to require the value you read earlier. The inspected version is immutable: another archive
with the same package identity and version but a different digest is refused, and a version that was removed cannot
be installed again.

A package can declare dependencies on other packages. Its dependencies must already be installed; Runtime does not fetch
them, and it resolves the highest installed version that satisfies every range. A missing dependency or conflicting
ranges appear as problems during inspection. An update or removal that would break a dependant, an active activation,
or the active theme is refused with the list of things that still use it.

## Publisher keys and unsigned packages

A signed package carries an Ed25519 signature from its publisher's key. Runtime trusts a key for one publisher, matched
by publisher name and key fingerprint, and accepts a package signed by a trusted key without further confirmation.
Trusting a key lets packages for that publisher install and update without the unsigned-package confirmation; it does
not grant a plugin any permission.

To trust a key, ask the publisher for the public key and confirm its fingerprint through a separate channel. Open
**Settings**, **Extension packages**, then **Publisher keys**, choose **Trust a key**, and enter the publisher, an optional
label, and the public key in PKIX PEM or base64 form. In the command line:

```cli
runtime extension publisher-keys add acme --public-key-file acme.pub --label "Acme Pty Ltd"
```

List the keys, including their fingerprints and whether they are revoked, or revoke one:

```cli
runtime extension publisher-keys list
```

```cli
runtime extension publisher-keys remove <key-id>
```

Revoking a key does not uninstall anything that was already installed. Future packages signed with that key are
treated as untrusted and need the explicit confirmation described below. Revocation and installation share one
installation-wide transaction lock, so whichever commits first wins: an installation or package update that commits
after the revocation is refused with `package_blocked` and the unsigned-confirmation blocker unless signatures are
required, when the blocker is `signature_required`. Versions installed while the key was trusted keep working,
including updates between those installed versions and rollbacks to them. With explicit confirmation, a new package
signed by the revoked key can still be installed as unsigned.

An unsigned package, or one signed by a key that is not trusted for its publisher, needs an explicit confirmation for
each installation. The dashboard asks you to acknowledge the signature status before installing. On the command line,
`runtime extension install` reports the package as blocked at inspection until you repeat the command with the
confirmation flag:

```cli
runtime extension install acme-server-status-1.2.0.vrpkg --confirm-unsigned
```

An installation administrator can instead require signatures for the whole installation. Open **Settings**,
**Extension packages**, **Settings** and switch on **Require signed packages**, or change the same setting through the API:

```api
PUT /api/v1/extensions/state
Content-Type: application/json

{
  "revision": 1,
  "signaturesRequired": true
}
```

While signatures are required, unsigned packages and packages signed by an untrusted key are refused, and existing
installations remain until their versions are removed. The dashboard records this switch and every key change in the
audit log. Packages that were installed before a key was revoked keep working.

## Activate a plugin in a workspace

Activation belongs to one workspace and one scope inside it, which may be the workspace root, a group, an application,
or an instance's place in the hierarchy. Installation-wide package and theme management is available in the dashboard
under **Settings**, **Extension packages**. Activations are managed under **Settings**, **Plugins**.

In the dashboard, open **Settings**, then **Plugins**. The page lists **Activated plugins**, and for a person
who may manage the workspace root it also lists **Available plugins**, the installed plugins that are ready to
activate. Choose **Activate** beside a compatible plugin; the button is unavailable for a plugin marked **Incompatible
with this server**. In the **Activate <name>** dialog, choose a **Scope** from the scopes you may manage. The hint
explains that the plugin applies at that scope and everything beneath it in the workspace. The workspace root is shown
as `<workspace> (whole workspace)` and other choices as `<name> (<kind>)`. Choose **Request activation**. The
dashboard opens the activation page and reports that the request is ready to review. Each entry under **Activated
plugins** shows the plugin's name, package identifier, version, publisher and scope, with a status such as **Active**,
**Waiting for approval**, **Update waiting for approval**, **Degraded**, or **Inactive**, and a **Manage** link.

An empty **Activated plugins** list says that no plugins are activated in the workspace yet. An empty **Available
plugins** list says that no plugins are installed on the server, and an installation administrator also sees **Open
extension settings**.

From the command line, let the workspace be selected by your context, `--workspace`, or `RUNTIME_WORKSPACE`. List the
installed plugins that this workspace can activate. Only compatible versions are offered, without installation digests
or other workspaces' information:

```cli
runtime plugin available
```

Activate one at the workspace root, or pass `--scope` to limit it to a scope and everything beneath it:

```cli
runtime plugin activate acme/server-status --scope storefront
```

Without `--version`, Runtime chooses the highest installed version compatible with this server. Activating the same
plugin a second time at the same scope fails; a more specific activation of the same plugin at a descendant scope takes
precedence over the one above it. The command returns an activation identifier and its state.

Every plugin activation includes the storage amount in its requests, even when the manifest does not name one, so a new
activation always starts in `pending_approval`. Nothing runs until every request is approved.

List activations, or read one:

```cli
runtime plugin list
```

```cli
runtime plugin show <activation-id>
```

### Where plugin pages, widgets, and panels appear

Only an **Active** activation places its dashboard parts. Runtime provides these locations:

- A `workspace.page` adds an entry to the workspace navigation, below the built-in areas. The entry uses the point's
  navigation label, or its title when no label is set, with the optional icon. Selecting it opens a page headed with
  the point's title and a **Plugins** breadcrumb. Workspace pages are listed for activations that apply at the
  workspace root.
- A `workspace.overview.widget` appears as a titled section on the workspace overview page, below the overview's other
  content, with the point's title as the section heading.
- A `group.page.panel` or `application.page.panel` appears as a titled section on the corresponding group or
  application page, below that page's views, with the point's title as the section heading.
- An `instance.page.panel` appears as a titled section on the instance page, below the instance's tab content, with the
  point's title as the section heading.

Above each placed part is a line showing the plugin name and version, **Experimental plugin**, and a **Manage plugin**
link to the activation page. A part does not appear for a **Degraded** or **Inactive** activation, in safe mode, or
while extensions are switched off for the installation. A frame that does not become ready within five seconds is
replaced by an error card with a link to the plugin's management page, and the surrounding page continues to work.
Because a dashboard part runs in a frame that allows scripts only, the browser blocks native form submission inside it.
Plugin authors should use a `type="button"` control with a click handler, or the equivalent keyboard action, and send
the request through the dashboard bridge instead of a `<form>` submit handler.

### What a plugin frame can reach

A plugin's dashboard files run in a frame with an opaque origin. The frame cannot read the dashboard's session, cookies,
storage or page content, and it reaches Runtime only through the bridge. A frame that navigates itself before its first
load, between load and the handshake, or afterwards cannot carry its bridge connection to the replacement document.

Package responses also restrict where the frame can send data. In every browser, the content security policy refuses
requests, forms, and remote scripts, styles, images and fonts outside the package. Two browser features lie outside that
policy: WebRTC, which opens peer connections of its own, and resource hints, which ask the browser to resolve a name or
open a connection in advance. Runtime restricts them separately, and the result depends on the browser.

#### Network isolation by browser

| Browser | WebRTC | DNS prefetch and preconnect hints |
| --- | --- | --- |
| Chromium 152 and later, including Chrome and Edge | Blocked by the browser | Blocked by the browser |
| Firefox and Safari | Restricted by Runtime, without enforcement by the browser | Not restricted for explicit hints |

Chromium enforces the `Connection-Allowlist` response header, with which Runtime limits a frame to the files of its own
package. The header covers WebRTC, including STUN and TURN traffic, as well as DNS prefetch, preconnect, link prefetch,
and speculation rules.

Firefox and Safari do not provide an equivalent control. They do not implement `Connection-Allowlist`, and a content
security policy cannot close these channels in their place, because no browser enforces a directive for WebRTC and
resource hints are handled separately from the requests a page makes. Runtime removes the WebRTC constructors before any
plugin script runs and sends `X-DNS-Prefetch-Control: off`. Both measures narrow what a frame can do, but they act
inside the page or as a request to the browser. A plugin written to circumvent them could still open a WebRTC
connection, or encode a small amount of data in the host names it asks the browser to resolve.

This is a documented limit of the security model that Runtime supports. Runtime applies the network isolation that each
browser can reasonably enforce, and the guarantee for outgoing traffic follows the browser in which the dashboard is
open. The other boundaries are the same in every browser. Runtime never passes the session, cookies, or secret settings
to a frame, so the data it could send is limited to what the bridge and the plugin's own backend gave it, within the
permissions approved for the activation and, for requests made from the page, those of the person viewing it.

Take this into account when you approve permissions. Where a plugin from a publisher you do not fully trust would
display sensitive information, either open the dashboard in a current Chromium-based browser or withhold the
permission to read that information.

Opening a package's HTML, SVG, XML or XHTML file directly in a window, object or embed never runs scripts in the
dashboard's origin. Those responses carry a sandboxing content security policy, `nosniff`, and a cross-origin opener
policy, and direct document, object and embed requests are sent as attachments rather than rendered in place. SVG,
XML and XHTML files still work as images and styles inside a page. Package files remain public and are not secret;
never put credentials or other sensitive values in them.

### Review permissions and outbound hosts

An activation asks for each item separately, and a person approves each one:

- **Runtime permissions** such as `instance.read` or `instance.control`. Approval requires that the person holds
  `scope.manage` at the activation scope and already holds every permission they approve there. A person cannot grant
  a permission they do not hold themselves.
- **Outbound hosts**, as host names without a scheme or port. A backend can fetch only an approved host over HTTPS,
  through Runtime's guarded client, which also refuses internal and reserved addresses on every resolution and
  redirect.
- **Event types** or prefixes such as `deployment.*`.
- **Schedules**, each a named five-field cron expression with an IANA time zone.
- **Storage**, the number of bytes the activation may keep.

Backend memory and call deadline are checked against their bounds when the package is installed and activated; they
are part of the manifest rather than separate approvals. A plugin cannot request permissions that reveal stored secret
values, and installation administration is never available to a plugin.

Through the dashboard, the API, or the command line, review the requests of an activation and approve, reject, or
withdraw each one.

In the dashboard, choose **Manage** beside a plugin under **Settings**, **Plugins**, or follow a link to its activation page. Under
**Permissions and requests**, each pending request shows its kind (**Permission**, **Outbound host**, **Event**,
**Schedule**, or **Storage**), the version it was requested for, a title such as **Connect to status.example.com**, and
an explanation. Choose **Approve** or **Reject** beside a request. When more than one request is waiting and you may
approve every one of them, **Approve all requests** decides them all. Approved requests are listed under **Approved
requests**, each with a **Withdraw** button, and rejected or withdrawn requests appear under **Earlier decisions**.
The buttons are available to a person who may manage the activation's scope and, for a permission, holds that
permission there; otherwise the page explains which permission is missing or that only such a person can decide the
requests.

List the requests and their identifiers with the API:

```api
GET /api/v1/workspaces/{workspaceId}/extensions/activations/{activationId}/approvals
```

In the command line, pass the activation and approval identifiers to `approve` or `reject`:

```cli
runtime plugin approve <activation-id> <approval-id> --reason "Reviewed the status endpoint"
```

```cli
runtime plugin reject <activation-id> <approval-id> --reason "The host is not needed"
```

Approving the last pending request makes the activation `active`, or switches it to the newer version when it was
waiting on an update. Rejecting any request of a first activation removes it, and the dashboard returns to the
**Plugins** list. Rejecting a request of a pending update cancels that update and leaves the previous version running.
An approved request can be withdrawn in the dashboard with **Withdraw**, or through the API; withdrawal takes effect
immediately, so the plugin loses that permission, host, event, schedule, or storage amount at once. The command line
has no separate withdraw command.

A plugin acts as its own principal, so the audit log names the plugin as the actor. When a person triggers a call, the
call also needs that person's own permission: the effective permission is the intersection of what the plugin was
approved for and what the person holds at that scope. The audit record then names both the plugin and the person.
Events, schedules, and lifecycle work run without a person and use only the plugin's approved set. Every change passes
the same governance gate as other changes in Runtime, and governance approval is always given by people.

### Settings and secret settings

A plugin's manifest declares typed settings: text, integer, boolean, or number, with optional labels, descriptions,
defaults, allowed values, bounds, and required flags. Values are validated against the manifest of the running
version. Reading settings returns the non-secret values, including defaults, and for each secret setting only whether
a value is stored.

In the dashboard, open the activation page and find the **Settings** section. Its note reads that values apply to this
activation and that secret settings are write-only and never displayed. Each field is labelled with the manifest's
label, or its key when there is no label, and carries marks such as **Required**, a default value, a range such as
**From 5 to 300**, **Write-only**, or **Stored in plain text**. Change the values you need and choose **Save
settings**. For a choice or other optional non-secret field, **Use the default** or an empty field removes the stored
value. A plugin with nothing
to configure says **This plugin has no settings.** If you may not manage the activation's scope, the fields are
disabled and the page says that only someone who may manage this scope can change the settings.

A secret setting is never shown again. Before any value is stored, the field says **No value is stored yet.** Once a
value is stored, it says **A value is stored. It is never shown again, and saving a new value replaces it.** Enter a
new value to set or replace the secret, or tick **Remove the stored value** to delete it, then choose **Save
settings**. Secret settings are encrypted with the installation's master key; an API token or a plugin cannot write
one.

The command line reads settings and changes non-secret values. The file may be JSON or YAML and holds an object of
setting values; settings it omits stay as they are, and a `null` value removes a key:

```cli
runtime plugin settings <activation-id>
```

```cli
runtime plugin settings <activation-id> --file settings.yaml
```

Only a signed-in person with a browser session can set a secret setting, from the dashboard. A backend reads its
secret settings only through the host call for the named setting of its own activation. Audit records for a settings
change list the keys that changed and never their values.

## Updates, rollback, and recovery

Runtime updates and their automatic restore keep the extensions installation in PostgreSQL. Installed packages, the
active theme, activations with their approvals and settings, plugin storage, event deliveries and schedules carry
across a successful update and a failed update that restores the previous version. A schedule occurrence recorded
before an update is neither lost nor run a second time. An installed plugin whose extension API version is not
supported by the running server is shown as degraded with an `api_incompatible` reason and its calls are refused with
`extension_degraded`; the server still starts and the dashboard and other plugins keep working. A server with the
supported API lifts that `api_incompatible` degradation by itself on start or when the plugin next runs, without
reactivation; it does not lift a circuit-breaker degradation or a plugin a person deactivated. During a rolling
update, an incompatible server's refusals stay local and do not overwrite the active state restored by a compatible
server.

### Update to a new version

Installing a newer package version makes it available; it does not change running activations. In the dashboard, open
the activation page and find **Version and dashboard parts**. When a newer compatible version is installed and the
activation is not already waiting for approval or an update, the page offers **Update to <version>**. Use it to switch
this activation to that version. A workspace manager can also switch an activation to an installed version with the
command line:

```cli
runtime plugin update <activation-id> --version 1.3.0
```

Without `--version`, Runtime chooses the highest installed compatible version. If the new version requests nothing
beyond the approvals already granted, the switch happens at once in one transaction and the previous version stays
available for rollback. If it requests anything more, the activation enters `update_pending`, shown in the dashboard as
**Update waiting for approval**: the old version keeps serving, the additional requests wait for approval under
**Permissions and requests**, and the update completes only after all of them are approved. Rejecting one of those
requests cancels the pending update and keeps the old version running.

### Roll back

A rollback returns an activation to a version it previously ran and was approved for, without asking for approval
again. It is refused if that version was removed, is no longer compatible with the server or its dependencies, or
would break another activation that depends on this plugin.

In the dashboard, **Version and dashboard parts** says when a previous version is kept for a rollback and offers
**Roll back to <previous version>** for an **Active**, **Degraded**, or **Inactive** activation. That button restores
the version the page names. In the command line:

```cli
runtime plugin rollback <activation-id>
```

```cli
runtime plugin rollback <activation-id> --version 1.2.0
```

Without `--version`, Runtime restores the previous version. A version that the activation never ran cannot be chosen
as a rollback target.

### Deactivate, reactivate, and retry

Deactivating stops a plugin from serving its pages, receiving events and schedules, and accepting calls. Its storage
and settings remain, and its approvals are reused when it is reactivated, provided they still match the current
version.

On the activation page in the dashboard, choose **Deactivate** while the activation is **Active**, **Degraded**, or
**Update waiting for approval**. The page then shows **Inactive**, and notes that it was deactivated by a person and
that its stored data and settings are kept. On the command line:

```cli
runtime plugin deactivate <activation-id>
```

For an **Inactive** activation, the dashboard offers **Activate again**, which returns it to **Active** or, when the
current version needs approvals that are no longer approved, to **Waiting for approval**. Through the API, set its
state back to `active`. The command-line activation commands do not include a separate reactivation command.

When a backend repeatedly fails, its circuit opens. Five failures within one minute mark the activation `degraded`
with a reason, and calls are refused with `extension_degraded` until the cool-down expires or a person retries. Each
further failure doubles the cool-down, up to one hour. Backend calls have a deadline and a memory limit, and a trap,
timeout, out-of-memory stop, or failed host call counts as a failure. In the dashboard a degraded activation is shown
as **Degraded**, with the reason, its failure count when it has failed, when calls stay refused unless someone retries
sooner, and the note that its dashboard parts are not loaded. Choose **Retry** on the activation page, or retry
explicitly from the command line:

```cli
runtime plugin retry <activation-id>
```

In the dashboard, **Recent logs** on the activation page shows the lines the plugin wrote, newest first, with their
time, level, and message. The section explains that lines are kept for seven days and offers a **Refresh** button.
Read the same lines from the command line:

```cli
runtime plugin logs <activation-id>
```

To check a backend directly, call a backend method with an HTTP method and path, or dispatch a public API operation
under the plugin's approved permissions and your own:

```cli
runtime plugin call <activation-id> --method "GET /health"
```

```cli
runtime plugin call <activation-id> --operation listInstances --parameters '{"workspaceId":"<workspace-id>","limit":10}'
```

### Remove an activation and its data

Removing an activation deletes its settings, approvals, schedules, event deliveries, and logs. Its audit history
remains. Storage belongs to the package and scope rather than to the activation record, so it survives updates,
deactivation, and removal by default for a future activation of the same plugin at the same scope.

On the activation page in the dashboard, choose **Remove**. The **Remove <name>** dialog warns that removal deletes the
activation from the workspace and cannot be undone, that the plugin stops running and its dashboard parts are removed
from every page, and that its approved requests and settings are discarded. Leave **Also delete the data this plugin
stored in the workspace** clear to keep stored data for a future activation of the same plugin at the same scope, or
tick it to delete the data as well. The dialog confirms with **Remove plugin** or **Remove plugin and delete data**
when the box is ticked. From the command line:

```cli
runtime plugin remove <activation-id>
```

```cli
runtime plugin remove <activation-id> --delete-storage
```

`--delete-storage` deletes the plugin's stored keys at the activation scope in the same transaction as the removal.
A package version itself is removed separately and only when no activation, dependency, or active theme uses it. Its
row remains as a tombstone, so the same version cannot return with different content.

```cli
runtime extension remove acme/server-status 1.2.0
```

## Recovering extensions

Every path below leaves the data in place and lets you manage packages, keys, themes, and activations afterwards.

### Safe mode in the browser

Add `?safe-mode=1` to any dashboard address, including the sign-in page, or press Alt and Shift and S from a dashboard
page. The dashboard then loads no theme and no plugin frame, and uses its own styles. A bar across the top says safe
mode is on and offers the extension management screens and **Leave safe mode**. A theme cannot style or hide this bar
because it is never loaded. Safe mode affects only the tab where it is on.

### Turn extensions off with the command line

An installation administrator can switch extensions off for the installation through a running server:

```cli
runtime extension disable
```

```cli
runtime extension enable
```

```cli
runtime extension status
```

`status` reports the stored setting, whether it is effective on this server, whether the environment has disabled it,
whether signatures are required, the settings revision, and the active theme version. While disabled, no theme or
plugin frame is served, package files return not found, and plugin calls, event deliveries, and schedules make no
progress. Sign-in, the API, the dashboard, and the management screens continue to work, and no package, activation,
setting, or stored data is deleted. Turn extensions back on and the previous state applies again.

### Turn off a server process with the environment

Set `RUNTIME_EXTENSIONS=off` in the environment of a server process and restart it. That process then behaves as though
extensions were disabled without changing the stored setting, so every server process that shares the database needs
the same variable before the installation is consistently off. Extension status on that server shows that the
environment has disabled extensions even when the stored setting is on. This is useful when a faulty extension is
affecting the server that must serve the recovery screens.

### Disable directly in the database

The server program can change the stored setting without a reachable server. It reads `RUNTIME_DATABASE_URL` and
writes an installation-level audit record as the system principal:

```sh
runtime-server extensions status
```

```sh
runtime-server extensions disable
```

```sh
runtime-server extensions enable
```

This works while every server is stopped or unreachable, and it does not override `RUNTIME_EXTENSIONS=off` on a
server that has that variable set. `runtime-server extensions status` prints the stored and effective values together
with the environment flag, signature requirement, revision, and active theme identifier when there is one.

## Related pages

- [Themes](/docs/runtime/security/themes) covers installing, previewing, editing, and exporting themes.
- [Extension packages](/docs/runtime/reference/extension-packages) describes the package format, manifest, signing,
  and scaffolding.
- [Extension SDKs](/docs/runtime/reference/extension-sdks) describes the backend and dashboard SDKs, host calls,
  limits, and the permission model in detail.
