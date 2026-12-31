# Domain Model

Every concept below has a stable UUID. Names and slugs may change without affecting identity, history, or permissions.

## Annotated Contents

- [Concepts](#concepts) - **Mandatory:** The vocabulary used in code, the API, and the dashboard.
- [Desired and observed state](#desired-and-observed-state) - **Mandatory:** Two records that must never overwrite each other.
- [Scopes](#scopes) - **Mandatory:** The tree that carries both inheritance and permissions.
- [Drafts and revisions](#drafts-and-revisions) - **Mandatory:** Atomic publication and optimistic conflicts.
- [Permissions](#permissions) - **Mandatory:** Roles, grants, and impact-based authorisation.

## Concepts

| Concept | Meaning |
| --- | --- |
| Workspace | Isolation boundary for resources, permissions, secrets, operations, and history |
| Scope | A node in the workspace tree: the workspace root, a group, or an application |
| Application | A leaf scope describing something that can run |
| Environment | A user-defined name such as Preview or Production AU. Its name never implies behaviour |
| Entry | One versioned item of configuration held at a scope, optionally for one environment |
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
| Secret | A named, encrypted value held at a scope, optionally for one environment. Its versions are immutable |

An environment is not a machine: one agent may host several environments. A deployment is an attempt to change state,
whereas an instance's release is what the agent last confirmed.

## Desired and observed state

Users and schedulers write desired state: replicas, the active release, and whether an instance should run. Only agent
reports write observed state: the process state, confirmed release, and report time. Neither side overwrites the other's
record. Readers compare them and show both when they differ. Observed state older than the report deadline is `unknown`.

## Scopes

A workspace has one root scope. Groups may contain groups and applications. Applications contain nothing. Slugs are
unique among siblings and form a readable path such as `bukkit/practice/lobby`. APIs return paths for display and accept
IDs for identity. Moving a scope changes what it inherits and is authorised as an edit to everything beneath it.

## Drafts and revisions

A draft records the workspace revision it began from. Publishing takes the workspace's publication lock, rejects the
draft with `conflict` if any entry it touches changed after that base, and then writes all of its changes under the next
revision number. Changes to entries the draft did not touch never conflict.

Publication also resolves every affected application and environment. It rejects a draft that introduces a violation,
but allows one that leaves an existing violation in place so that unrelated work is not blocked. Archived environments
are not resolved.

Only its author can edit a draft, and only while it is `open`. A `submitted` draft belongs to a proposal, as
`change-governance.md` defines. Anyone may publish it who can publish every change in it. Everyone who added, edited, or
removed a change is kept as a contributor, even after that change is replaced.

The configuration at revision `N` is, for each entry, its latest version numbered `N` or lower. Reverting publishes a
new revision with the earlier content. Revisions are never rewritten or removed.

An entry's key is its scope, optional environment, kind, and path. At one scope and environment, a path has at
most one of `file`, `patch`, or `exclusion`. Those three kinds share one conflict key, so replacing a file with a patch
conflicts with a concurrent edit to the file.

## Permissions

A grant gives a user or token a role at a scope, optionally limited to one environment. It applies to that scope and
everything beneath it. Grants only add. A grant at the root covers the workspace.

| Role | Adds |
| --- | --- |
| `viewer` | Read configuration, releases, instances, operations, and secret names |
| `developer` | Edit and publish configuration, create releases |
| `operator` | Deploy, scale, start, stop, restart, and write secret values |
| `admin` | Reveal secrets, manage grants, tokens, environments, agents, and scopes |

Each role includes the ones above it. The separate `auditor` role reads configuration and the audit log and changes
nothing. Permission names, rather than role names, are checked in code.

- Publishing requires `config.publish` at the scope of every entry in the draft. A shared entry can only be
  changed by someone whose grant covers the shared scope, which necessarily covers every descendant it affects.
- An environment-limited grant never authorises a change to an entry without an environment, because that change reaches
  the other environments too.
- A viewer of an application can read the inherited entries that contribute to it, but not the ancestor's other
  descendants or entries that do not affect the application. An entry that a more specific one overrides still counts
  as contributing.
- A draft is visible only to someone who can read every change in it. An empty draft is visible only to its author.
- A user can grant only permissions they hold at that scope and environment.
- An entry may reference only a secret held at its own scope or an ancestor. A secret limited to an environment needs an
  entry limited to the same one. Whoever adds the reference and whoever publishes it need `secret.read` where the secret
  is held. Otherwise anyone who can edit one application could read another's secrets.
- Moving a scope requires `scope.manage` at its current parent and at the new one.
- Only an installation administrator can create a workspace, which makes them its first `admin`. That status gives no
  access to other workspaces.
- A workspace always keeps at least one user with `admin` at its root for every environment.
