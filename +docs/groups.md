# Groups

A group organises applications and instances, and is a place to manage them together. It supplies configuration to what
belongs to it, and gives access, workflows, backups, monitoring, and bulk operations to everything it contains.
[fleet-management.md](fleet-management.md) defines what those capabilities share. Homes, included members, access, and
bulk operations exist. Workflows, backups, and monitoring for groups are contracts for planned work, and
[ROADMAP.md](../ROADMAP.md#groups) records the status.

## Annotated Contents

- [Home and included](#home-and-included) - **Mandatory:** The one difference that everything else follows from.
- [Membership](#membership) - **Mandatory:** What a group can contain, and how its instances are resolved.
- [Changing groups](#changing-groups) - **Mandatory:** Moving, including, circles, permissions, archiving, and deletion.
- [Provenance](#provenance) - **Mandatory:** Explaining where a setting and a membership come from.
- [Access](#access) - **Mandatory:** What a grant reaches, inheritance, and changes that would widen access.
- [Workflows and bulk operations](#workflows-and-bulk-operations) - **Mandatory:** When targets are fixed, and what may
  act on them.
- [Dashboard](#dashboard) - **Mandatory:** How people see the difference without having to learn it first.

## Home and included

An application gets its settings from one place, and can appear in as many groups as somebody likes.

| | Home | Included |
| --- | --- | --- |
| How many | Exactly one parent for each group and application | Any number of groups |
| Configuration, variables, secrets, and templates | Inherited along the path of homes | Never inherited |
| Policies for publication and deployment | Follow the path of homes, where the nearest is known | Not affected |
| Permissions over configuration and the group itself | Yes | No |
| Permissions over instances | Yes | Yes, as [Access](#access) defines |
| Workflows, backups, alerts, bulk operations, and overviews | Yes | Yes |

For example, `practice-lobby` has its home in `practice`, whose settings it inherits. It is also included in `asia`,
where someone restarts and monitors everything in that region. A variable set on `asia` doesn't reach it.

Configuration has one path because every result needs one clear order. With several parents none is nearer, so adding an
application to a group could change its settings, and those of everything beneath it, without anyone publishing a
change. A second source of configuration, if it is ever needed, will be an explicit and ordered choice of the
application, never a consequence of being in a group.

## Membership

A group can hold any mixture of these:

- **Groups and applications that have their home in it.**
- **Included groups,** by reference.
- **Included applications,** optionally only in chosen environments. This covers their instances, also those created
  later.
- **Included instances,** one by one.
- **A rule** on application, environment, provider, and labels, whose matches change with the instances.

An included group keeps its identity, home, and members, and shows a change everywhere at once. Nothing is copied.
Neither homes nor inclusions have a fixed limit of depth.

The instances of a group are those of everything it contains, at any depth and by either way. Each counts once.
Resolution visits each group once, so its cost follows the number of groups and references, not the number of paths. A
rule cannot refer to groups, because that would allow circles that the graph does not show. A rule never affects
configuration, since its matches can change without a publication.

The root is the group of the whole workspace. It has no home and cannot be included.

## Changing groups

**Moving** gives a group or application another home, so it changes settings. It is a publication:

- It creates a revision, which records the new path. The configuration at any revision uses the path of that revision,
  so a release built from an old revision is the same whatever has moved since. Selectors follow that path as well.
- Everything beneath is resolved as for a draft. The preview shows which settings change, and a move that introduces a
  violation is refused. So is one that would leave behind the group that holds a secret or template which an entry
  beneath the moved scope uses, because no publication could create such an entry.
- It is never undone by a revert, which restores entries and leaves every home as it is now. Moving something back is
  another move, with its own validation.
- Moves made before Runtime recorded them are unknown. Every revision from that time uses the homes as they were when
  the installation was upgraded.
- It needs `scope.manage` at the thing moved and at both homes, `config.publish` at the thing moved, and the approvals
  that `change-governance.md` requires.

**Including** changes no setting and creates no revision. It needs `group.manage` at the group that receives the member,
and permission to read the member. `group.manage` also allows creating a group and editing its rule. The role `operator`
has it, so that somebody can organise operations without being able to change configuration.

**Circles.** Homes and inclusions together form one directed acyclic graph. A change that would make a group contain
itself is refused with the path that would close the circle. Changes of the graph in a workspace take turns, because two
that are each valid alone can form a circle together.

**Archiving and deleting.** A group is taken out of use as
[domain-model.md](domain-model.md#archiving-and-deleting) defines, along with everything that belongs to it. What it only
includes is unaffected. An archived scope brings nothing to the groups that include it. The inclusion is kept, and
counts again after a restoration, when access through it is assessed as for a new member. Deleting ends every inclusion
that names the group.

Every change is audited. Before it is saved, a preview lists the instances that would join or leave the group and each
group above it, and the grants and workflows affected.

## Provenance

Two questions have separate answers:

- **Where does this setting come from?** The path of homes, as
  [configuration-resolution.md](configuration-resolution.md) defines.
- **Why is this instance in this group?** The groups that hold it directly, whether through its application's home, by
  inclusion, or by rule, and the references from those groups up to the one in question.

The second is returned as groups and references instead of a list of paths, whose number can grow exponentially. The
dashboard and CLI show a shortest path first. An instance leaves a group only when no reason remains.

## Access

A role can be granted on the workspace, a group, an application, or one instance.

- **What has its home in the group,** at any depth, receives the whole role. This includes what is added later.
- **What is included** receives only the permissions that concern an instance. Those over configuration, secrets,
  deployments, and the group itself have no effect there. Including something never gives anyone access to its settings.

For included members, the grant says how it treats them:

| `included` | Existing and later members |
| --- | --- |
| `none` | Are not covered. This is what grants made before inclusion existed have |
| `approval` | Those present are covered when the grant is made. Later ones wait for approval |
| `automatic` | Are covered at once, without approval |

The dashboard asks for one when a group has included members or a rule. An API request without a choice gets `approval`.

Creating a grant needs permission to grant the role at the group, as before, and on every included member at that time,
which the request lists. An automatic grant includes members that nobody can list yet, so it needs permission to grant
the role at the root. A policy can forbid automatic grants, for chosen roles or altogether.

### Changes that would widen access

Moving, including, and editing a rule can give people access to something they could not reach. Such a change counts as
granting it. The preview names the grants concerned.

- **Moving, including a group or application, and editing a rule** also reach instances that don't exist yet. If the
  change would extend the reach of a grant without approval, its author needs permission to grant that role on what is
  added, and at the root for a rule. Otherwise it is refused with `access_widened`. A proposal does not avoid this: its
  author and whoever applies it both need the permission.
- **A property of one instance,** such as a label, is saved in any case. If it would extend an automatic grant and its
  author may not grant that role on the instance, the instance waits for approval.
- **Under a grant with `approval`,** new members wait in every case, unless the author may grant the role and approves
  them in the same request.

New instances of an application, whether provisioned or created by scaling, need no approval where the application is
already covered. An instance that is replaced or moved to another machine keeps its identity.

### Waiting and leaving

- A request belongs to one grant and lists every instance that one change brought. Requests can be approved or rejected
  together, for one grant, one group, or a filter. A rejected instance is not offered again until its membership
  changes.
- The approver needs permission to grant the role on every instance approved.
- An instance that leaves a group loses the access at once. If it returns, it is treated as a new arrival. Access stays
  while any reason for the membership remains.
- Grants only add. Access through one is unaffected by another that is waiting.

[domain-model.md](domain-model.md#access-overview) defines how access is inspected.

## Workflows and bulk operations

A workflow or bulk operation on a group covers everything in it, and new members without approval unless its author
requires one. Each instance is acted on once per run, however many targets or groups contain it.

Targets are resolved when a run starts. The run records them with their provenance, and later changes to the group do
not affect it. A bulk operation shows the resolved instances before it is confirmed. If they have changed by then, it
asks again.

Membership never gives a workflow permission. Every step is authorised for the instance it acts on, and passes the same
policies as a request by a person. An instance that the workflow may not act on is recorded as refused.

## Dashboard

There is one kind of group and one tree. The words are always the same: something **belongs to** its home and is **also
in** other groups.

- **In the tree,** a home entry looks ordinary. An included one carries a link symbol and the words "Belongs to
  practice", never colour or an icon alone. Every appearance opens the same page. The tree expands one level at a time.
- **On a group's page,** "Belongs here" and "Also included" are separate parts of the member list, with a sentence each:
  "Uses this group's settings" and "Managed here, settings come from elsewhere". A part without members is left out.
  The instances that need attention come before both, whichever way they belong to the group.
- **On a group's list of instances,** each instance is under its application. Where something is included, a column says
  whether an instance belongs here or is included, and explains through what.
- **A group's activity** lists the audit records of the group, of what belongs to it, and of what it includes now, within
  the limits that [audit-log.md](audit-log.md#retention-and-access) defines.
- **On an application's page,** the path at the top is its home, followed by "Also in" and the other groups.
- **In the configuration editor,** a group with included members says how far a setting reaches: "Applies to the 4
  applications that belong here. The 8 that are only included keep their own settings", with links to both lists. The
  editor of a group to which nothing belongs says that its settings currently reach nothing, before anyone writes one.
- **Two actions, never one.** "Add to group" includes, and says that settings stay as they are. "Move" changes the home,
  opens the preview of changed settings and access, and has to be confirmed. Dragging asks which one is meant, with "Add
  to group" first.
- **In access,** a grant on a group shows both effects beside each other: the whole role for what belongs there, and
  instance permissions for what is included.
- **Counts** include everything below and count each instance once, so a group can show fewer than its members do
  together. Members that wait for approval are marked. A viewer sees only what they can read, and is told if that leaves
  the list incomplete.

Someone who never includes anything sees no difference from a plain folder tree. The CLI and API use the same words:
`home` and `included`.
