# Audit Log

The audit log records who or what attempted a consequential action, what it affected, and how it ended. It is always on,
whether or not a workspace has policies, and no setting disables it.

## Annotated Contents

- [Coverage](#coverage) - **Mandatory:** Actions and outcomes that must be recorded.
- [Attribution](#attribution) - **Mandatory:** Actor kinds and changes with no known author.
- [Reliability](#reliability) - **Mandatory:** What happens when a record cannot be written.
- [Integrity](#integrity) - **Mandatory:** Append-only storage, sealing, signatures, detected attacks, and health.
- [Retention and access](#retention-and-access) - **Mandatory:** Pruning, readers, and what an export proves.

## Coverage

Authentication, permission, configuration, secret, policy, proposal, deployment, provisioning, reconciliation,
operation, agent, and audit-setting changes are recorded with an outcome of `succeeded`, `failed`, or `denied`. Reading
a secret value or exporting the audit log is also recorded. Ordinary reads are not.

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
was not proven. A live edit found by an agent is recorded with an `unknown` actor and the agent as its reporter. Runtime
never guesses an author from file ownership, timing, or whoever last signed in. Names are copied when the record is
written so later renames do not rewrite history.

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
public key.

A checkpoint signs these values, joined by line feeds: `vontask-runtime:audit:1`, purpose, key ID, chain, sequence,
hash, and time. The purpose is `head`, `prune`, `retention`, or `export`, so one statement can never pass for another.
The sealer signs the newest link after every batch and keeps a checkpoint after 1,000 records or five minutes.

Before it extends or prunes a chain, the sealer checks that this installation signed the newest link. It never vouches
for a chain it does not recognise. That chain stays unsealed and unhealthy until its original state is restored.
Runtime has no command that restarts a broken chain, and replacing the master key has the same effect.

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
| Roll the whole chain back to an earlier signed state, or erase it | Only by a server that has sealed or verified the later state since it started, or with an exported checkpoint |

Someone who holds both the database and the master key can rebuild everything, and only copies outside Runtime reveal
it. Organisations that must defend against their own Runtime administrators need checkpoints and exports in storage
those administrators do not control.

A server remembers the highest sequence it has seen. Restart every server after restoring a database backup, or they
report the restored chains as cut short.

### Health

`GET /healthz/audit` returns 204, or 503 when auditing needs attention, and gives no reason because it needs no
credential. It fails when a record has waited 60 seconds to be sealed, a chain is broken, or the answering process
lost a refusal within the last hour. `GET /audit/health` gives installation administrators the numbers: waiting
records, sealing lag, broken chains, failed checks, and lost refusals. The last two count since the process started.
Readiness does not depend on them, because stopping every server would not repair the log.

## Retention and access

Each workspace and the installation have a retention limit in days. The default keeps everything, and the minimum is
30 days. Pruning removes only the oldest sealed records, stops at the first one that is young enough, and leaves a
signed checkpoint from which the rest still verifies. It verifies the records first, so it never removes evidence of
tampering. Changing the limit, pruning, and exporting are recorded.

| Operation | Permission |
| --- | --- |
| List or export workspace records | `audit.read` on any scope. Only records within the grant are returned. |
| Verify, or read the checkpoint or retention limit | `audit.read` for the whole workspace, because they cover every record |
| Change a workspace's retention limit | `policy.manage` for the whole workspace, and approval where an administration policy asks for it |
| Any of these for the installation, and audit health | Installation administrator |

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

Automatic delivery to external systems is planned. It will be at least once, and each record's ID lets the receiver
discard duplicates.
