# Audit Log

The audit log records who or what attempted a consequential action, what it affected, and how it ended. It is always on,
whether or not a workspace has policies, and no setting disables it.

## Annotated Contents

- [Coverage](#coverage) - **Mandatory:** Actions and outcomes that must be recorded.
- [Attribution](#attribution) - **Mandatory:** Actor kinds and changes with no known author.
- [Reliability](#reliability) - **Mandatory:** What happens when a record cannot be written.
- [Integrity](#integrity) - **Mandatory:** Append-only storage, sealing, signatures, detected attacks, and health.
- [Breaks and segments](#breaks-and-segments) - **Mandatory:** How a damaged or restored log continues, and what stays visible.
- [Retention and access](#retention-and-access) - **Mandatory:** Pruning, readers, and what an export proves.
- [Delivery](#delivery) - **Mandatory:** Sending records to other systems, their identity, and endpoint restrictions.

## Coverage

Authentication, permission, configuration, asset, retention, secret, policy, proposal, deployment, provisioning,
reconciliation, operation, agent, webhook, and audit-setting changes are recorded with an outcome of `succeeded`,
`failed`, or `denied`. Reading a secret value or exporting the audit log is also recorded, and so are console sessions,
commands, and access to live files, as `instance-sessions.md` defines. Storing or deleting the access to an image
registry is recorded with its host, and deleting the data of a removed instance with the names of the volumes.
A file request that a [protected path](instance-sessions.md#protected-paths) refuses is recorded as a denied file action
with `path_protected`. A policy that a clone receives is recorded as `policy.created` and names the instance it was
copied from. A volume that an instance takes over is recorded with both instances, and the versions and imports of a template with their
digest. A transfer is recorded when it begins, is paused or resumed, and ends, as `file-transfers.md` defines, and an
import from DVC when it begins and ends. Archiving, restoring, and deleting a scope are each one record with its path
and the number of scopes covered. Requesting a search for unmanaged files, and importing, dismissing, or reading one of
them, is recorded for each application and environment. A preview of a conversion between plaintext and secrets is
recorded, and its publication once for each variable, as `sensitive-values.md` defines. A credential that somebody keeps
in configuration is recorded as `credential.allowed`, and one in an asset as `asset.credentials_allowed`, with the path
and key. Changed update settings, checks for releases, and the start, pause, resumption, cancellation, and end of an
update are recorded in the installation's log as `update.*`, and the result for an agent as `agent.update_finished` in
the log of its workspace. Ordinary reads are not.

A record contains the time, actor, action, resource, scope, environment, outcome and code, request correlation ID,
relevant revision, release, or operation, and the policy versions that decided it. It names secrets and versions, never
values. Error text from applications and providers is not copied into a record because it may contain credentials.

## Attribution

| Actor | Meaning |
| --- | --- |
| `user` | A signed-in person |
| `token` | A service credential, with the user who created it |
| `agent` | An enrolled agent acting on its own report or operation |
| `integration` | An external system connected to Runtime |
| `system` | Runtime's own scheduled work |
| `unknown` | A change found outside Runtime, or a caller who proved no identity |

A rejected sign-in or credential has an `unknown` actor and the caller's network address, because the claimed identity
was not proven. A token used from outside its networks is named, because it did prove itself, and the refusal is in its
workspace's log. A contradiction between an operation and the evidence of its agent is recorded as
`operation.contradicted` by `system`, with the agent as the reporter. Access given or taken by a provider's groups is
recorded as `system` with the mapping, as are `agent.offline` and `agent.online`. A live edit found by an agent is recorded with an `unknown` actor and the agent
as its reporter. Runtime never guesses an author from file ownership, timing, or whoever last signed in. Names are
copied when the record is written so later renames do not rewrite history. Background work in the name of a token
records the token's owner as well, also when the work itself knows only the token.

## Reliability

- A successful change and its record commit in one transaction. If the record fails, the change is rolled back and the
  request fails with `audit_unavailable`.
- A secret value or export is returned only after its record commits.
- A denied or failed action is recorded in a separate transaction, because its own was rolled back. The action stays
  refused if that write fails, and the failure is logged and counted.
- Repeated identical denials from one actor are combined into one record with a count for a short period, so an attacker
  cannot exhaust storage.
- Agents journal local events before acting and deliver them after an outage, as `disconnected-operation.md` defines.
  Late events, gaps, and altered repeats are visible in the log.
- An agent result is acknowledged only after its record commits. The agent retries until then.

## Integrity

A database trigger rejects updates and deletes on audit records. Records have no cascading foreign keys and survive the
deletion of what they describe.

### Chains

Each workspace has its own chain. Records that belong to no workspace, such as sign-ins and setup, form the
`installation` chain. A background sealer gives every committed record a sequence number and the hash
`SHA-256(previous hash || canonical record)`. The first record follows a hash of 32 zero bytes.

A trigger queues each record in the transaction that writes it. A queued record becomes visible only when it commits,
so a transaction that commits late is sealed late but never skipped, and it does not hold back the others. Sequence
order is therefore commit visibility, not strict time. Within one batch, records follow their transaction and ID.
Every server replica runs a sealer. They lock chains, never records, so changes do not wait for sealing.

The canonical record is JSON without whitespace. Object members are sorted by the bytes of their names. Strings are
UTF-8 and escape only the quotation mark, the backslash, and characters below U+0020, the last as `\u` and four
lowercase digits. Times are UTC with six decimal places. A column without a value has no member. The `version` member
is `1`, and any change to the members or their encoding needs a new version. The record holds every stored column,
including the transaction and the scope lineage.

### Signatures

The signing key is Ed25519 and is derived from the installation's master key with HKDF-SHA256, so the database never
holds it. The key ID is the first 8 bytes of the public key's SHA-256 in hexadecimal. `GET /audit/key` returns the
public key and the statements that link it to earlier and later ones. `key-rotation.md` defines a change of key.

A checkpoint signs these values, joined by line feeds: `vontask-runtime:audit:1`, purpose, key ID, chain, sequence,
hash, and time. The purpose is `head`, `prune`, `retention`, `export`, `restart`, `endorse`, or `succeed`, so one
statement can never pass for another. The last two hold another public key instead of a hash.
The sealer signs the newest link after every batch and keeps a checkpoint after 1,000 records or five minutes.

Before it extends, prunes, or signs a chain again, the sealer checks that this installation signed the newest link and
that nothing it remembers is missing. It never vouches for a chain it does not recognise. That chain stays unsealed and
unhealthy until its original state is restored or somebody restarts it.

### Verification

A verification recalculates one chain from a single database snapshot and reports the first mismatch. A caller can
supply a checkpoint saved earlier, which must still be part of the chain. Runtime also verifies each chain daily. A
mismatch marks the chain, writes an `audit.verification_failed` record, and is logged. A mismatch with a supplied
checkpoint is only reported, because the caller may have supplied a wrong one.

Someone who controls the database but not the master key:

| Attack | Detected |
| --- | --- |
| Edit any column of a sealed record | Yes, at that record |
| Delete, insert, or reorder sealed records or seals | Yes, at the first affected sequence |
| Delete records from the end | Yes, unless the whole chain is rolled back as described below |
| Rebuild the chain without the signing key | Yes |
| Prune, or shorten the retention limit, directly in the database | Yes, and the server does not obey the limit |
| Delete a record before it is sealed, but not its queue entry | Yes, as `audit.record_missing` with the number lost |
| Delete a queue entry, but not its record | Yes, as an unsealed record |
| Delete both before sealing, or edit a record before sealing | **No** |
| Insert an invented record through the normal path | **No**, the sealer cannot tell it from a real one |
| Roll the whole chain back to an earlier signed state, or erase it | By a server that has sealed or verified the later state since it started, or with an exported checkpoint. Once a server finds it, every other one does too |
| Change what an accepted break left behind, or the account of that break | Yes |

Someone who holds both the database and the master key can rebuild everything, and only copies outside Runtime reveal
it. Organisations that must defend against their own Runtime administrators need checkpoints and exports in storage
those administrators do not control.

### Health

`GET /healthz/audit` returns 204, or 503 when auditing needs attention, and gives no reason because it needs no
credential. It fails when a record has waited 60 seconds to be sealed, a chain is broken, an installation-wide
destination does not accept records, or the answering process lost a refusal within the last hour. `GET /audit/health`
gives installation administrators the numbers: waiting records, sealing lag, broken chains, failing destinations, failed
checks, and lost refusals. The last two count since the process started. Readiness does not depend on them, because
stopping every server would not repair the log.

## Breaks and segments

A chain that cannot be continued goes on in a new segment. Nothing stored is changed or removed. Runtime signs an
account that says, for every closed segment, how far it is proven, and holds a digest of the rows after that point. The
new segment starts from the hash of that account, so no later record verifies without it, and a later change to an
accepted range is found.

A verification of such a log can be `valid`, but never `intact`. It lists each segment and break with the cause, code,
place, reason, and who accepted it. A complete export carries the same account and marks records without proof as
`unproven`. A sequence below the start of the new segment is never used again, so a lost record cannot share its number
with a new one. Each segment starts after a multiple of 1,000,000,000.

| Cause | When |
| --- | --- |
| `review` | Somebody accepted the damage that a verification found |
| `restore` | The database was restored, moved, or recovered to an earlier time |
| `key` | A lost master key was abandoned |

### Restarting after review

A restart requires `policy.manage` for the whole workspace and a reason, and an administration policy can require its
approval. For the installation's log it requires an installation administrator. The request names the code and sequence
of the problem that was reviewed. Runtime verifies the log again and refuses with `audit_break_changed` if it finds
another problem, so nobody accepts damage they have not seen. Records that no seal protected are sealed in the new
segment and counted as strays.

Before restarting, export the log and compare it with a backup. The accepted range can never be proven afterwards.

### Database restores

Runtime identifies the database by its cluster, timeline, and object IDs. When a chain was last sealed under another
identity, records may have been lost, so the sealer starts a new segment by itself and records `audit.restarted`. It
skips this only when the running process sealed the same newest record, as after a failover that lost nothing. A chain
that is also damaged waits for a review.

A restore that keeps the identity, such as a snapshot of the data directory, is found by any server that ran before and
after it. That server stores the last link it sealed, and then every server refuses to continue the chain until it is
restarted under review. **Runtime cannot find such a restore when every server was restarted too.** Only a checkpoint or
record kept elsewhere shows it.

## Retention and access

Each workspace and the installation have a retention limit in days. The default keeps everything, and the minimum is
30 days. Pruning removes only the oldest sealed records, stops at the first one that is young enough, and leaves a
signed checkpoint from which the rest still verifies. It verifies the records first, so it never removes evidence of
tampering. It also stops before records that a break left unproven, and before records that an enabled destination has
not accepted. Changing the limit, pruning, and exporting are recorded.

| Operation | Permission |
| --- | --- |
| List or export workspace records | `audit.read` on any scope. Only records within the grant are returned. |
| Verify, or read the checkpoint or retention limit | `audit.read` for the whole workspace, because they cover every record |
| Change a workspace's retention limit, restart its log, or manage its destinations | `policy.manage` for the whole workspace, and approval where an administration policy asks for it |
| Any of these for the installation, and audit health | Installation administrator |

A reader can narrow the listing and the export to one group or instance. A group covers what its scope holds, what lives
below it, what it includes at the time of the request, and the operations on those instances. The filter only selects
among records that the reader may read in any case, so the records of an included member need `audit.read` where that
member lives. Current membership decides: records of a member that has left are no longer listed. A group that the
reader cannot see is reported as missing.

The `auditor` role grants `audit.read` without any permission to change resources. Administering the installation gives
no access to a workspace's records.

### Exports

An export is newline-delimited JSON in sequence order: a `header`, a `pruned` checkpoint when older records were
removed, one `record` line for each record, the `checkpoint` of a complete file, and a signed `trailer` that covers
every byte before it. It holds sealed records only, up to the newest one when it started. A caller continues later
with the last sequence received. The export is recorded before its first byte is sent.

The header states what the file proves:

- `complete: true` needs access to the whole chain and no filter. The file carries hashes and proves that no record in
  its range is missing or altered.
- `complete: false` marks every other export. The trailer proves that Runtime exported exactly these records. It does
  not prove that nothing was left out. Gaps in the sequence numbers show how many records the reader did not receive.

A file without a trailer was cut short. The command-line client verifies a file with only the public key. Obtain that
key separately from the file, since whoever replaces both can make any file verify.

## Delivery

Runtime can send sealed records to HTTPS endpoints, to buckets in S3-compatible storage, and to one operator stream,
which is a file or standard output. A workspace's destination receives that workspace's log, and an installation
destination receives the installation's log. The stream receives every log. Webhooks are separate: they announce events, as `event-webhooks.md` defines, and carry no
audit records.

A batch is newline-delimited JSON of up to 500 records or about 1 MiB. Each line has a `type`, `chain`, and `sequence`:

| Type | Meaning |
| --- | --- |
| `record` | The sealed record and its hash |
| `missing` | A sealed record that was deleted from the database |
| `break` | A new segment starts here, with the reason |
| `pruned` | Records up to here were removed before this destination received them |

**`chain` and `sequence` identify a line.** Delivery is at least once and in order. The position moves only after the
receiver accepted the batch, so a crash repeats it and the receiver must discard what it has. One server at a time
delivers to a destination under a lease.

A failure delays delivery and never blocks the actions that write records. Runtime retries after up to five minutes for
as long as the destination exists. The state, the code of the latest failure, and the number of waiting records are
visible through the API. The third failure in a row is recorded as `destination.failed`, and the next success as
`destination.recovered`.

Undelivered records are not pruned while the destination is enabled. The stream counts until no server has written it
for a day. Disabling or deleting a destination gives up that protection.

### Formats

An HTTPS destination has one format, which cannot be changed later. `chain` and `sequence` remain available in every
format.

| Format | Request | `chain` and `sequence` |
| --- | --- | --- |
| `ndjson`, the default | The lines above as `application/x-ndjson`, with a bearer token | Members of each line |
| `splunk_hec` | One event envelope for each line, for `/services/collector/event`, with `Authorization: Splunk` | Members of `event`, and indexed `fields` |
| `ecs` | One Elastic Common Schema 9.6.0 document on each line, with a bearer token | `vontask.audit.chain` and `event.sequence` |

- A Splunk destination needs a token. A batch counts only when the collector answers 2xx with status code 0; otherwise
  delivery fails as `unacknowledged` or `rejected`. Envelopes carry the record's time, the source `vontask-runtime`, and
  the source type `vontask:runtime:audit`. Indexer acknowledgement is not supported, so switch it off for the token.
- An ECS document keeps the whole line in `event.original` and the record's hash in `event.hash`. The outcomes
  `failed` and `denied` are both `failure`, and `vontask.audit.outcome` keeps the difference. Lines without a record
  take the time of sending as `@timestamp`. It is meant for an HTTP input such as Logstash or Elastic Agent, not for
  the Elasticsearch bulk API.

### Buckets

A bucket destination writes each batch as one gzip object of newline-delimited JSON, named
`<prefix>/<chain>/<first>-<last>.ndjson.gz`, where `chain` is the workspace's ID, or the zero UUID for the
installation, and the numbers are the range of sequences after the position, padded to 20 digits.

- The end of a batch is stored before it is written, so a repeat after a lost response or a restart has the same name
  and content, however many records were sealed meanwhile. Switching a destination off forgets it.
- Runtime reads the name first. It writes only a free name, with `If-None-Match: *`, then reads the object back and
  compares its unpacked content. Delivery fails as `object_conflict` when the name holds anything else, and as
  `verify_failed` when the object does not read back. Runtime never replaces or deletes an object. Resolve a conflict by
  examining the object; to continue elsewhere, add a destination with another prefix.
- The key needs `s3:PutObject`, `s3:GetObject`, and `s3:ListBucket`, without which Amazon S3 does not say that a name is
  free. The secret access key is the destination's credential. The access key and the secret can be replaced; the
  address, bucket, and prefix cannot.
- `lockDays` asks object lock to keep each object that long, in `governance` or `compliance` mode, and needs
  `s3:PutObjectRetention` and a bucket with object lock switched on.
- Storage that ignores `If-None-Match` is protected only by the read before the write. Use object lock or versioning
  where other writers have access.

### Endpoints and storage addresses

- An endpoint accepts a batch with a 2xx status. Redirects are not followed, and no proxy is used.
- The address must be HTTPS, without a user, query, or fragment. Runtime connects only to public addresses and checks
  the address it dials after resolving the name. An operator can allow private networks with
  `RUNTIME_DELIVERY_NETWORKS`, a comma-separated list of CIDR ranges.
- The same rules apply to the address of a bucket's storage.
- The credential is encrypted under the master key, renewed when the key changes, and never returned. Audit records name only
  the host of an endpoint, because some receivers put a token in the path.
- Text from the receiver is never stored or logged.
- An administration policy governs whether a destination is enabled, and its deletion. Create it disabled, then propose
  to enable it.

### Operator stream

`RUNTIME_AUDIT_STREAM` is a file path or `stdout`. The file is opened for each batch, so a log shipper can rotate it.
With several servers, each batch goes to the server that delivers it, so collect the stream from all of them. A crash
can leave one incomplete line, which the next write ends before it repeats the batch.
