# Instance Sets

An instance set is a named part of a workspace's fleet, and a place to manage it. Access, workflows, backups,
monitoring, and bulk operations all work on a set as they do on one instance. [fleet-management.md](fleet-management.md)
defines what they share. This guide is a contract for planned work, and [ROADMAP.md](../ROADMAP.md#instance-sets)
records what exists.

## Annotated Contents

- [Membership](#membership) - **Mandatory:** Explicit members, rules, nested sets, and how they resolve.
- [Changing the graph](#changing-the-graph) - **Mandatory:** Circular references, concurrent changes, and deletion.
- [Provenance](#provenance) - **Mandatory:** Explaining why an instance belongs to a set.
- [Access](#access) - **Mandatory:** Automatic and approved inheritance, and edits that would widen access.
- [Workflows and bulk operations](#workflows-and-bulk-operations) - **Mandatory:** When targets are fixed, and what may
  act on them.
- [Dashboard](#dashboard) - **Reference:** The graph shown as a tree.

## Membership

A set can hold any mixture of these, at any level:

- **Explicit instances,** added one by one.
- **A rule** on application, environment, provider, and labels, whose matches change with the instances.
- **Other sets** of the same workspace.

A nested set is a reference. It keeps its own identity and members, can have several parents, and shows a change in all
of them at once. Nothing is copied. Depth has no fixed limit. For example, `practice` can contain `practice-game`,
`practice-lobby`, `practice-ffa`, and `practice-sandbox`, and an `asia` set can contain `practice-game` as well.

The members of a set are its own instances and those of every set below it. Each instance counts once, however many ways
lead to it. Resolution visits each set once, so its cost follows the number of sets and references, not the number of
paths between them. A rule cannot refer to sets, because that would allow circular references that the graph does not
show.

Sets are separate from the groups in [domain-model.md](domain-model.md). Groups form a strict tree, own applications,
and decide what configuration is inherited. A set owns nothing and changes no configuration.

## Changing the graph

Sets and their references form a directed acyclic graph. A reference that would make a set contain itself, directly or
through others, is refused with the path that would close the circle. Changes to references in a workspace take turns,
because two references that are each valid alone can form a circle together.

A set that a parent, grant, or workflow uses cannot be deleted. The error lists the uses that the caller can see and
says if there are others. Deleting a set affects neither its instances nor the sets it contained.

Every change to members, rules, and references is audited. Before saving, a preview lists the instances that would join
or leave the set and each of its ancestors, and the grants and workflows affected.

## Provenance

For every member, Runtime says why it is there: the sets that contain it directly, whether each does so explicitly or by
rule, and the references from those sets up to the one in question. The API returns these as sets and references instead
of a list of every path, because the number of paths can grow exponentially. The dashboard and CLI show a shortest path
first.

An instance leaves a set only when no reason remains. Removing one of several changes the provenance and nothing else.

## Access

A role can be granted on a workspace, a group or application, an instance set, or a single instance. A grant on a set
covers every descendant. The grant says how it treats instances that come within its reach later:

| Inheritance | A new member |
| --- | --- |
| `automatic` | Is accessible at once, without approval |
| `approval` | Waits until somebody approves it for this grant |

Whoever creates a grant on a set chooses one, and the dashboard explains the difference. An API request without a choice
gets `approval`. Members at the time of the grant are covered in both cases, and the request lists them beforehand.
Grants on a workspace, group, or application always include what is added later, as before.

### Automatic inheritance

New instances need no approval, whether they were provisioned, created by scaling, or matched a rule from the start. An
instance that is replaced or moved keeps its identity, so nothing changes for it.

An existing instance can also come within reach because somebody edits a set, a rule, a reference, or a property that a
rule reads. That edit gives other people access to something they could not reach, so it counts as granting it:

- If the editor may grant the same access on the instances concerned, the change applies at once.
- Otherwise the change is saved, but those instances wait for approval under that grant. Without this rule, permission
  to edit a label would be enough to open any instance.

Creating an automatic grant, or changing one from `approval` to `automatic`, needs permission to grant the role on every
current member. The change approves the instances that are waiting. The request and the audit record say that future
members are included.

### Inheritance with approval

- An instance that newly comes within reach waits, separately for each grant, whichever way it arrived.
- Adding a nested set produces one request that lists every instance it brings. Approving it covers exactly that list.
- The approver needs permission to grant the same access on every instance approved. Somebody who has it can approve in
  the request that makes the change, unless a policy requires another person.
- Requests can be approved together, for one grant, one set, or a filter.

### Both kinds

- An instance that leaves a set loses the access at once. If it returns, it is treated as a new arrival.
- Access stays while any reason for the membership remains, so moving an instance between nested sets changes nothing.
- Grants only add. Access through one grant is unaffected by another that is waiting.
- A policy of the workspace can forbid automatic inheritance, for chosen roles or altogether.
- A role on a set or instance gives only the permissions that concern an instance. Permissions over shared
  configuration, scopes, or the workspace have no effect there, and the interface says so before the grant is made.

[domain-model.md](domain-model.md#access-overview) defines how access is inspected.

## Workflows and bulk operations

A workflow or bulk operation on a set includes its descendants, and new members without approval unless its author
requires one. Each instance is acted on once per run, even if several targets or nested sets contain it.

Targets are resolved when a run starts. The run records them with their provenance, and later changes to the set do not
affect it. A bulk operation shows the resolved instances before it is confirmed. If they have changed by then, it asks
again.

Membership never gives a workflow permission. Every step is authorised for the instance it acts on, and passes the same
policies as a request by a person. An instance that the workflow may not act on is recorded as refused, so a gap is
visible.

## Dashboard

A set has a page of its own with an overview of its members' state, use, versions, and problems, and with its members,
access, workflows, backups, transfers, and activity. Capabilities that do not exist yet are left out.

The graph appears as a tree that expands one level at a time. A set with several parents appears below each of them,
marked as shared, and every appearance opens the same set. Counts include descendants and count each instance once, so a
parent can show fewer than its children do together. Members that wait for approval are marked. A viewer sees only the
instances they can read, and is told if that leaves the list incomplete.
