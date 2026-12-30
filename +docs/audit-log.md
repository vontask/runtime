# Audit Log

The audit log records who or what attempted a consequential action, what it affected, and how it ended. It is always on,
whether or not a workspace has policies, and no setting disables it.

## Annotated Contents

- [Coverage](#coverage) - **Mandatory:** Actions and outcomes that must be recorded.
- [Attribution](#attribution) - **Mandatory:** Actor kinds and changes with no known author.
- [Reliability](#reliability) - **Mandatory:** What happens when a record cannot be written.
- [Integrity](#integrity) - **Mandatory:** Append-only storage, sealing, and its limits.
- [Retention and access](#retention-and-access) - **Mandatory:** Pruning, readers, and independent copies.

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
| `unknown` | A change found outside Runtime |

A live edit found by an agent is recorded with an `unknown` actor and the agent as its reporter. Runtime never guesses
an author from file ownership, timing, or whoever last signed in. Names are copied when the record is written so later
renames do not rewrite history.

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

A background sealer orders committed records by workspace and stores for each a sequence number and
`SHA-256(previous hash, canonical record)`. Sealing after commit keeps unrelated changes from waiting on one lock. A
verification request recalculates the chain and reports the first mismatch.

The sealer periodically signs a checkpoint of the latest sequence and hash. A chain stored only in Runtime's database
can be rebuilt by someone who controls both that database and the signing key. Records are also unprotected for the few
seconds before they are sealed. Organisations that must defend against their own Runtime administrators need checkpoints
and records delivered to storage those administrators do not control.

## Retention and access

Retention is configured per workspace and defaults to keeping everything. Pruning removes only the oldest sealed prefix
and leaves a signed checkpoint from which the rest still verifies. Changing retention or export settings is itself
audited.

Reading requires `audit.read`, which can be granted without any permission to change resources through the `auditor`
role. A scoped grant returns only records for that scope and its descendants. Exports use the same filter and stream
newline-delimited JSON in sequence order. External delivery is at least once, and each record's ID lets the receiver
discard duplicates.
