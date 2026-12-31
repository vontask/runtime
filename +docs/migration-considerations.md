# Migration Considerations

How the reference implementation's concepts map to the model in [Domain Model](domain-model.md) and
[Configuration Resolution](configuration-resolution.md), where their meaning differs, and what a migration must decide
by hand. Item IDs refer to [Regression Catalogue](regression-catalogue.md).

## Annotated Contents

- [Concept Mapping](#concept-mapping) - **Reference:** Where each reference construct goes.
- [Scopes And Files](#scopes-and-files) - **Mandatory:** Building the scope tree and resolving collisions before import.
- [Selection And Removal](#selection-and-removal) - **Mandatory:** `.runinclude`, `.runexclude`, and `.rundelete`
  differ in kind from scope selectors and exclusion entries.
- [Environments](#environments) - **Mandatory:** Variants become environment entries without rewriting general entries.
- [Variables And Secrets](#variables-and-secrets) - **Mandatory:** Classification, template flags, and instance values
  need decisions.
- [Assets](#assets) - **Mandatory:** DVC pointers need verified content before an entry refers to it.
- [Synchronisation And Discovery](#synchronisation-and-discovery) - **Mandatory:** `.runhot` and discovery policy have
  no configuration equivalent.
- [Manual Decisions](#manual-decisions) - **Mandatory:** Data an importer must report instead of guessing.
- [Incremental Migration](#incremental-migration) - **Mandatory:** One writer per instance, compared before promotion.

[Panel Imports](panel-imports.md) defines how definitions from Pterodactyl 1.x, Pterodactyl 2.x, and Pelican map onto
scopes, templates, targets, instances, releases, secrets, and grants, and which panel objects are reported as having no
equivalent.

## Concept Mapping

| Reference | Runtime | Fit |
| --- | --- | --- |
| Directory under the server content root | Group or application scope | Direct, after choosing which level is a leaf |
| `.runcommon` directory | Entries held at the owning group or root scope | Direct for files |
| File in a server directory | File entry at the application | Direct up to the entry size limit |
| Server override of an inherited file | File entry or patch at the application | A patch is derived, then reviewed |
| `.runinclude`, `.runexclude` | Include or exclude selector, or an exclusion entry | Partial |
| `.rundelete` | None | Manual |
| `name.dev.ext`, `name.prod.ext`, variant directories | Entries for a named environment | Direct, one entry per resolved path |
| `.runvars.yml` | Literal variables | Direct after type checks |
| `.runvars.secret.yml` | Secrets and secret references | Needs classification |
| `env(NAME)` | None for instance-specific values | Manual |
| DVC pointer | Asset version and an `asset` entry at its path | Digest and size match the pointer |
| `.runhot`, synchronisation mode | Loop policy and target settings | Not defined by the model |
| `.rundiscover` and the discovery feed | None | Recreated, not imported |
| Start scripts, memory sizing, panel settings | Workload definition and target | Manual |

## Scopes And Files

Each directory level that other servers inherit from becomes a group. Each server becomes an application. A directory
that is both a deployed server and the parent of other servers cannot map directly, because applications contain
nothing. Represent it as a group with a child application and check which entries the other children should inherit.

A server's identity in the reference is its path, and selection files name those paths. Record a table from each path
to its new scope ID and use it for the whole import.

The reference applies every ancestor `.runcommon` and then the server directory, later winning. The model's layer
order matches this for general entries. A server's intermediate directory can also hold files directly, outside
`.runcommon`. Confirm whether anything deploys them before importing them as shared entries.

The model rejects paths that differ only by case, paths where one is a parent of another, and a leading `.runtime`
segment. Report these before import. Control files are never imported as file entries.

The reference normalises a leading byte order mark at staging. Compare normalised content, so a mark alone does not
create an override.

Importing a whole server file where only a few values differ from the inherited file keeps behaviour but loses
inheritance. Derive patches only where the format is supported and the derived result resolves to identical values.
Keep the full file where the document has anchors, several documents, duplicate keys, or no base.

## Selection And Removal

The reference attaches selection to a source file or directory and names server paths, each covering its subtree.
Directory rules apply recursively and nested rules can only narrow them. The model attaches an include or exclude list
of scope IDs to one shared entry.

- Expand a directory rule onto every entry beneath it and intersect it with nested and file-level rules. A file added
  to the directory later does not inherit the rule, so report each directory that used one.
- An include list that names no existing server selects nothing. Report it instead of dropping the list, which would
  select everything.
- An exclusion written by live deletion means "this application does not want this file". An exclusion entry at the
  application expresses that without editing the shared entry. Prefer it unless the owner intends a shared selector.
- The reference excludes by path name, so a later move changes the rule's meaning. Scope IDs survive a rename, and a
  move changes what a scope inherits.

`.rundelete` uses ignore-style patterns that delete matching live files, including files Runtime never deployed. The
model deletes only paths owned by the outgoing release. Retired files that no release has owned remain on disk after
migration. List the current matches for each server and have the owner remove them once. Do not turn patterns into
exclusion entries, which only hide inherited entries.

The reference also removes unowned top-level plugin binaries in some synchronisation modes. Nothing in the model does
that. Before cut-over, report every unowned binary on each volume, because an old duplicate that the reference would
have removed will now stay and load (RC-OWN-04).

## Environments

The reference uses fixed environment names selected by a container variable. The model uses user-defined environments
with no implied behaviour. Create them explicitly and map each server to one target per environment that runs it.

A variant source becomes an entry for that environment at the same scope and path. The unsuffixed source, where it
remains, stays the general entry. Where a shared file was split into two variants with no general entry, import two
environment entries. Do not invent a general entry from either one, because that changes what a new environment
receives (RC-ENV-02). Variants with identical content can become one general entry only as a reviewed change.

- A directory-level variant is weaker than a file-level variant for the same destination. Resolve this before import
  and create one entry.
- An escaped component such as `.%dev` is a literal filename. Unescape it, and do not treat it as a variant.
- A suffix after an extension, such as `name.jar.prod`, is an ordinary filename in the reference.
- One scope and path holds either a file or a patch for an environment. A general file with an environment override
  maps to a file or patch entry chosen by whether later general changes should flow through.
- An environment entry at a shared scope is weaker than a general entry at a more specific scope. The reference orders
  scopes the same way, so verify the resolved output instead of compensating with extra entries.

## Variables And Secrets

Dot-separated lowercase keys carry over unchanged. A plaintext store value becomes a literal. Duplicate definitions at
one level are already errors in both systems.

The secret store holds real secrets together with ordinary settings that were kept beside them. An importer cannot
tell them apart. Import every value from it as a secret unless a person marks it public. One value used under several
names should become one secret with several references only when rotation should change them together.

Secret values must be read by an authorised person's session and written straight to the secret API. They must not
appear in command arguments, temporary files, logs, import reports, or dry-run output. Old ciphertext remains in the
reference repository's history, so rotate credentials if access to that history or its keys is broader than the new
permissions.

The reference substitutes `${NAME}` in every text file. The model substitutes only in files marked as templates. Mark
a file as a template when it references a name the reference would have resolved for that server. In a marked file,
escape every other `${name}` that matches the model's name syntax as `$${name}`. Report names that use characters the
model does not accept.

`env(NAME)` reads the environment of the owning container, including values the hosting panel assigns to one server,
such as its port. Variables in the model are literals or secret references, so neither form expresses a per-instance
value. An environment variable that is really a secret becomes a secret. One that is fixed for a target becomes a
variable for that application and environment. A value that differs between replicas cannot be migrated until the
model defines it (RC-VAR-02).

The same file can resolve differently on two servers. Compare rendered results per application and environment, not
templates.

## Assets

A DVC pointer records an MD5 digest, a size, and a path relative to itself. The model identifies content by SHA-256. For
each pointer at the pinned commit, fetch the object, verify it against the pointer, hash it again, and store it under
the new digest. A missing object is a blocking report, never an empty or skipped file. `file-transfers.md` defines where
[DVC stores each object](file-transfers.md#dvc-imports), how the server reads it, and how an import is repeated.

Upload the object as an asset at the scope that holds the pointer, and add an `asset` entry at the pointer's destination.
Environment variants, selection, and inheritance work as they do for files.

A directory pointer tracks many files as one object. Expand it into one asset for each member, and keep the rule that a
member missing live is not a deletion (RC-AST-12). World directories and databases are application data
unless an owner states that they are released content. Runtime must not take ownership of them by import.

## Synchronisation And Discovery

`.runhot` files accumulate ignore-style patterns from the repository root down, with the last match winning and no
defaults. They decide which already-managed files may round-trip, and never adopt a file. The model has no equivalent.
Until Loop defines its policy, import these rules as documentation and keep capture off. Enabling capture for every
managed path would include formats and files the reference deliberately left out (RC-LOOP-01, RC-LOOP-02).

The per-container deployment switch and synchronisation mode become settings on each target. A disabled or
repository-authoritative server must start that way in Runtime. Churn rules name a file, a key path, and a reason, and
should be carried into Loop policy unchanged in meaning (RC-CHN-03).

Discovery policy and its published feed are observations, not configuration. Do not import feed content. Recreate the
policy when Runtime can report candidates.

## Manual Decisions

An importer reports each of these and stops for the affected application until someone decides.

- Whether each stored value is a secret or a public literal.
- What replaces each `env(NAME)` lookup, especially values unique to one server.
- What `.rundelete` patterns were meant to remove, and which current matches to delete.
- Directory-wide selection rules whose future files need the same selection.
- Ownership of live files that no source describes, including hand-uploaded binaries.
- Differences between a live volume and its resolved source, including preserved local builds.
- Edits still pending, held, quarantined, or suspended in the reference's synchroniser state.
- Which plugin wins where two artefacts provide the same one.
- Workload settings held in start scripts, container variables, or a hosting panel.
- Users, permissions, and credentials, which the reference expresses through repository and host access.

History does not map. Commits, automated publications, and release records from the reference have no revision
equivalent. Keep the reference repository read-only for audit and record its commit ID on the import revision.

## Incremental Migration

- **One writer.** Before a Runtime agent manages a volume, disable both the reference's startup deployment and its live
  synchroniser for that server. Running both lets each treat the other's writes as operator edits.
- **Drain first.** Publish or discard every pending edit and resolve every suspension before taking the source commit.
- **Pin the input.** Import a whole application from one commit. Importing again from that commit changes nothing.
- **Shared scopes.** A shared entry affects applications that have not migrated. While both systems exist, choose one
  owner for each shared path and copy changes in one direction only. Migrating a whole inheritance subtree avoids this.
- **Compare before promotion.** Resolve each application and environment, render it with real inputs on the agent, and
  compare it with what the reference would deploy and with the live volume. Report differences without printing secret
  values. Semantic equality is enough for structured files, and binaries must match by digest.
- **First promotion owns nothing.** With no outgoing manifest, Runtime deletes nothing. Differing files at release paths
  are replaced after a backup, so resolve reported drift before this step, not from the backup afterwards.
- **No startup hook.** The reference applies releases while a container starts. A `files` provider cannot stop the
  application, so choose a provider with lifecycle control or arrange a verified stop before promoting binaries.
- **Way back.** Keep the reference's deployment trees, state, and configuration until the instance has passed readiness
  and a rehearsed rollback. Returning means stopping the Runtime agent for that instance before re-enabling the
  reference, and reconciling any change made in Runtime back into the source first.
- **Order.** Start with a non-production application with no managed binaries and no live synchronisation. Move
  production only after its non-production target has been deployed, rolled back, and restarted through Runtime.
