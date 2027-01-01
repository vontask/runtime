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

Open **Settings**, then **Extensions**, then **Packages**, and choose **Install package**. Choose a `.vrpkg` archive or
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
**Settings**, **Extensions**, then **Publisher keys**, choose **Trust a key**, and enter the publisher, an optional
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
treated as untrusted and need the explicit confirmation described below.

An unsigned package, or one signed by a key that is not trusted for its publisher, needs an explicit confirmation for
each installation. The dashboard asks you to acknowledge the signature status before installing. On the command line,
`runtime extension install` reports the package as blocked at inspection until you repeat the command with the
confirmation flag:

```cli
runtime extension install acme-server-status-1.2.0.vrpkg --confirm-unsigned
```

An installation administrator can instead require signatures for the whole installation. Open **Settings**,
**Extensions**, **Settings** and switch on **Require signed packages**, or change the same setting through the API:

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
under **Settings**, **Extensions**. The steps below activate and manage a plugin in a workspace with the command line.

Let the workspace be selected by your context, `--workspace`, or `RUNTIME_WORKSPACE`. List the installed plugins that
this workspace can activate. Only compatible versions are offered, without installation digests or other workspaces'
information:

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

Through the API or the command line, review the requests of an activation and approve, reject, or withdraw each one.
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
waiting on an update. Rejecting any request of a first activation removes it. Rejecting a request of a pending update
cancels that update and leaves the previous version running. An approved request can be withdrawn through the API;
withdrawal takes effect immediately, so the plugin loses that permission, host, event, schedule, or storage amount at
once.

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

Read settings and change non-secret values from the command line. The file may be JSON or YAML and holds an object of
setting values; settings it omits stay as they are, and a `null` value removes a key:

```cli
runtime plugin settings <activation-id>
```

```cli
runtime plugin settings <activation-id> --file settings.yaml
```

Secret settings are encrypted with the installation's master key and are never returned to anyone. Only a signed-in
person with a browser session can set one, from the dashboard; an API token or a plugin cannot write a secret setting.
The command line reads settings and changes non-secret values.
A backend reads its secret settings only through the host call for the named setting of its own activation. Audit
records for a settings change list the keys that changed and never their values.

## Updates, rollback, and recovery

### Update to a new version

Installing a newer package version makes it available; it does not change running activations. A workspace manager
switches an activation to an installed version with the command line:

```cli
runtime plugin update <activation-id> --version 1.3.0
```

Without `--version`, Runtime chooses the highest installed compatible version. If the new version requests nothing
beyond the approvals already granted, the switch happens at once in one transaction and the previous version stays
available for rollback. If it requests anything more, the activation enters `update_pending`: the old version keeps
serving, the additional requests wait for approval, and the update completes only after all of them are approved.
Rejecting one of those requests cancels the pending update and keeps the old version running.

### Roll back

A rollback returns an activation to a version it previously ran and was approved for, without asking for approval
again. It is refused if that version was removed, is no longer compatible with the server or its dependencies, or
would break another activation that depends on this plugin.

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

```cli
runtime plugin deactivate <activation-id>
```

Reactivate a disabled activation by setting its state back to `active` through the API; an activation whose current
version needs approvals that are no longer approved returns to waiting instead. The command-line activation commands
do not include a separate reactivation command.

When a backend repeatedly fails, its circuit opens. Five failures within one minute mark the activation `degraded`
with a reason, and calls are refused with `extension_degraded` until the cool-down expires or a person retries. Each
further failure doubles the cool-down, up to one hour. Backend calls have a deadline and a memory limit, and a trap,
timeout, out-of-memory stop, or failed host call counts as a failure. Retry a degraded activation explicitly:

```cli
runtime plugin retry <activation-id>
```

Read recent log lines from the activation's backend; log lines are retained for seven days:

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
deactivation, and removal by default for a future activation of the same plugin at the same scope. To discard it as
well, say so explicitly when removing:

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
