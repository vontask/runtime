# Workflows

A workflow is a reusable sequence of steps that acts on the instances of a workspace, a group, or an application. It is
defined once, scheduled or run by hand, and records a result for every run, every step, and every instance. This guide
owns the contract for workflow definitions, schedules, runs, and their execution. [Fleet management](fleet-management.md)
defines the shared levels and `ROADMAP.md#workflows` records what is verified.

## Annotated Contents

- [Definitions and targets](#definitions-and-targets) - **Mandatory:** Where a workflow lives, what it targets, and when
  targets are resolved.
- [Steps](#steps) - **Mandatory:** Power, commands, backups, deployments, and waiting, and what each waits for.
- [Schedules](#schedules) - **Mandatory:** Cron expressions, time zones, missed runs, overlapping runs, and previews.
- [Runs and results](#runs-and-results) - **Mandatory:** Claiming, retries, time limits, cancellation, batches, failure
  limits, and recovery.
- [Permission and governance](#permission-and-governance) - **Mandatory:** Who may define, run, and read a workflow, and
  how every step is authorised and gated.
- [Interface](#interface) - **Reference:** API, CLI, and dashboard.
- [Designing a capability](#designing-a-capability) - **Mandatory:** The answers fleet management requires.
- [Integration points](#integration-points) - **Mandatory:** Interfaces other workstreams implement or replace.
- [Limits and gaps](#limits-and-gaps) - **Reference:** What this version does not do.

## Definitions and targets

A workflow belongs to one scope: the workspace root, a group, or an application. That scope decides who manages the
definition. A definition holds an ordered list of one to 50 steps and one to 100 targets. A target names a scope or one
instance. A scope target covers every active instance of applications that live in that scope or beneath it. A group
therefore covers the applications that live in it, and the workspace covers the whole fleet. Explicit instance targets
cover one instance each.

Targets are resolved when a run starts, not when the workflow is defined or scheduled. The resolved instances are
written to `workflow_run_targets` with their application, environment, name, and every target that produced them, so
the run keeps its list after membership, instances, or the definition change. Each instance appears once however many
targets or groups match it, and its provenance lists every match. An instance removed before the run starts is left
out. New members of a group, including instances created later, are covered by the next run because resolution reads
current membership. This version has no per-workflow approval for new members; every new member is covered and is
authorised separately at execution.

The base repository has only home membership: the membership resolver follows `scopes.lineage`. Included groups,
included applications, included instances, and rules are a separate workstream. Membership resolution is therefore
behind `workflows.Membership`, whose `Instances` method returns the instances of one scope. Replacing the
`ScopeMembership` implementation with one that walks included references and rules adds those members without changing
runs, provenance, or scheduling. Provenance records the originating target, not the path through included references;
a richer resolver can extend the origin record.

A workflow may be enabled or paused. A paused workflow refuses manual runs with `workflow_disabled` and its schedules
advance without creating runs.

## Steps

Steps run in order. Each step has a timeout in seconds for each attempt on each instance and a number of retries from
0 to 10. A step failure stops later steps: their results are recorded as skipped with `previous_step_failed`. A refused
instance is recorded as refused and does not stop other instances except through the failure limit.

| Kind | Configuration | Permission for each instance | Work ends when |
| --- | --- | --- | --- |
| `power` | `action`: `start`, `stop`, or `restart` | `instance.control` | The ordinary operation reaches `succeeded`, `failed`, or `cancelled` |
| `command` | `command`: one line of at most 4,096 bytes | `console.write` | The agent acknowledges the console write |
| `backup` | optional `label` | `backup.create` | The backup implementation reports completion |
| `deploy` | `releaseId` | `deployment.create` | The ordinary deployment reaches a terminal state |
| `wait` | `seconds` from 1 to 86,400 | none | The wait duration elapses. A wait as long as the step's time limit succeeds, and a longer one fails with `timeout` at the limit |

A command is sent through the existing console command mechanism and is audited as `console.command_sent`; its text is
never written to the audit log, event, error, or log. It is stored in the definition and in the run snapshot because
the agent must receive it.

A deployment step creates an ordinary deployment for the release's application and environment in the name of the
run's author, with a stable idempotency key, so the governance gate in [change-governance.md](change-governance.md)
judges it like a person's deployment. Instances outside the release's application and environment are recorded as
skipped with `not_in_release`. A deployment held as `awaiting_approval` fails the step with `approval_required` and
remains an ordinary waiting deployment; approving and starting it is a separate action by a person. A failed
deployment is retried by creating another ordinary deployment on the next attempt.

A backup step calls `workflows.BackupAction`, which the backups domain implements, and returns `workflows.Work` that
finishes when the backup itself reaches `available` or `failed`. The step creates an ordinary backup with the
deterministic key described below as `source: workflow` and optional `label`, records its ID on the instance result,
and fails with the backup's stable code when the backup fails. A repeated key adopts the backup already created and
never starts a second one. The backups handler requires `backup.create` for the instance in the author's name, so the
workflow authorisation and token checks below are preserved; there is no separate bypass for backup steps.

A power or deployment step records the operation or deployment ID on its instance result as soon as the work is
created. Creation uses a deterministic key derived from the run, step, instance or application and environment, and
attempt, so a server that resumes a run adopts the work it already created instead of creating a second one.

A console command has no such key, because the agent writes it to the console and keeps no record of it. If a server
stops while a command is being sent, the run does not send it again: that instance's result fails with
`command_unconfirmed`, and a person decides whether to retry.

## Schedules

A schedule belongs to one workflow. Its expression has five cron fields: minute, hour, day of month, month, and day of
week. Values, ranges, lists, and steps are accepted; weekday 0 and 7 are Sunday. Day-of-month and day-of-week use
standard cron matching: if both are restricted, either matching day qualifies. The time zone is an IANA name such as
`Australia/Brisbane` or `Europe/Berlin`; zone data is embedded so the result does not depend on the host.

A local time skipped by a daylight-saving jump does not run. A local time repeated by a daylight-saving fall-back runs
once. The next-run preview lists coming occurrences in UTC as JSON timestamps, using the same calculation as the
scheduler.

The scheduler examines due schedules on every tick. An occurrence noticed within the grace period, one minute by
default, runs late as normal. An occurrence noticed after the grace period is missed:

- `missedRun: skip` drops it and advances to the following occurrence without a run.
- `missedRun: run_once` creates one catch-up run and advances to the following occurrence.

Several occurrences that passed since the last look are folded into that one decision: at most one run is created for
one schedule each time the scheduler looks.

While a workflow has a queued or running run, the next occurrence follows `overlap`:

- `overlap: skip` creates a run record in `skipped` state with code `overlap_skipped` and starts no work.
- `overlap: cancel` asks active runs to cancel and queues the new run. A running run stops at its next check and its
  pending work is cancelled; work already accepted by an agent may still finish as an ordinary operation.

A schedule row is locked while it is evaluated, and the run records `scheduled_for` with a unique index on the
schedule and occurrence, so two servers cannot create the same occurrence. Disabled schedules have no next run and are
not examined. Deleting a workflow deletes its schedules and run records; the audit log keeps the actions.

## Runs and results

A manual run, a scheduled run, and a retry all create a queued row through the same path. The run snapshots the
workflow steps, the targets with provenance, the batch size, and the failure limit. Later edits to the definition do
not affect existing runs. Creating a run accepts an `Idempotency-Key`. A run with no matching instances ends as
`succeeded` with code `no_targets`; its steps are recorded as skipped.

Servers claim queued runs and runs whose claim has expired through the database, incrementing an attempt counter and
taking a claim until a deadline. A claim is renewed while the server works. Every later write checks the attempt
counter, so a server that lost its claim cannot change the run. When a server stops or dies, results left `running`
become pending again for the next claim, and completed results stay completed. All waiting happens outside database
transactions.

Within a step, pending instances are worked in batches of the run's batch size, at most that many at once. Attempts
per instance are bounded by the step retries. A timeout produces `timeout` and is retryable; permission refusals,
invalid requests, conflicts, and missing resources are terminal for that attempt. After each batch, the failure limit
is checked. A positive limit stops the run once that many instances have ended failed or refused; remaining pending
results become skipped with `failure_limit`. Zero means no limit. A step fails if any instance failed or was refused,
and the run fails if any step failed. Each step, each instance result, and the run has a state of succeeded, failed,
refused, skipped, or cancelled as applicable, with a stable code and safe message.

Cancelling a queued run ends it at once. Cancelling a running run sets a flag that the worker checks promptly; its
waits are cancelled, pending and running results become cancelled, and the run ends as `cancelled`. An ordinary
operation or deployment already handed to an agent is not terminated by cancelling the workflow run.

The retry endpoint creates a new run for the instances whose result in the original run is failed or refused. It keeps
their provenance, uses the current definition, records `retryOf`, and fails with `nothing_to_retry` when there are
none.

## Permission and governance

Reading, creating, editing, deleting, running, cancelling, and retrying workflows and schedules require
`schedule.manage` at the definition's scope, which the `operator` and `admin` roles include. Listing and reading runs
requires `operation.read` at the workflow's scope or on at least one target instance's application and environment,
so a viewer of an application can read runs that concern it. The API filters listings with the same rules. Every
query is scoped by workspace; another workspace returns `not_found`.

A manual run or retry acts as whoever requested it, and a scheduled run acts as the author of its schedule. Changing a
schedule makes the editor its author. Changing a workflow makes the editor the author of the workflow and of all its
schedules, so nobody can have steps they wrote run with somebody else's permissions.

Workflows never gain permission from membership. The run stores its author as a principal snapshot. At execution the
server attaches that principal and requires the step's permission for the instance's application and environment
before each attempt. A token author is also refused if the token has been revoked or expired. Losing a grant halfway
through a run therefore refuses the remaining steps and instances; work already accepted continues. Only deployment
steps pass a governance policy gate, because they create ordinary deployments. Other steps check permissions only.

Audit records cover definition and schedule changes (`workflow.created`, `workflow.updated`, `workflow.deleted`,
`workflow.schedule.created`, `workflow.schedule.updated`, `workflow.schedule.deleted`), runs (`workflow.run.created`,
`workflow.run.started`, `workflow.run.completed`, `workflow.run.cancelled`, `workflow.run.cancel_requested`,
`workflow.run.skipped`, `workflow.run.retried`), and console commands sent by command steps. They carry IDs, names,
states, counts, and codes, never command text or secret values. Audit writes append events of the same types for live
feeds and webhooks.

## Interface

The OpenAPI document defines workflows, runs, schedules, next-run previews, cancellation, and retry. The CLI exposes
`runtime workflow list|get|create|update|delete`, `runtime workflow run list|get|start|cancel|retry`, and
`runtime workflow schedule list|create|get|update|delete|next`. Definition creation and update read a JSON or YAML
definition with `-f`. The dashboard has a Workflows area and pages for a definition, its schedules, and a run with
targets, steps, and per-instance results. It can create, edit, and delete definitions and schedules, start runs
manually, preview next runs, cancel, and retry. It describes common schedules in words and always shows their cron
expression as well.

## Designing a capability

1. **Workspace, group, and instance.** The workspace lists every workflow, run, and failure. A group is a definition
   scope and a target, and new members are covered by the next run. An instance is an explicit target and its runs are
   listed by instance filter, with next runs from schedules that target it.
2. **Shared policies.** Definitions apply wherever they are scoped. Several targets that reach one instance do not
   multiply work; provenance lists every source. There are no per-workflow exemptions in this version. Policies for
   deployment steps come from [change-governance.md](change-governance.md).
3. **Joining or leaving a group.** Targets are fixed at run start. A later membership change affects the next run, not
   one already queued or running. An instance removed before a run starts is not resolved.
4. **Many instances and partial failure.** A run fixes one deduplicated list, works in batches with a failure limit,
   records each instance separately, continues past refused instances until the limit, and can retry failed ones.
5. **Counts and visibility.** Totals count each instance once. Results and codes are visible to readers with
   `operation.read` where they apply. Unknown or stale instances are not treated specially: a step reports what its
   operation does. Listings filter by the caller's grants.
6. **Filters and indexes.** Definitions filter by scope subtree and enabled state; runs by workflow, instance, and
   state; schedules by workflow. Indexes cover workflow scope, run claim state, run workflow and workspace, schedule
   due time, run targets by instance, and instance results by run and instance.
7. **Test at scale.** The tests exercise one workspace with several instances at a time and two servers. The 5,000
   instance target in [fleet-management.md](fleet-management.md) has not been measured for workflows yet.

## Integration points

- `workflows.Membership` resolves a scope to instances. The default follows homes; the included-groups workstream
  replaces it.
- `workflows.Actions` carries out power, command, backup, and deployment steps and returns `workflows.Work`.
- `workflows.BackupAction` is the narrow backup interface. The backups handler implements it directly and the server
  connects it to the action adapter; the adapter still has a fake in workflow unit tests.
- `workflows.Commander` is implemented by `sessions.Handler.SendCommand`, which reuses the console command path.
- `fleet.Handler.QueueInstanceCommand` and `fleet.Handler.DeployRelease` expose the ordinary operation and deployment
  paths to the server's workflow adapter, with idempotency keys.

Migration `00157_workflows.sql` owns the tables. No second migration was needed.

## Limits and gaps

- Included groups and rules are not in this base; membership follows homes only until the resolver is replaced.
- Backup steps are wired to the backups domain and exercised by an integration test with the real backup handler and
  agent; the workflow unit tests still supply a fake adapter for deterministic timing.
- Only deployment steps pass a policy gate. Approval of new group members by a workflow author is not implemented.
- A run's steps are sequential: a long wait holds later steps of that run. Steps within a step run in batches.
- A deployment step waits for the ordinary deployment of the whole application and environment, not a single
  instance, and fails when that deployment waits for approval.
- A workflow deletion removes its run history from the database, leaving only audit records.
- The three workflow tests of scale use small fleets and two servers; the 5,000 instance goal is unmeasured.
