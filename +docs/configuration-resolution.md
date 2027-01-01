# Configuration Resolution

Resolution turns a revision into the exact files, variables, and workload definition for one application in one
environment. It is a pure function. The same revision and target always produce the same manifest digest.

## Annotated Contents

- [Layers](#layers) - **Mandatory:** The order in which scopes and environments apply.
- [Entry kinds](#entry-kinds) - **Mandatory:** Files, assets, patches, exclusions, variables, and workloads.
- [Selection and protection](#selection-and-protection) - **Mandatory:** Selectors and mandatory entries.
- [Semantic patches](#semantic-patches) - **Mandatory:** Operations, list handling, and conflicts.
- [Format support](#format-support) - **Mandatory:** What each format preserves.
- [Settings](#settings) - **Mandatory:** Values that are kept in files the application owns.
- [Application metrics](#application-metrics) - **Reference:** Where the declaration in a workload is defined.
- [Variables](#variables) - **Mandatory:** Precedence, secret references, and substitution.
- [Provenance](#provenance) - **Mandatory:** What is recorded for every result.

## Layers

Layers apply from least to most specific: the root's general entries, the root's entries for the environment, then the
same pair for each group on the path, and finally the application's. A later layer wins. Database uniqueness prevents two
entries in one layer from claiming one path, so order never depends on time or filenames.

An environment layer at a shared scope is weaker than a general entry at a more specific scope.

A workload entry can pin a version of a template, whose content then lies beneath every layer.
`application-templates.md` defines how.

## Entry kinds

- **File.** Replaces whatever earlier layers produced at that path, including their patches. Holds bytes, an executable
  flag, and a template flag.
- **Asset.** Behaves like a file whose bytes are one exact version of an asset, as `asset-storage.md` describes. It is
  never a template.
- **Patch.** Changes the structured document produced by earlier layers. A patch with nothing beneath it fails with
  `patch_without_base`, and one on an asset fails with `patch_on_asset`. With `template: true`, it makes a template of a
  file that is none. Inherited text that looks like a reference is escaped first, so only the patch adds references.
- **Exclusion.** Removes the inherited file at that path. A more specific layer may add the path again.
- **Variable.** Defines one name as a literal or a secret reference. The most specific definition replaces the whole
  definition, including its source.
- **Workload.** A JSON object at the reserved path `workload` describing how to run the application. Layers combine with
  JSON Merge Patch: objects merge by key, other values replace, and `null` removes. To change the kind of an inherited
  hook, set the fields of the old kind to `null`, because a hook with fields of two kinds is invalid. `volumes` is a
  list, so a layer that sets it replaces every inherited volume.

  Resolution requires no `image`, because a group, a template, or an application without a target may leave it out. A
  target whose provider is not `files` does need one. Preview and publication report its absence as
  `workload_incomplete`, and deploying such an application fails with that code. Publication is refused
  only when the draft removes the image, or when the application starts to declare a workload of its own without one.
  An application that already had no image is reported without blocking.
  A release may exist without an image, because a target can be added or given another provider later.

Paths are relative and slash-separated. Empty segments, `.`, `..`, backslashes, control characters, drive prefixes, and
a leading `.runtime` segment are invalid. Resolution rejects two paths that differ only by case or where one path is
a parent directory of another, because such trees cannot be written identically on every filesystem.

## Selection and protection

A shared entry may list scope IDs to include or exclude. An ID covers its whole subtree. An unselected
entry is skipped for that application and does not hide anything beneath it. An entry cannot use both lists.

Layers and selectors follow the scope tree of the revision being resolved. A selected scope that moves away from the
entry's own scope stops inheriting the entry, and the ID stays in the list without effect until the scope returns.

A mandatory entry cannot be replaced, patched, excluded, or redefined by a more specific scope. Publication rejects
the attempt with `mandatory_override`. Resolution enforces the rule again. The entry's own scope may still vary it by
environment. Making, changing, or removing a mandatory entry needs `config.enforce`.

## Semantic patches

A patch is an ordered list of operations.

| Operation | Effect |
| --- | --- |
| `set` | Creates or replaces the value at a path, creating missing parent mappings |
| `remove` | Removes the value. An absent value is not an error |
| `append` | Adds a value to a list unless an equal value is already present, creating a missing list |

A path is a list of segments. A string selects a mapping key exactly, so keys containing dots need no escaping. A
`{"match": {"name": "lobby"}}` segment selects the single list item whose fields equal the given values.
Numeric list positions are not supported, because inserting an item upstream would silently retarget them. Replace the
whole list when its items have no identity. An empty path selects the whole document, which can be set but not removed.

An operation may carry `expect`, the value it was authored against. If the inherited value is no longer equal,
application fails with `patch_conflict` and names the path. `"expectAbsent": true` instead requires that no value
exists. A match that selects no item or several items also fails. So does a path that
passes through a scalar. Failure leaves the document unchanged, and no operation is skipped to make the rest succeed.

The values of a patch are literal text unless the change sets `template`. Their references then resolve like those of a
template file, and a file that was no template becomes one with its other text escaped, so nothing else in it changes.

Comparison is by type and value. The number `1`, the string `"1"`, and `true` are all different. Integers and floats
compare by numeric value.

Deriving a patch from two documents produces the smallest set of operations at mapping granularity and treats lists as
whole values. Each operation records the value it replaces, or that none existed. Applying the derived patch to the
first document always yields a document equal to the second. Derivation fails with `unsupported_document` when a changed
value has no JSON form, such as a TOML date, a YAML tag, or an infinite number.

Three-way reconciliation compares each side with their common base. Changes to separate paths combine. Identical
changes collapse. Different changes to one path, or a change beneath a path the other side removed or replaced, are
conflicts and are returned to the caller without choosing a winner. The merged values do not depend on which side is
which. When both sides changed, comments and formatting come from the first.

## Format support

| Format | Comments | Key order | Untouched formatting |
| --- | --- | --- | --- |
| YAML | Preserved | Preserved | Scalar style preserved. Indentation and blank lines may be normalised |
| JSON | Not applicable | Preserved | Normalised to the detected indentation |
| TOML | Preserved on lines that are not changed | Preserved | Preserved outside the changed lines |
| Properties | Preserved | Preserved | Preserved outside the changed lines |

Duplicate keys, YAML anchors or aliases crossed by an operation, multiple YAML documents, and invalid UTF-8 are rejected
with `unsupported_document`. So are YAML directives and any edit that would lose a YAML comment. Such files need a full
file entry. Setting a value the format cannot hold, such as null in TOML or a number in a properties file, fails with
`unsupported_value`. Documents and patches are limited to 1 MiB and 100 levels, and exceeding either fails with
`document_too_large`.

Removing a key keeps the comments on the lines around it. A comment beside the key or inside its value goes with it.

YAML keys are identified by their text, so `1` and `"1"` are the same key. YAML dates compare as text.

Resolution removes a leading UTF-8 byte order mark from files with a supported format. A patch that changes nothing
returns the original bytes.

## Settings

Some applications write their own configuration files and expect a few values in them, such as the port. A file entry
would replace the whole file at every deployment. The workload's `settings` instead apply a patch to the live file each
time Runtime is about to start the application, and leave the rest as the application wrote it:

```json
{"settings": [{"path": "server.properties", "patch": {
  "operations": [{"op": "set", "path": ["max-players"], "value": "${max-players}"}]
}}]}
```

`path` names one file or a bounded wildcard pattern. `*` matches any run of characters within one path segment and `?`
matches one character, and the pattern has the same number of segments as the files it matches. There is no `**`,
character class, brace expansion, or escape, and a wildcard does not match a segment that begins with a dot unless the
pattern segment begins with one. Resolution cannot enumerate the application's files, so it checks a pattern
statically against the files of the release, other settings, and volume mounts. The agent matches only existing
regular files beneath the application's directory, never follows symbolic links, and applies the setting to each
match in byte order of the path. A pattern creates no file, even when nothing matches. A pattern needs an explicit
`format` when its extension does not name one. A manifest with a pattern uses a newer format, so an agent that does
not know patterns refuses the release instead of writing to a literal path.

- The file belongs to the application, so it is never reported as drifted and is not restored by a rollback. A missing
  file is created for an exact path, and a wildcard pattern creates none. `format` is needed only when the extension
  does not reveal it.
- A setting cannot use `expect`, match or name a file of the release, or overlap the mount of a volume. Two settings
  cannot overlap one path.
- Text in the values may refer to variables. A secret is refused with `secret_in_setting`, because it would remain in a
  file that Runtime does not manage. Use a template file or an environment value for it.
- If a file cannot be changed, the application is not started and the operation fails with `settings_failed`. An
  application that is already running, or that its engine restarts, keeps the file as it is.

## Application metrics

The workload's `metrics` declare numbers that the application publishes about itself.
[telemetry-metrics.md](telemetry-metrics.md#application-metrics) defines the fields and their limits.

## Variables

Substitution replaces `${name}` only in files marked as templates, in workload environment values, in the environment
values of procedures, in the values of settings, and in the command arguments, URL, headers, body, and console input of
hooks. The script and command of a procedure are never changed, because a value could then alter the program. Names use
lowercase segments of letters, digits, and hyphens joined by dots, such as `database.password`. `$${` produces a literal
`${`. An undefined name fails with `variable_undefined` and lists every affected file. Text that does not form a
valid reference is left alone, so shell expansions such as `${HOME}` survive.

A release records public literals and exact secret versions. It never contains a secret value. The agent receives values
with the operation that needs them and substitutes them while staging. Values are inserted verbatim and are never
expanded again. A new secret version reaches an application only through a new release, as `key-rotation.md` defines.

The `runtime.` prefix is reserved for values the agent supplies for each instance, which `agent-protocol.md` lists. A
release never contains them. Defining a reserved name fails with `variable_reserved`. Referencing one that does not
exist, or the port of a name the workload does not declare, fails with `variable_undefined`.

## Provenance

Each resolved file records the entries that contributed to it in order, including the one that supplied its base
content. Variables record the winning entry. The dashboard uses this record to explain a value. Loop uses it to
decide where a live edit belongs. An edit to an inherited resource becomes an override at the application, never a
change to the shared scope. Neither infers origin from a filename.
