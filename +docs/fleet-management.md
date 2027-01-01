# Fleet Management

Runtime is built to manage a fleet, not one server at a time. Someone responsible for a thousand instances must be able
to see, decide, and act on all of them as easily as on one, and still reach the exception among them. This principle
applies to every management capability. A new one is not complete until its design answers the questions
[below](#designing-a-capability). [ROADMAP.md](../ROADMAP.md#fleet-management) records what exists.

## Annotated Contents

- [Three levels](#three-levels) - **Mandatory:** Workspace, group, and instance, and what each offers.
- [Shared policies](#shared-policies) - **Mandatory:** Policies on several levels, conflicts, and exceptions.
- [Bulk operations](#bulk-operations) - **Mandatory:** Targets, authorisation, results, and retries.
- [Aggregation](#aggregation) - **Mandatory:** Totals that hide neither failures nor missing data.
- [Monitoring](#monitoring) - **Mandatory:** Health, use, comparison, history, live values, and attention at every level.
- [Interface](#interface) - **Mandatory:** Working with thousands of instances in the dashboard, CLI, and MCP.
- [Capabilities](#capabilities) - **Reference:** What each capability provides at every level.
- [Designing a capability](#designing-a-capability) - **Mandatory:** Questions that a design must answer.
- [Scale](#scale) - **Reference:** The size that tests use, and the goals for speed.

## Three levels

| Level | Purpose |
| --- | --- |
| Workspace | The whole fleet: totals, whatever needs attention, shared policies, and access |
| [Group](groups.md) | The same management for any part of the fleet, including everything nested in it |
| Instance | Full detail, individual control, and exceptions to what applies from above |

A capability is available at every level where it makes sense. A group is therefore a place to work, with its
own overview, access, activity, workflows, backups, metrics, and transfers. It is not merely a filter in another form.

The levels show the same records. A backup policy on a group creates ordinary backups, which appear on the instance, on
every group that contains it, and in the workspace. What a viewer finds at any level is limited to what they may read.

A group supplies configuration only to what has its home there, and everything else in this guide to all its members, as
[groups.md](groups.md#home-and-included) defines. The interface says so wherever it matters.

## Shared policies

A policy, such as one for backups, alerts, or a workflow, is written once and applied to a workspace, groups, or
instances. Changing it takes effect wherever it applies.

An instance can be in many groups, and none of them is nearer than another. The order of groups therefore never decides
anything:

- **Policies that add work,** such as backups and workflows, all apply. A policy that reaches an instance in several
  ways applies once.
- **Policies that restrict or protect,** such as holds, quotas, and protection from deletion, all apply, so the
  strictest decides.
- **A setting that can have only one value** belongs to configuration, which follows homes, or to the
  instance.

An instance can be exempted from a policy without leaving the group. An exemption has an author, a reason, and an
optional end, is audited, and is counted wherever the policy is shown. Only someone who may manage the policy can add
one, and a policy can forbid them.

Each instance lists the policies that apply to it and where each comes from. Before a policy is saved, a preview shows
which instances gain or lose it.

## Bulk operations

One request can target a workspace, groups, instances, or everything that matches a filter. It creates one record with a
result for each instance.

- **Targets are fixed at confirmation.** The caller sees the number, a summary, and a list that can be searched. If the
  targets have changed by then, Runtime asks again. "Select all" means every match, not only those on the page, and says
  how many there are.
- **Every instance is authorised and governed by itself.** Belonging to a target gives nobody a permission. Refused
  instances are listed with a reason and don't stop the others, unless the caller asks for all or none.
- **Work is spread out.** Batches, a limit on simultaneous work, and a limit on failures come with safe defaults, so
  that one request cannot stop a whole fleet at once.
- **Results are complete.** Every instance ends as succeeded, failed, refused, skipped, or cancelled. An operation can
  be paused and cancelled, survives a restart of the server, and can be repeated for the failed instances only.
- **Repeating a request does no harm.** It carries an idempotency key, as single operations do.

A capability that acts on one instance uses the same operation for many. The dashboard and CLI never imitate a bulk
operation by sending one request for each instance.

## Aggregation

- A total counts each instance once, however many groups contain it.
- Unknown, stale, and unreachable instances are counted separately. They are never shown as zero or as healthy.
- What needs attention comes first: failures, then warnings, then what is waiting for a decision.
- Every number leads to the list of instances behind it.
- A measured value says how it was combined, such as a sum, a maximum, or a percentile. Percentiles are never averaged.
- A chart of a group's past says whether it uses the members of today or those at the time.
- Counts respect permissions. If a viewer cannot see every member, the overview says that it is incomplete.

## Monitoring

[telemetry-metrics.md](telemetry-metrics.md#monitoring-overview) owns the monitoring contract. At the workspace, group,
and application levels the same overview API and screen answer three questions: what is unhealthy or unreachable,
what is using resources now, and which members differ. The target is a workspace root, a group, or an application, and
`applicationId`, `environmentId`, `provider`, and `label` narrow it on the server. Each target counts every matching
instance once through the same membership rules as the rest of the group model.

- **What it shows.** Health counts separate running, stopped, managed, failed, transitional, pending, unreachable,
  and unknown. Use sums cover only fresh, known values; stale and never-measured members are counted separately and
  never deepen a sum as zero. Member rows compare the latest measurement of each visible instance and are ordered
  with failures, unreachable and unknown instances first, then stale use, waiting states, and healthy members.
- **Permissions.** Reading an overview needs `instance.read` somewhere the target reaches. Only instances the caller
  may read contribute, and an overview with hidden matches says `incomplete`. Reading one instance's history or live
  stream needs `instance.read` on that instance, and the live stream repeats that check while open.
- **History and live values.** An instance's history keeps the 24-hour, five-minute series with explicit range and
  aggregation choices. Its live stream follows fresh measurements and re-sends a value when it becomes stale; clients
  resume from the last event id and read history for anything missed.
- **Policies and exemptions.** Monitoring has no shared policy that changes resource use or health. The published
  attention rules are the alert policy; it is read-only, and configuring notices or webhooks remains separate work.
  Backups, holds, and other policies still apply at every level and are shown by their own capabilities.
- **Joining or leaving.** A group overview follows its current members through homes, inclusions, and rules. History
  is per instance, so an instance's past does not move with it. A change of membership changes the next overview.
- **Bulk work.** Monitoring is read-only and creates no operations. Every count leads to the filtered member list,
  and the same target and filters work through the API, CLI, and dashboard. No per-member request is needed.
- **Tests.** Permission and workspace isolation, unknown and stale values, history ordering and retention, live
  stream resume and freshness, aggregation with hidden members, and a group of many instances with a bounded number
  of queries prove the capability at the sizes in [Scale](#scale).

## Interface

- **Start with a summary.** An overview shows totals and exceptions. Groups, then instances, then details follow on
  request. An installation with three instances shows them directly and is not burdened with empty levels.
- **Filter and search on the server.** Filters cover state, group, application, environment, provider, machine, label,
  version, and what the capability adds. They combine, are part of the address, and can be saved for oneself or shared.
- **A selection can become a group,** either as fixed instances or, where the filter allows it, as a rule.
- **Lists stay fast.** Long lists are paged by cursor and drawn only where visible. A page never sends a request for
  each row, and live updates are combined, so a busy fleet neither moves a row under the pointer nor overloads the
  browser.
- **Context is kept.** Returning from an instance restores the filters, selection, and position. Moving to the next
  instance of a list needs no return to it.
- **Everything works by keyboard,** including trees, ranges of rows, and bulk actions. State is never shown by colour
  alone.
- **The CLI, API, and MCP** accept the same targets and filters, and return the same summaries and results.

## Capabilities

| Capability | Workspace | Group | Instance |
| --- | --- | --- | --- |
| Access | Every person, token, role, and grant, from both directions | Grants, what they reach, and who waits for approval | Grants, and why somebody has access |
| Lifecycle | State of the fleet, bulk actions, rolling restarts | The same for its members | Start, stop, restart, and hold |
| Workflows | Every workflow, run, and failure | Workflows that target it, with results | Runs and next runs that concern it |
| Backups | Coverage, failures, storage used, and shared policies | Policies, coverage, and bulk backup and restore | Backups, restore, protection, and exemptions |
| Monitoring | Health and use of the whole fleet, and alert policies | Combined use, health, and comparison of members | Metrics, console, and history |
| Transfers | Every transfer, its limits, and failures | Transfers to and from its members, and one file sent to many | Its uploads, downloads, and moves |
| Files and consoles | Search for an instance, and every file job | Commands and files sent to many, with each answer, and file jobs of its members | Browser, editor, file jobs, and live console |
| Deployments | Versions in use, and rollouts | Versions of its members, and which are behind | Release, history, and rollback |
| Datastores | Registry, use, and rotation | Which members use which | Its bindings |
| Audit | All activity | Activity that concerns the group or a member | Its own activity |

A release belongs to an application and environment, and a deployment follows
[deployment-rollouts.md](deployment-rollouts.md). Acting on a group starts those deployments. It is not another way to
deploy. A group that contains only some instances of an application cannot give them a release of their own.

## Designing a capability

The guide that owns a capability answers these questions, or says why one does not apply:

1. What does it show and allow for a workspace, a group, and an instance?
2. Which policies can be shared, how do several of them combine, and how is an instance exempted?
3. What happens when an instance joins or leaves a group?
4. How does it act on many instances, and what does a partial failure look like?
5. What is counted, how are unknown values shown, and who may see the result?
6. Which filters does it add, and which index serves each of them?
7. Which test proves it at the size below?

## Scale

Tests use one workspace with 5,000 instances, 500 groups nested up to 20 levels, 1,000 people, and 20,000 grants. These
goals apply to the server, on the reference machine for tests:

| Action | Goal for 95% of requests |
| --- | --- |
| A page of a filtered list, or a level of the tree | 300 ms |
| An overview of the workspace or a large group | 1 s |
| Effective access of one person or one instance, first page | 500 ms |
| Accepting a bulk operation on 5,000 instances | 3 s |

These are goals until a test has measured them, not claims, and not limits on the size of a workspace. The number of
database queries for a page must not depend on the number of its rows.
