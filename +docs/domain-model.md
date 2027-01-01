# Domain Model

Every concept below has a stable UUID. Names and slugs may change without affecting identity, history, or permissions.

## Annotated Contents

- [Concepts](#concepts) - **Mandatory:** The vocabulary used in code, the API, and the dashboard.
- [Server UUID](#server-uuid) - **Mandatory:** The identity that an application from a panel sees, and who keeps it.
- [Desired and observed state](#desired-and-observed-state) - **Mandatory:** Two records that must never overwrite each other.
- [Scopes](#scopes) - **Mandatory:** The tree that carries both inheritance and permissions.
- [Archiving and deleting](#archiving-and-deleting) - **Mandatory:** Taking a scope out of use, restoring it, and what remains of it.
- [Drafts and revisions](#drafts-and-revisions) - **Mandatory:** Atomic publication and optimistic conflicts.
- [Reverting](#reverting) - **Mandatory:** Returning to a revision or undoing one, and what is left out.
- [Permissions](#permissions) - **Mandatory:** Roles, grants, delegation, and impact-based authorisation.

## Concepts

| Concept | Meaning |
| --- | --- |
| Workspace | Isolation boundary for resources, permissions, secrets, operations, and history |
| Scope | A node in the workspace tree: the workspace root, a group, or an application |
| Home | The one scope in which a group or application lives, and from whose path it inherits configuration |
| Included | Being in a group without living there, for operations and access only, as `groups.md` defines |
| Application | A leaf scope describing something that can run |
| Environment | A user-defined name such as Preview or Production AU. Its name never implies behaviour |
| Entry | One versioned item of configuration held at a scope, optionally for one environment |
| Asset | A named file with immutable versions, held at a scope and stored outside the database |
| Draft | Unpublished changes to entries |
| Revision | An immutable, numbered publication of a draft within a workspace |
| Release | The resolved, immutable result of a revision for one application and environment |
| Target | The operational settings of an application in an environment: replicas, provider, placement, and active release |
| Instance | One running copy of an application in an environment, placed on an agent |
| Agent | An enrolled execution process on a machine |
| Deployment | A rollout of one release across a target's instances |
| Operation | One durable unit of work for one instance |
| Proposal | A submitted draft or administrative change awaiting or carrying decisions |
| Policy | A versioned rule on approval or live changes, inherited through scopes |
| Role | A built-in or workspace-defined set of permissions |
| Grant | A role held by a user or token at a scope, optionally for one environment |
| Volume | A directory that belongs to one instance, which no release changes and which outlives the instance |
| Registry | A workspace's access to the image registry at one host |
| Template | A reusable description of an application with immutable versions, which configuration pins, as `application-templates.md` defines |
| Secret | A named, encrypted value held at a scope, optionally for one environment. Its versions are immutable |
| SSH key | A personal public key attached to an account for SFTP sign-in, which can expire or be removed |

An environment is not a machine: one agent may host several environments. A deployment is an attempt to change state,
whereas an instance's release is what the agent last confirmed.

## Server UUID

Applications made for Pterodactyl or Pelican can derive licences, data paths, or file names from the UUID of their
server, which they read from `P_SERVER_UUID`. An instance therefore has a server UUID that the application sees. It is
the instance's own ID unless somebody chose another one. Runtime itself never identifies an instance by it.

| Event | Server UUID |
| --- | --- |
| Import from a panel | The UUID of the server, as [panel-imports.md](panel-imports.md#ports-limits-and-identity) defines |
| Relocation, redeployment, rollback | Unchanged, because the instance is the same |
| Clone, further replica | The new instance's own ID, never that of its source |
| Removal | A chosen UUID becomes free for another instance |

Two present instances of a workspace can never have the same one. A chosen UUID that is another instance's server UUID
or ID is refused with `server_uuid_taken`. Other workspaces are not checked, since a refusal would reveal what exists
there.

`PUT /workspaces/{workspaceId}/instances/{instanceId}/server-uuid` changes the value and needs `instance.read` and
`target.write`. Leaving `serverUuid` out returns to the instance's own ID. The change is audited as
`instance.server_uuid_changed`. It reaches the application with the next deployment, and the instance reports it as
`pending` until a deployment that began after the change has succeeded. A restart does not apply it, as
[application-templates.md](application-templates.md#panel-variables) explains.

## Desired and observed state

Users and schedulers write desired state: replicas, the active release, and whether an instance should run. Only agent
reports write observed state: the process state, confirmed release, and report time. Neither side overwrites the other's
record. Readers compare them and show both when they differ. Observed state older than the report deadline is `unknown`.

## Scopes

A workspace has one root scope. Groups may contain groups and applications. Applications contain nothing. Slugs are
unique among siblings and form a readable path such as `bukkit/practice/lobby`. APIs return paths for display and accept
IDs for identity.

The parent of a scope is its home. A group can also include scopes and instances that live elsewhere, which never
affects configuration. [groups.md](groups.md) defines both.

Moving a scope changes what it inherits, so it publishes a revision and is authorised as an edit to everything beneath
it. A revision includes the tree as it was. Permissions and governance always use the present tree. Renaming a scope
changes no configuration and publishes nothing, because releases contain no slugs.

## Archiving and deleting

An application or a group is archived together with everything in use that lives beneath it. The root cannot be. This
needs `scope.manage` at the scope. For a group in which nothing lives, `group.manage` is enough.

An archived scope is out of use and keeps everything it holds:

- Ordinary lists leave it out. A list that asks for archived scopes includes it.
- Its settings, secrets, targets, and releases cannot be written, deployed, or scaled. Such a request fails with
  `scope_archived`. Reading remains possible with the same permissions.
- It takes no part in resolution for a preview or publication, so it can neither block one nor appear in its impact. A
  draft that still changes it cannot be published until those changes are removed. Older revisions show it as before.
- Groups that include it, and rules that would match it, receive nothing from it, and access to its instances through
  those groups ends.
- Its slug stays taken, so that it can return to the same path.

Archiving is refused with `scope_in_use` while a target beneath it wants instances or an instance has not been removed.
The request can ask to retire them, which also needs `target.write`. Every target is then scaled to zero, and agents
remove the instances as after any other scaling, with their data retained. Unfinished deployments are cancelled in any
case.

**Restoring** brings back what was archived in the same step. A scope beneath it that had been archived before stays
archived. If the group that it lives in is archived, that group comes first, and the request fails with `home_archived`.
The configuration of every restored application is resolved in the present tree, because its groups may have changed or
moved. A violation refuses the restoration with `configuration_invalid`, unless the request allows it so that the
configuration can be repaired afterwards. Restoring publishes no revision and starts nothing. Targets keep zero
replicas, and access that groups gave to its instances is assessed again.

**Deleting** is possible only for an archived scope from which every instance has been removed. It needs the exact path
as confirmation, and the same permission at its home as well. Everything beneath it is deleted with it, and nothing can
be restored. A tombstone remains with its ID, kind, name, and path, so that revisions, releases, deployments, and audit
records stay readable and keep their place in permissions. Grants, group mappings, inclusions, rules, and policies at
the scope end. Its assets and templates are archived, and its secrets stay encrypted for old releases but are no longer
listed. Its slug becomes free, so several tombstones can have the same path.

These three are [administrative changes](change-governance.md#administrative-changes). Each covers a whole subtree in
one transaction, so many scopes are archived at once by archiving the group that they live in. They are not
[bulk operations](fleet-management.md#bulk-operations), which record a result for each instance and carry on after a
failure. A scope is not an instance, and each archived scope is governed as one change.

## Drafts and revisions

A draft records the workspace revision it began from. Publishing takes the workspace's publication lock, rejects the
draft with `conflict` if any entry it touches changed after that base, and then writes all of its changes under the next
revision number. Changes to entries the draft did not touch never conflict.

A move since the base also conflicts if it changes what the draft does, for example because another application now
inherits the drafted file. The conflict names the change and the revision of the move. It is found by resolving the
draft in both trees, so a draft whose outcome is the same in both is published as usual. As with any conflict, the change
has to be made again in a new draft, whose author then sees its effect in the present tree.

Publication also resolves every affected application and environment. It rejects a draft that introduces a violation,
but allows one that leaves an existing violation in place so that unrelated work is not blocked. Archived environments
are not resolved.

Only its author can edit a draft, and only while it is `open`. A `submitted` draft belongs to a proposal, as
`change-governance.md` defines. Anyone may publish it who can publish every change in it. Everyone who added, edited, or
removed a change is kept as a contributor, even after that change is replaced.

The configuration at revision `N` is, for each entry, its latest version numbered `N` or lower, in the tree as revision
`N` left it. Revisions are never rewritten or removed.

An entry's key is its scope, optional environment, kind, and path. At one scope and environment, a path has at
most one of `file`, `asset`, `patch`, or `exclusion`. Those kinds share one conflict key, so replacing a file with a
patch conflicts with a concurrent edit to the file.

## Reverting

Reverting creates an ordinary draft with the changes that bring earlier content back. The draft is previewed, checked
for conflicts, proposed, and published like any other, so its publication is a new revision. It restores entries and
never homes, and is validated against the present tree. There are two modes:

- `restore` returns every entry to its content at revision `N`, including what later revisions changed. An entry that
  did not exist at `N` is deleted.
- `undo` takes back what revision `N` alone wrote. An entry returns to its version before `N`, or is deleted if it had
  none. If a later revision changed the entry again, it is left out as `changed_since`, because undoing `N` would
  discard that edit. If the later edit already returned it to the earlier content, there is nothing to do.

A revert can be limited to a scope with everything beneath it, in the present tree. What the scope inherits from above
is not touched, because those entries reach other scopes too. It can also be limited to an environment, which covers
only the entries limited to that environment. A revision that moved a scope wrote no entries, so undoing it fails with
`revision_moved`. Move the scope back instead.

The draft starts from the latest revision, and its author is whoever asked for it. It contains only entries that the
author can read and write. The result lists every other entry that they can read, with a reason, and says `incomplete`
if entries that they cannot read changed as well. If no change remains, no draft is created and the request fails with
`nothing_to_revert` and the same list.

| Left out as | Because |
| --- | --- |
| `changed_since` | A later revision changed the entry again. Only for `undo` |
| `forbidden` | The author lacks `config.read` or `config.write` where the entry is held |
| `enforcement` | The entry is mandatory now, or was then, and the author lacks `config.enforce` |
| `environment_archived` | The content belongs to an archived environment. An entry can still be deleted there |
| `scope_archived` | The entry is held by an archived or deleted scope |
| `invalid_selector` | The entry selected a scope that is no longer beneath it. Dropping the selector would widen its effect |
| `secret_unavailable` | The secret, or the version the entry pins, is not available to the author at this place |
| `asset_unavailable` | The content of the asset version was deleted, or the author may not read it |
| `template_unavailable` | The template belongs to a scope that the entry no longer inherits from |

A variable that refers to a secret without a version gets the reference back, and never the value the secret had then.
Whoever needs an earlier value writes it as a new version.

## Permissions

The server returns warnings with roles and grants for changing startup commands, publishing code, uploading programs
and sending console commands. Show them when assigning access and when reviewing it. An instance grant carries only
the warnings for permissions it conveys. A person who can run code as the application can read its credentials even
without direct disclosure permission.

A grant gives a user or token a role at a scope, optionally limited to one environment. It applies to that scope and
everything beneath it. Grants only add. A grant at the root covers the workspace.

| Role | Adds |
| --- | --- |
| `viewer` | Read configuration, releases, instances, operations, and secret names, and use secret references |
| `developer` | Edit, enforce, and publish configuration, create releases, and review proposals |
| `operator` | Deploy, scale, start, stop, restart, write secret values, and use consoles, files, backups, and schedules |
| `admin` | Reveal and declassify secrets, read the audit log, and manage workspace access, resources, and policies |

Each role includes the ones above it. The separate `auditor` role reads configuration and the audit log and changes
nothing. Permission names, rather than role names, are checked in code. `GET /workspaces/{workspaceId}/roles` lists
every role with its permissions.

`instance-sessions.md` defines `console.read`, `console.write`, `file.read`, and `file.write`. `backups.md` defines
`backup.read`, `backup.create`, `backup.restore`, `backup.delete`, and `schedule.manage` for backups and their policies.
`file-transfers.md` lists the permission that each transfer needs. `datastores.md` defines `datastore.use`,
`datastore.reveal`, `datastore.create`, and `datastore.destroy`; the developer role includes `datastore.use`, and the
admin role includes all four. Reveal, create, and destroy also need a recent sign-in. [sftp.md](sftp.md) applies
`file.read`, `file.write`, `secret.reveal`, and the managed-file rules to SFTP, and personal SSH keys belong to an
account rather than a workspace.

### Secret permissions

At the scope and environment that hold a secret, `secret.read` lists its metadata and `secret.use` allows a reference
by ID. A viewer also needs permission to edit or publish configuration to put a reference to use. Creating a secret
needs `secret.write`. Adding a version or revealing one requires metadata access and, respectively, `secret.write`
or `secret.reveal`. Only `secret.declassify` permits making protected content ordinary under
[Sensitive Values](sensitive-values.md). None of these permissions applies through an instance grant.

When upgrading, custom roles with `secret.read` receive `secret.use` to preserve their ability to reference secrets.
No custom role automatically receives `secret.declassify`. Review these permissions separately when editing a role.

### Custom roles

A workspace can define up to 100 roles from any of the permissions. No permission implies another, so a role that
publishes configuration usually needs `config.read` as well. Creating or changing a role needs `access.manage` at the
root for every environment, along with every permission the role includes. Deleting one needs only `access.manage`. A
change applies immediately to everyone who holds the role. To avoid overwriting somebody else's edit, a request names
the version it read and fails with `role_changed` if there is a newer one. A role cannot be deleted while a grant or
group mapping uses it.

### Delegation

A user or token can grant only permissions it holds at that scope and environment. The same rule applies to a custom
role, a group mapping, and a proposal that contains either, so an approval never raises the author's or publisher's
access. A token has only its own grants, never those of the person who created it.

A mapped grant follows a group of an identity provider. `account-access.md` defines when it appears and ends.

Removing a member removes their grants and revokes the tokens they own in the workspace.

### Grants on groups and instances

A role can also be granted on one instance, where only the permissions that concern an instance take effect. A grant on
a group gives the whole role over what lives there and those same instance permissions over what is included, as
[groups.md](groups.md#access) defines. `group.manage` allows creating groups and changing what they include, without any
permission over configuration.

### Access overview

Workspace administrators manage all access in one place, from both directions:

- **From a person or token:** every instance and scope they can reach, with their effective permissions.
- **From an instance or scope:** every person and token that can reach it, with theirs.

Both answer why. Each effective permission lists the grants it comes from. For each grant they show its role, whether it
was made directly or mapped from an identity provider, its target, any limit to an environment, how it treats new
members, and the [reasons for the instance's membership](groups.md#provenance). A grant that waits for approval
or has no effect is shown as such.

The overview also lists people without any access, unused roles, grants that include future members, and requests
waiting for approval. It can be filtered by person, role, permission, target, origin, and environment, and exported.
Grants can be added, changed, and removed for many people and targets at once, with a preview of what everyone gains and
loses.

The answer comes from the rules that authorise requests, never from a second implementation of them. Reading the
overview of others needs `access.manage` or the `auditor` role, and is limited to the scopes where the reader holds it.
People can always see their own access and its reasons, but only names of groups that they can read.

`GET /workspaces/{workspaceId}/access/overview` returns one page of findings, with cursor pagination and the filters
above. `GET /workspaces/{workspaceId}/access/self` returns the caller's own findings with the same filters.
`GET /workspaces/{workspaceId}/access/summary` returns the totals and unused roles. `GET /workspaces/{workspaceId}/access/export`
returns the filtered findings as CSV or JSON, with the same permission limits, and records an `access.exported` audit entry
before the body is sent. The CLI exposes these as `runtime access overview`, `self`, `summary`, and `export`, and the
dashboard has an Access page with an Overview tab, a My access tab, filters, summaries, export, and bulk changes.

`POST /workspaces/{workspaceId}/access/bulk/preview` validates additions, included-member updates, and removals as the
single-grant endpoints do, reports whether a policy would require approval, and shows what each person gains and loses.
`POST /workspaces/{workspaceId}/access/bulk/apply` requires the digest from the preview, applies every change in one
transaction, and honours the same governance as single grant changes: a change that a policy holds fails with
`approval_required` and nothing is saved. An `Idempotency-Key` returns the stored result for a repeated request. Each
applied batch records `access.bulk_applied`, alongside the ordinary grant audit records and events. The CLI uses
`runtime access bulk preview <file>` and `runtime access bulk apply <file>` with the same JSON or YAML request as the API.

### Rules

- Publishing requires `config.publish` at the scope of every entry in the draft. A shared entry can only be
  changed by someone whose grant covers the shared scope, which necessarily covers every descendant it affects.
- An environment-limited grant never authorises a change to an entry without an environment, because that change reaches
  the other environments too.
- A viewer of an application can read the inherited entries that contribute to it, but not the ancestor's other
  descendants or entries that do not affect the application. An entry that a more specific one overrides still counts
  as contributing.
- A draft is visible only to someone who can read every change in it. An empty draft is visible only to its author.
- `config.enforce` is needed as well as the ordinary permission to add, change, or remove a mandatory entry, to make an
  entry mandatory, and to publish such a change. A custom role without it can still edit ordinary shared entries.
- A grant on one instance gives only the permissions that concern an instance, and never access to the settings of its
  application. An instance keeps its identity when it is replaced or moved to another machine, and so does the grant.
- Agents, capacity, members, roles, and tokens belong to the workspace and not to a scope. Whoever holds the permission
  to read them anywhere in the workspace sees all of them. Events without a scope reach every member who holds a grant,
  and carry an ID without details.
- An entry may reference only a secret held at its own scope or an ancestor. A secret limited to an environment needs an
  entry limited to the same one. Whoever adds the reference and whoever publishes it need `secret.use` where the secret
  is held. Otherwise anyone who can edit one application could read another's secrets.
- A conversion turns a literal into a secret, or a secret into a literal, without putting the value in a draft.
  `sensitive-values.md` defines it.
- Moving a scope requires `scope.manage` at the scope, its current parent, and the new one, and `config.publish` at the
  scope for every environment. Previewing a move requires only `config.read` at the scope and the new parent.
- An old revision is read with today's permissions. Whoever can read an application now can read what it inherited at
  that revision, including from a former home.
- Only an installation administrator can create a workspace, which makes them its first `admin`. That status gives no
  access to other workspaces.
- A workspace always keeps at least one user with a directly granted `admin` role at its root for every environment.
