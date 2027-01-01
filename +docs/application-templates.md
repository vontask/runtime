# Application Templates

A template describes a kind of application once: the image and command, the variables it needs, how it is installed, and
how to tell that it is ready. An application uses one exact version of a template through its configuration. Everything
that follows, from the preview to the release, works as it does for configuration written by hand.

## Annotated Contents

- [Versions and ownership](#versions-and-ownership) - **Mandatory:** What is immutable, and who can use a template.
- [Definitions](#definitions) - **Mandatory:** The workload, files, and typed variables of a version.
- [Pinning a version](#pinning-a-version) - **Mandatory:** How a template takes part in resolution, and how to upgrade.
- [Importing Eggs](#importing-eggs) - **Mandatory:** What is converted, what changes, and what is refused.
- [Panel variables](#panel-variables) - **Mandatory:** The environment of the panels for any workload, and when it changes.
- [Shipped templates](#shipped-templates) - **Reference:** The definitions in this repository.

## Versions and ownership

A template belongs to a scope and can be used there and beneath it. Creating, changing, and archiving one needs
`config.write` at that scope. Anyone who can read configuration above or beneath the scope can read the template,
because that is where they would encounter it.

Versions are numbered from one and never change. Adding the newest definition again returns the version that exists.
Archiving a template frees its name, and only entries that have used the template before can still pin it. Applications
therefore keep working and can return to an earlier revision, which is why versions are never deleted. Restoring an
archived template makes it available again with the same versions; it fails with `name_taken` if another template at
its scope now has its name.

A version stores the SHA-256 digest of its definition, its author, and a note. A version that came from an Egg also
stores the Egg's export version and the report of the conversion.

## Definitions

A definition is a JSON object of up to 1 MiB with these optional parts:

- **`workload`** has the form of a workload entry and can set anything one can, except another template.
- **`files`** lists up to 200 files with a path, `text` or `base64` content, and the `executable` and `template` flags
  of a file entry.
- **`variables`** lists up to 200 variables with a type and rules.
- **`protected`** lists up to 100 protected path patterns that apply while this version is pinned, such as
  `{"volume": "worlds", "path": "level.dat"}`. The path syntax and enforcement are defined in
  `instance-sessions.md#protected-paths`. The template's workload `settings` paths and its declared volumes are
  protected automatically as its operating data paths; `protected` adds paths that are not already settings or whole
  volumes.

| Type | Accepts | Rules |
| --- | --- | --- |
| `text` | Any text | `minLength`, `maxLength`, and an RE2 `pattern` that has to match somewhere |
| `integer`, `number` | A number | `minimum`, `maximum` |
| `boolean` | `true`, `false`, `1`, or `0` | |
| `choice` | One of `choices` | |
| `secret` | Only a reference to a stored secret | No default |

Any variable can be `required`, which refuses an empty value. The default has to satisfy the rules as well. Definitions
are readable by everyone who can use the template, so they must not contain secret values.

A definition is checked by resolving it as if an application consisted of nothing else. One that could never be part of
a release is refused with `template_invalid` and the list of violations. A required variable without a default is
accepted, because each application supplies its own.

Template protection is resolved from the effective configuration when a file operation runs; it is not stored in the
release manifest and does not change a manifest digest. An application that removes the pin or pins another version
loses the old version's template rules after publication, as `instance-sessions.md#protected-paths` describes.
Protected policies are separate: editing a template or a draft can never remove them.

### Procedures

A workload can include an `install` and an `upgrade` procedure. A procedure owns its container and can set:

- **`command`**: with a `script`, the shell and its options, which default to `/bin/sh` when omitted; without a
  `script`, the program and arguments that replace the image's entry point.
- **`user`**: a non-negative numeric user, or a user and group joined by a colon, such as `1000` or `1000:1001`. An
  omitted user follows the application's user when the procedure uses the application's image; otherwise the image's
  own user applies, which is root for the images of both panels and the shipped templates.
- **`limits`**: limits for the procedure container, in the same units as the workload's limits. `cpuMillis` is in
  millicores, so `250` is one quarter of a core and must be at least `10` when set; the dashboard accepts cores and
  writes millicores. The remaining fields are memory, swap, processes, and disk for an installation; disk weight
  applies only to an application. When no limit is set the procedure inherits the application's limits, as
  [deployment-integrity.md](deployment-integrity.md#procedures) describes.
- **`image`**, **`environment`**, **`mount`**, **`timeoutSeconds`**, and whether an upgrade is **`repeatable`**.

These fields live in the definition's `workload`, reach the release manifest unchanged, and are enforced on the
procedure's own container. They cannot change the installation's atomic sealing, log limits, secret redaction, or
timeout. `cpus`, fractional cores, and named users have no safe equivalent in the container runtime and are
refused.

## Pinning a version

An application selects a template with the `template` property of its workload entry, which always names both the
template and the version:

```json
{"template": {"id": "0198c0de-0000-7000-8000-000000000001", "version": 3}, "stopSeconds": 60}
```

The resolver places the definition beneath every layer. Entries at any scope can therefore replace part of it by the
usual rules, and the definition's variables behave like the least specific ones. In provenance, whatever the template
contributes is attributed to the entry that pins it. The pin can also be set at a group, for every application in it,
and a more specific entry can choose another version or remove the template with `null`. The property is left out of the
manifest, which contains only the result.

`PUT /drafts/{draftId}/template` writes the pin and any variables as ordinary changes in a draft and keeps the rest of
the workload entry. **A new template version changes nothing by itself.** To upgrade, pin the newer version in a draft.
Its preview and difference show the effect on every application before publication, policies apply as they do to any
change, and reverting the revision restores the earlier version. Removing a pin is the same kind of draft change:
setting `template` to `null` in a workload entry, which leaves the rest of that entry and the layer beneath it intact.

The dashboard's application configuration page offers the same workflow. **Use a template** chooses a template
available at the application's scope and a version, asks for any variables that are needed, and adds the pin and
values to the working draft. **Change version** and **Remove template** write to the same draft and open its
difference so the effect can be reviewed before publication. None of them changes managed files, running releases, or
governance directly.

Publication checks the effective values, whichever scope they come from:

| Code | Reason |
| --- | --- |
| `template_unavailable` | The version does not exist, its template belongs to an unrelated scope, or an entry that never used an archived template names one |
| `variable_required` | A required variable has no value |
| `variable_invalid` | A value breaks a rule, or a `secret` variable has a literal. The message never repeats the value |

`GET /templates/{templateId}/uses` lists the published entries that pin a template, with their versions, as far as the
caller can read them.

## Importing Eggs

`POST /templates/import` converts an exported Egg of Pterodactyl or Pelican into a template version. It accepts the
export versions `PTDL_v1`, `PTDL_v2`, `PLCN_v1`, `PLCN_v2`, and `PLCN_v3`, as JSON or YAML. With `preview` nothing is
stored, and with `templateId` the result becomes the next version of an existing template.

The request can replace the template description with `description` and store a `note` with the imported version. Both
are checked for control characters and included in the report before saving.

**An Egg is untrusted input.** The import parses it, runs none of its scripts, and opens none of its addresses. YAML
aliases, nesting beyond 32 levels, and content over 1 MiB are refused. The installation script does run on a machine
once somebody publishes and deploys an application that uses the template, so read it before that.

Every part of the Egg appears in the report with one of three outcomes. `converted` means that it behaves as before,
`changed` that it behaves differently or needs a decision, and `unsupported` that it has no effect.

| Part of the Egg | Result |
| --- | --- |
| Images | The first becomes the workload's image. The others are listed in the report |
| Startup command | The `STARTUP` environment value, which images made for either panel evaluate |
| Variables that the panels supply | `panelVariables`, which the [next section](#panel-variables) defines. A declaration of one of them in the Egg is left out |
| Variables | Variables in lower case with hyphens, such as `server-jarfile`, and an environment value under the original name in capitals, as Wings writes it |
| Validation rules | A type and its limits, as far as RE2 and the types above can express them |
| Variables whose names suggest a secret | The type `secret`. The default is dropped, because every user of the Egg would share it |
| Installation script | The `install` procedure with the Egg's own image, container and entry point as its command, in `/mnt/server` as root. Each mapping and any installation setting without an equivalent is reported. An Egg cannot name a procedure CPU limit, so it inherits the workload's limits. A numeric `user` or `user:group` installation setting is kept; any other value leaves it as root |
| Done text and stop command | Console readiness, and a console line or signal to stop |
| Changes to properties, YAML, JSON, and TOML files | `settings` of the workload |
| Changes to other files, wildcard keys, and list positions | Unsupported |
| File denylist, features, logs, and update address | Unsupported |

Credentials in a definition or an Egg are handled as
[Sensitive Values](sensitive-values.md#content-that-people-enter) defines, before a version is stored.

Configuration file changes become `settings` of the workload rather than files of the template. Both panels apply them
to files the application owns before every start, so the application keeps the rest of each file and may replace it;
a release file would instead replace the whole file on every deployment. The Egg's parser decides the format, and
`yml` is YAML. A file with a missing parser is refused even when its extension looks familiar. The formats with
semantic patches are YAML, JSON, TOML, and properties. Keys
keep the Egg's dot notation and `~0` and `~1` escapes for YAML, JSON, and TOML, while a properties key is one exact
name. Values become the type the format can hold. A value that needs a secret, names a value Runtime cannot supply,
or selects a list position or every mapping entry with `*` is reported as unsupported.

An Egg entry may name a bounded wildcard file path, such as `*.yml` or `config/*.properties`. `*` matches any run of
characters within one path segment and `?` matches one character, and the pattern has the same number of segments as
the files it matches. There is no `**`, character class, brace expansion, or escape, and a segment with a wildcard
does not match a name that begins with a dot. Resolution cannot enumerate the application's files, so it checks a
pattern statically against the files of the release, other settings, and volume mounts. The agent finds matching
files when the application is about to start, including files an installation created, and applies the setting to
each existing regular file in byte order of the path. It creates no file for a pattern, even when nothing matches,
and leaves directories, symbolic links, and other files alone. An Egg path that is absolute or not already canonical
is confined to the application's directory and reported as changed.

Files of other formats have no semantic patch and remain unsupported. This covers the `file` parser, which replaces
literal fragments in plain text, a file with an unknown or missing parser, and formats such as shell scripts and
`.conf` files without a supported parser. The Egg carries only the search fragments, not the complete file, so
Runtime cannot replace the whole file without discarding what the application or its installation wrote. Add the file
to the template's `files`, or to an application's configuration, when its complete content is known.

An Egg does not say which port its application uses. The import assumes 25565 for TCP and UDP unless the request names
another. It also reserves 1 GiB of memory, which is a starting point rather than a recommendation.

The same Egg can become a different template after an upgrade of Runtime that converts more of it. Importing it again
then adds a version. Existing versions never change, so an application receives the improvement only when it pins the new
one.

## Panel variables

A workload with `"panelVariables": true` gives its application, and its installation and upgrade procedures, the
variables that Pterodactyl and Pelican set for every server. An imported Egg sets it. Any other template or workload can
do so as well, for example to run an image that was made for a panel. It is off by default, so no existing environment
changes.

The resolver expands the choice when it builds a release. The manifest therefore lists each variable in `environment` and
does not contain `panelVariables`. A variable that any layer sets keeps that value, including an empty one. None of the
supplied values is a secret.

| Variable | Value in the manifest | Takes effect after a change of |
| --- | --- | --- |
| `SERVER_PORT` | `${runtime.panel.port}` | The workload's ports: a new release and its deployment. An allocation of a panel: the next deployment |
| `SERVER_IP` | `0.0.0.0` | Never changes, including after a relocation |
| `SERVER_MEMORY` | `${runtime.panel.memory}` | The workload's limits: a new release and its deployment |
| `P_SERVER_UUID` | `${runtime.panel.uuid}` | The instance's server UUID: the next deployment |
| `P_SERVER_LOCATION` | `${runtime.panel.location}` | The agent's label or a relocation: the next deployment |
| `TZ` | `${runtime.panel.timezone}` | The machine's time zone, after the agent has restarted, or a relocation: the next deployment |
| `P_SERVER_ALLOCATION_LIMIT` | `0` | Never changes |
| `STARTUP` | The `command`, quoted for a shell. Left out when there is none | The workload: a new release and its deployment |

A relocation deploys the release at its destination, so these values are correct there without another step. **A restart
alone applies none of these changes**, because the agent resolves the values while it stages a deployment.

`${runtime.panel.swap}`, `${runtime.panel.disk}`, `${runtime.panel.cpu}`, and `${runtime.panel.io}` exist for
configuration files. All of these names can be used in any workload, with or without `panelVariables`.
[Variables and placeholders](panel-providers.md#variables-and-placeholders) defines the units and compares them with the
panels. In a setting, a value that consists of one numeric reference, such as `"${runtime.panel.port}"`, is written as a
number unless the file has the properties format.

A manifest that refers to `runtime.panel.` uses a newer format, so an agent that does not know these values refuses the
release before it changes anything.

## Shipped templates

`deploy/templates` contains definitions that work without a panel. Store one with
`runtime template create "Minecraft Paper" --scope <scope> -f deploy/templates/minecraft-paper.json`.

- **`minecraft-paper.json`** installs a chosen Paper build and verifies its checksum. Worlds are kept in a volume, and
  the server is stopped with its own `stop` command. The application must accept the Minecraft EULA through a variable.
- **`discord-bot.json`** installs a Node.js worker from a public Git repository. It publishes no port, reads its token
  from a secret, and keeps its data in a volume.
