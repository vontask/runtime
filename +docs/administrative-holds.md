# Administrative Holds and Delegated Quotas

An administrative hold keeps an instance stopped until it is released. It protects data while leaving it in place: files, volumes, and backups stay, but every action that starts an application or changes its runtime state is refused. [fleet-management.md](fleet-management.md) requires such restrictions to work at the workspace, group, and instance levels and to combine by taking the strictest rule. This guide owns holds and delegated quotas. [ROADMAP.md](../ROADMAP.md#native-execution-and-operations) records what is verified.

## Annotated Contents

- [Holds](#holds) - **Mandatory:** Targets, effective rules, permissions, and what is refused.
- [Lifecycle](#lifecycle) - **Mandatory:** Applying, stopping, expiry, release, and recovery.
- [Interfaces](#interfaces) - **Mandatory:** API, CLI, dashboard, bulk operations, and audit.
- [Delegated quotas](#delegated-quotas) - **Mandatory:** Count and storage resources, scope and principal inheritance, concurrency, exemptions, management, and preview.
- [Decisions and limits](#decisions-and-limits) - **Reference:** What is settled and what remains.

## Holds

A hold names exactly one target: a scope (the workspace root, a group, or an application) or one instance. A hold on a scope covers every instance that the scope contains, including instances that join later through an included group, a rule, or scaling. An instance hold covers only that instance. Holds are not inherited configuration: they are a restriction that all applicable holds impose together.

The effective holds of an instance are every unreleased, unexpired hold whose scope is an ancestor of the instance's home, or a group that contains it directly or through another group, plus any hold on the instance itself. The instance is held while at least one of them is active. Releasing one hold leaves the others in force. There is no exemption.

Applying and releasing a hold needs `instance.control` at its target: for a scope, a grant covering that scope without an environment limit, and for an instance the permissions of that instance, including through a group that includes it. The target must be visible; otherwise the request fails with `not_found`. Listing holds needs `instance.read` at the scope of each hold.

While an instance is held:

- starts, restarts, reinstalls, deployments, restores, and any operation that would run the application fail with `instance_held`;
- console and file session requests fail with `instance_held`, and an open session ends with that reason;
- manual backups and backup restores fail with `instance_held`, including one that was waiting to replace data when the hold began; undoing a restore is refused, and deleting the data a restore replaced waits for the release; a backup schedule records its occurrence as `skipped` with code `instance_held`;
- workflow power, command, backup, and deploy steps fail for that instance with `instance_held`;
- volume takeovers fail with `instance_held` when either the receiving instance or the removed one that left the volume is held, and a queued takeover is cancelled when a hold is applied;
- bulk start, restart, and reinstall results record `skipped` with `instance_held` for each held instance.

Stopping, removing, and releasing a hold remain allowed. Reading state and files through ordinary reads, backups, and audit records remains allowed. A hold changes no data and expires nothing, and the retention rule for moved data skips a held instance until the hold ends. A removed instance belongs to no group any more, so only holds on itself, its application, and the homes above it still cover it.

## Lifecycle

A hold records its author, a reason of 1 to 500 characters, and an optional expiry time. Applying a hold is one transaction that authorises the request, takes the workspace hold lock, locks the affected targets in sorted order, inserts the hold, and stops every affected instance: desired running becomes false, queued starts and deployments for it are cancelled with `instance_held`, and a stop operation is queued when an agent can reach it. A second active hold on the same target fails with `hold_active`.

An expired hold is inactive even before its row records the expiry. Creating a new hold for the same target first records any expired hold as released with the system actor and reason `expired`. Releasing marks an active hold released with the releasing principal, time, and optional reason; releasing one that is already released or expired fails with `hold_inactive`. Release does not start an instance; a person starts it again when ready.

The hold and every stop decision commit together with the audit record and event. Every boundary that can run or change an instance checks the effective holds again in the transaction that takes the instance's target lock or starts a session, so a concurrent hold and start cannot both win. A restart of the server or agent changes nothing: holds live in the database, the reconciler keeps held instances stopped and does not start new members, and agents receive only operations that were permitted when queued or claimed. A held instance that still runs, because its stop failed or its agent was away, is stopped again a minute after the last attempt ended.

A hold also refuses relocations and clones, and ends an open one before its switch with `instance_held`. The instance keeps its placement and stays stopped.

A hold does not stop an [import of data from the machine](instance-migration.md#importing-data-of-another-system). An instance that has run before even needs one, because an import runs nothing and the hold shows that somebody keeps the instance stopped on purpose. Releasing the hold during an import leaves the instance blocked until the import ends.

## Interfaces

| Operation | Meaning |
| --- | --- |
| `GET /workspaces/{workspaceId}/holds` | List holds the caller may read, newest first, optionally filtered by `scopeId`, `instanceId`, or `active` |
| `POST /workspaces/{workspaceId}/holds` | Apply a hold to `scopeId` or `instanceId` with `reason` and optional `expiresAt` |
| `POST /workspaces/{workspaceId}/holds/{holdId}/release` | Release an active hold with an optional reason |
| `POST /workspaces/{workspaceId}/bulk-operations` | Actions `hold` and `release` apply or release one hold on each target with a per-instance result |

Instances include their effective holds in reads. The audit log records `hold.applied` and `hold.released` with the target, reason, and expiry, and the event stream publishes those actions; failures are recorded by the contract middleware like every other operation. Holds do not go through an administration proposal: they are an operational restriction like stop, not a change to access or policy.

The CLI uses `runtime hold list`, `runtime hold apply`, and `runtime hold release`, and `runtime bulk hold` and `runtime bulk release`. The dashboard shows an instance's hold, its reason, author, and expiry on the instance and list views, and offers apply and release where the caller has `instance.control`. Scope pages offer a hold for that scope.

## Delegated quotas

Quotas limit what a delegated user or token may create without giving them more access. They are restrictions, not configuration: every applicable quota applies together, and none moves, copies, or grants data.

### Resources and units

Each quota names one resource and one unit. The unit is fixed by the resource.

| Resource | Unit | What is counted |
| --- | --- | --- |
| `instances` | count | Desired replicas of targets in the scope, at least the non-removed instances that exist |
| `backups` | count | Backup records that are not failed |
| `backup_bytes` | bytes | Archive and manifest objects of available and unfinished backups, open restore reservations, and data that a restore or its undo keeps on the machine |
| `applications` | count | Application scopes whose home is in the scope |
| `groups` | count | Group scopes whose home is in the scope |
| `environments` | count | Environments of the workspace, counted only by a quota on the workspace root |
| `templates` | count | Templates held at scopes in the scope, archived ones included |
| `assets` | count | Assets held at scopes in the scope, archived ones included, plus upload reservations for names that do not exist yet |
| `asset_bytes` | bytes | Stored asset version content plus asset upload transfers that have not finished |
| `datastores` | count | Datastore records held at scopes in the scope, archived ones included |
| `workflows` | count | Workflow definitions held at scopes in the scope, disabled ones included |

Counts include archived records because archiving keeps the record and its name history. Only deleting the record, or a state that explicitly releases it below, frees its count. An instance target counts its desired replicas, so scaling up reserves the new slots before the reconciler creates the instances; scaling down releases them at once, and removing an instance releases any replica the target no longer counts. A failed backup releases both its count and its bytes. A restore reserves its archive and manifest sizes from the moment it is requested until it reaches `accepted`, `failed`, or `cancelled`; `restored` and `accepting` still reserve because the staged archive and list remain on the machine until acceptance. An asset upload reserves its declared size and a new asset name until it finishes, and cancellation, expiry, or failure releases both. Unfinished backup bytes reserve their transfer size when known; a backup that would exceed a byte limit when it becomes available fails with `quota_exceeded` instead of becoming available, and its failed record releases the reservation.

Ports, databases and accounts created inside a datastore, backup and workflow schedules, secrets, tokens, roles, grants, releases, revisions, operations, and audit records have no quota resource. Ports are bounded by the instance quota and placement; schedules belong to the policy or workflow that owns them; access records are governed by delegation and approval; releases and revisions are immutable history. Collecting unreferenced asset content or deleting a backup object releases bytes; retention itself is never blocked by a quota.

### Scope, principal, and combination

A quota belongs to a scope (the workspace root, a group, or an application) and optionally one principal: a user or an API token. Unscoped quotas apply to every principal. A user quota applies to that user and to every token the user owns in the workspace, and its usage includes resources authored by the user and by those tokens. A token quota applies only to that token as an additional cap; it never affects the owner's sessions or the owner's other tokens. Quotas attached to another user or another token have no effect on a caller.

Quotas inherit through homes like configuration. A quota applies to a creation at a scope when its scope is the creation scope or an ancestor of it, and when its principal is unscoped or matches the caller as above. All applicable quotas apply, including different resources independently. For counts and bytes alike, a creation succeeds only if every applicable quota has room for the requested amount, so the tightest remaining room decides. A workspace quota therefore applies to everyone, a group or application quota limits only creations in that subtree, and a stricter descendant or principal quota tightens it further. Usage for a quota on a scope counts resources whose own scope lies in that subtree; it never counts a sibling scope or an included group outside the homes path.

### Enforcement, concurrency, and exemptions

Enforcement checks happen in the transaction that creates the resource, before its row is visible. The transaction locks every applicable quota row in a stable order and counts committed resources plus the requested amount and the reservations described above. Two concurrent requests for the last slot therefore cannot both succeed: the second waits for the quota row, then sees the first transaction's result. A change of a quota's limit or its deletion locks the same row. Updates to a target's replica count use the target's locked row and the quota rows together.

System actors are exempt: server reconciliation, retention and cleanup, agent protocol work, background expiry, and work explicitly attributed to the system principal create resources without quota checks. Background work that runs in a user's or token's name, including scheduled backups, workflow backup steps, restores, and imports, is checked in that principal's name and fails with `quota_exceeded` when refused. Agents and unknown principals are exempt because they cannot create delegated resources. Deleting, archiving, cancelling, failing, and collecting are never refused by a quota.

Refusal is HTTP `409` with code `quota_exceeded`. Its message states the resource and limit, and its details carry `resource`, `unit`, `limit`, `used`, `scopeId`, and `requested` when greater than zero. It never includes another principal's identity, another scope, or a quota id. The contract middleware records the refused action with code `quota_exceeded`; the audit details carry the same safe fields. A backup that fails the byte check when it would become available records `backup.failed` with code `quota_exceeded`. Management changes record `quota.created`, `quota.updated`, and `quota.deleted` with the resource, limit, source scope, and principal when one is named.

### Management and preview

Changing, creating, or deleting a quota needs `policy.manage` at the quota's scope. An `administration` policy that covers the scope can also require approval, in which case the change is proposed as [change-governance.md](change-governance.md#administrative-changes) defines and the direct endpoint fails with `approval_required`. Listing quotas needs `policy.manage` somewhere in the workspace and shows only quotas at scopes where the caller holds it. A named principal must be a member of the workspace or one of its tokens; otherwise the request fails with `422` `principal_invalid`. A duplicate quota for the same scope, principal, and resource fails with `409` `quota_exists`. Limits are non-negative integers; zero refuses all new use of that resource while leaving existing resources in place.

`GET /workspaces/{workspaceId}/quotas` lists quota definitions newest first, optionally filtered by `scopeId`, `principalKind`, `principalId`, and `resource`. `POST` creates one from `scopeId`, optional `principalKind` and `principalId`, `resource`, and `limit`; `PUT /quotas/{quotaId}` changes its limit; `DELETE /quotas/{quotaId}` removes it. `GET /workspaces/{workspaceId}/quotas/preview` previews a scope and a principal, defaulting to the caller, and needs `policy.manage` at the previewed scope. It returns every resource with the applicable limits that the caller may manage: `quotaId`, source scope and path, source principal when any, `limit`, `used`, and `remaining`. Limits on scopes where the caller lacks `policy.manage` are omitted from the preview (they still enforce), so hidden scopes and principals never leak limits or usage. Resources without an applicable visible limit are listed with an empty limits array.

The CLI uses `runtime quota list`, `runtime quota set`, `runtime quota update`, `runtime quota delete`, and `runtime quota preview`. The dashboard has a Quotas settings panel for callers holding `policy.manage`, showing configured quotas with their source scope and principal, usage and remaining room from the preview, and controls to add, change, and remove limits.

## Decisions and limits

- Holds cover scopes and instances, not environments. A hold on an application stops every instance of that application in every environment.
- Expiry is evaluated against the server's database clock; no background job deletes expired holds, so their history stays readable.
- Bulk hold requires one reason for all targets and uses the same hold lock per target. An instance already held for that target ends skipped with `hold_active`; other instances still receive the hold.
- Only files, data, and backups are kept automatically; a hold does not prevent an explicit retention deletion or instance removal.
- A user quota covers the user's own sessions and tokens because a token cannot be a way around the user's limit. A token quota is only an additional cap on that token.
- All desired replicas of one target count against the principal who last changed its replica count. Existing targets without a recorded author count only against scope-wide quotas until somebody changes their replicas.
- Resources created before quotas or before an author was recorded count against scope-wide quotas, never against a named principal's quota.
- Archived environments, templates, assets, and datastores continue to count while their records exist, because restoring them is immediate. The limit belongs to the retained record, not to its current visibility.
- Backup byte limits cannot know an archive's size before the agent reports it. Creation requires at least one byte of room, an unfinished backup reserves the transfer size once known, and becoming available checks the full archive and manifest size under the quota lock. A backup that loses that final check fails with `quota_exceeded` instead of becoming available.
- Ports, schedules, databases, and access records are excluded from quotas for the reasons in [Resources and units](#resources-and-units).
