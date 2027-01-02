# Asset Storage

An asset is a named file with immutable versions whose bytes are kept outside the database, such as a plugin, a JAR, or
a world archive. Configuration places a version at a path, and a release pins its digest. `file-transfers.md` defines
how assets take part in the transfers that all large files share, and how storage profiles extend the settings below.

## Annotated Contents

- [Model](#model) - **Mandatory:** Assets, versions, objects, and what each one guarantees.
- [Storage](#storage) - **Mandatory:** The settings for assets alone, their credentials, and how profiles extend them.
- [Uploads](#uploads) - **Mandatory:** Resumption, limits, and the only way content becomes a version.
- [Live files](#live-files) - **Mandatory:** How a file of an instance becomes a version at the server's request.
- [References](#references) - **Mandatory:** Configuration entries and the release manifest.
- [Agent downloads](#agent-downloads) - **Mandatory:** Addresses, verification, resumption, the cache, and disk space.
- [Access](#access) - **Mandatory:** Who may read a version, and why a digest reveals nothing.
- [Retention and collection](#retention-and-collection) - **Mandatory:** What is reachable, and how deletion stays safe.

## Model

An asset belongs to a scope and has a name that is unique there. Each version has a SHA-256 digest, a size, and an
optional label. Versions are never changed or removed from history. Archiving an asset hides it and frees its name.
Entries and releases that use it keep working.

An object holds the bytes. Within a workspace, versions with the same digest share one object, and workspaces never
share any. The storage key contains the workspace, the digest, and an ID that is unique to the object, so a key is never
reused. In the key of a file imported from DVC, a digest of its origin stands in for that of the content, which is not
yet known when the upload begins. The database records the key and the storage profile of each object. A delayed deletion
of an old object therefore cannot remove newer content with the same digest.

Each asset holds one file. A directory is either packed into one file or added as several assets.

## Storage

The settings below give assets a store of their own. A [storage profile](file-transfers.md#storage-profiles) can be
assigned to them instead, and is the way to use separate stores for assets, transfers, and backups. Without either,
uploads and downloads fail with `asset_storage_missing`, and everything else works.

| | Local directory | S3-compatible |
| --- | --- | --- |
| Setting | `RUNTIME_ASSET_DIRECTORY` | `RUNTIME_ASSET_S3_BUCKET` and the settings below |
| Agents download from | The control plane | The store |
| Several servers | Only with a shared filesystem | Yes |

| Setting | Meaning |
| --- | --- |
| `RUNTIME_ASSET_S3_ENDPOINT` | The address the server uses. Empty for AWS |
| `RUNTIME_ASSET_S3_PUBLIC_ENDPOINT` | The address agents and browsers use, when it differs |
| `RUNTIME_ASSET_S3_REGION` | Defaults to `us-east-1` |
| `RUNTIME_ASSET_S3_PATH_STYLE` | `true` puts the bucket in the path, which most self-hosted servers need |
| `RUNTIME_ASSET_S3_PREFIX` | Separates installations that share a bucket |
| `RUNTIME_ASSET_S3_ACCESS_KEY_ID`, `RUNTIME_ASSET_S3_SECRET_KEY_FILE` | A static key. The second names a file |
| `RUNTIME_ASSET_LIMIT_BYTES` | The largest asset, 20 GiB by default |

The key needs the [permissions of the `assets` purpose](file-transfers.md#permissions-of-a-key). Installation
administrators can see where assets are stored, but no endpoint returns a credential.

These settings define the profile named `assets`, and existing objects keep their keys. The server records where the
profile is on its first use. If the directory, endpoint, bucket, or prefix changes later, assets fail with
`storage_moved` and the server is not ready until the objects have been copied and
[the new location is accepted](file-transfers.md#storage-profiles).

The local store writes each part to a staging file and flushes it. Finishing truncates bytes that a crash left after the
last recorded part, flushes the file, and renames it into place. Back up the directory or bucket together with the
database, as [control-recovery.md](control-recovery.md) does. A database restored without it refers to content that is
gone.

## Uploads

An upload is a [transfer](file-transfers.md) from a client to storage, and its ID is also a transfer ID. That guide
defines its parts, claims, limits, expiry, and cleanup. The endpoints for uploads remain the way to begin and complete
one.

1. The client declares the scope, name, digest, and size. An unfinished upload by the same author with the same
   description is returned instead of a new one, which is how a client that lost its state continues.
2. It sends parts of exactly the size the server chose, each with its offset and its digest. Several can be in flight at
   once, because the server lets a part wait until those before it have arrived. A client that sends a part without a
   digest must send them one at a time, and any other offset than the next one fails with `upload_offset`, which
   contains the right one.
3. It completes the upload. The server compares the digest of what it received with the declared one, and only then
   publishes the object and the version in one transaction. Completing again returns the same version.

These bytes pass through the control plane, unlike downloads. The server calculates the digest itself as they arrive, so
storage never has to be read back, and a client never holds a storage address that can write. Uploads
[straight to storage](file-transfers.md#browser-transfers) are the exception. A client then holds addresses that each
accept one part with a digest fixed in advance, and the server verifies the whole object before the version can be
published in a revision. `direct` in an upload says whether they are offered.

Completing such an upload returns a version whose `verification` is `declared`. Until the server has confirmed it, the
version has no content that anyone could read, and only drafts can refer to it. A version that fails stays in history as
`failed` and never becomes usable. `asset.confirmed` and `asset.rejected` record the outcome in the audit log.

Every new version is then examined for credentials, as
[Sensitive Values](sensitive-values.md#content-that-people-enter) defines. Completing an upload waits up to 15 seconds
for the result and otherwise returns an `examination` of `pending`, which the server continues in the background. A
version that is `held` can be downloaded and drafted, but cannot be published until its findings are allowed.

Content that the workspace already had is noticed only after every byte has arrived. Skipping the transfer would tell
anyone who can upload whether the workspace holds a file with a given digest. Content equal to an asset's newest version
adds no version.

One request at a time writes to an upload. Its claim lapses after 30 seconds unless the server renews it, so a crashed
server does not hold up an upload for longer, and a second completion fails with `upload_busy` in the meantime. A
completion carries on when its caller disconnects, because some stores copy every part to finish an object. Repeating
the request then returns the version.

An upload expires after 24 hours without progress unless the operator chooses otherwise. Expired and cancelled uploads
are deleted, including parts that storage has received but the database never recorded. They count towards the
unfinished transfers that a workspace can have, and a server never holds a whole part in memory.

## Live files

Loop and discovery turn files of an instance into assets. The server asks for the content, and the agent that holds the
instance sends it. No agent can add an asset by itself.

1. A request names the instance, its placement, the path, the digest, the size, and the asset that receives the content.
   Whoever makes it needs `file.read` for the instance and `config.write` at the asset's scope. If the workspace already
   holds the content, it becomes a version at once and no agent is involved.
2. The mandate of the instance lists the wanted file, and the request issues a new policy bundle at once. An instance
   that no Loop policy covers has no mandate, so its files are never sent. A mandate lists 100 files at most. Settled
   files leave it, and further ones take their place, within five minutes.
   The agent offers the file with `POST /agent/v1/uploads`. The server compares the offer with its request and the
   present placement, and answers `not_found` if anything differs, so an agent cannot find out what others were asked
   for.
3. The server begins a [transfer](file-transfers.md) from the instance to storage in the name of whoever made the
   request. Claims, parts, resumption, limits, verification, and publication are those of any other upload.

Equal content is sent once at a time in each workspace. Other instances with the same file wait, and their requests are
settled with the stored content. If the agent that sends it has been away for 10 minutes without progress, another
instance takes over. At most 20 such uploads are open in a workspace, so that people can still begin theirs.

The agent decides for itself whether a file may leave the machine, because the server alone must not be able to fetch
what the policy leaves out. Before it sends the first byte, it reads the whole file and refuses the transfer in these
cases:

| Code | Reason |
| --- | --- |
| `source_changed` | The file no longer has the requested size or digest, or it changed during the upload |
| `policy_excluded` | No Loop rule with `assets` and no discovery rule includes the path |
| `secret_present` | The file contains a secret value of the release, as it is or in a common encoding |
| `secrets_unknown` | An earlier version of the agent deployed the release and did not record its secret values |

Links and rendered files are refused as they are in the file manager. The search for secrets reads the bytes as they
are. It does not look inside compressed content, such as a JAR or an archive, and ignores values shorter than four
characters, which occur in most binaries by chance.

A refusal ends the request with its code, and the same content can be requested again. An upload that expired because
the agent was away begins again when the agent returns. If storage fails, only the affected files wait.
`asset.requested` records each request and each failure in the audit log.

Loop learns in the same transaction that a request is settled, whether by a stored version, a failure, or a decision
about credentials found in it. A change that waits for the content is therefore never left behind by a restart.

A version from a live file names its instance as `sourceInstanceId`. The API, the CLI, and the dashboard show it.

## References

An entry of the kind `asset` places one version at a path, with an executable flag. It competes with files, patches, and
exclusions for the path, and inherits, overrides, selects, and protects like a file. A patch on an asset fails with
`patch_on_asset`, and an asset is never a template. Drafts, diffs, impact previews, and approvals treat a different
digest as a changed file.

A reference without a version is pinned to the newest one that has not failed verification when it enters the draft. A
later upload therefore changes nothing until someone publishes it.

A manifest that uses assets has format 2 and marks those files with `asset`. Every other manifest keeps format 1 and the
same bytes, so its digest does not depend on whether the installation uses assets. An agent that does not know format 2
refuses such a release before it changes anything.

## Agent downloads

While staging, the agent asks the control plane where an asset is, and receives either a storage address or none. An
address reads one object and works for 15 minutes. It is a credential. The agent sends no other credential with it, asks
for a new one on every attempt, and removes it from every error. Without an address, the agent reads the bytes from the
control plane.

A download has no time limit, but fails when nothing arrives for a minute. An interrupted one is kept and continues from
its last byte, also after the agent restarts. The agent hashes the part it already has again, and an asset whose digest
does not match never enters the cache. If a resumed download does not match, the agent downloads it once more from the
beginning.

The cache removes the least recently used objects to make room before a download begins. It never removes an object that
is being read, even above its limit. Unfinished downloads take only the space that objects leave, and are deleted after
7 days.

Before it stages a release, the agent adds up the missing downloads, the new tree, and the live files that promotion
would write. If they do not fit on the disk, the operation fails with `insufficient_space` and changes nothing.

## Access

A version can be read by anyone who may read configuration at the asset's own scope, or at a scope where an entry, a
visible draft, or a release refers to that exact version. A reference reveals neither other versions nor the scope that
owns the asset. Uploading and archiving need `config.write` at the asset's scope. An upload belongs to its author.

Whoever adds a reference must be able to read the version. Otherwise anyone who can edit one application could have it
deliver another's assets.

An agent can read an asset only by a release that the control plane assigned to it. An unknown digest, one from another
workspace, and one that is not assigned give the same answer.

## Retention and collection

Collection deletes the content of a version that nothing has reached for the grace period, 14 days by default. The
version stays in history and is shown as unavailable. A version is reachable while any of these is true:

- It is the newest confirmed version of an asset that is not archived. Versions from [live files](#live-files) do not
  count for this, because nobody has chosen to keep them.
- An open or submitted draft refers to it.
- An entry held it at a kept revision.
- A release that has not expired uses it.

Every revision and release is kept unless the workspace sets a rule. A rule keeps the newest ones by number, those
younger than an age, or both, and either is enough. Whatever the rule says, a release does not expire while an instance
runs or should run it, an operation or unfinished deployment refers to it, or it took part in one of the last ten
deployments of its target, including as the release they replaced. Restarts do not count towards those ten. Only
releases that use assets expire. An expired release keeps its manifest and history, but deploying it fails with
`release_expired`.

Changing the rule needs `policy.manage` for the whole workspace, and approval where an
[administration policy](change-governance.md#administrative-changes) asks for it. An approval covers the rule being
replaced as well as the new one. `GET /workspaces/{workspaceId}/retention/preview` shows what a rule would remove at
that moment, by the same conditions that collection uses. It counts content that is unreferenced already and changes
nothing. Every change of the rule, expired release, and deleted version is audited.

Deletion cannot race a new reference. A transaction that adds a reference locks the version and checks that its content
still exists. Publishing a revision and creating a release take the same lock and also require that the version is
confirmed. Collection locks the same row, then decides again in a new statement that sees whatever the previous
holder committed. Expiry and deployment lock the release in the same way. Bytes are deleted only after the decision has
been committed, and the database remembers the object until storage confirms the deletion.
