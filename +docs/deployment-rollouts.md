# Deployment Rollouts

A target says how many instances an application has in one environment, and a deployment moves them to a release. The
reconciler creates, places, updates, and removes instances to match. It repeats every few seconds on every server, so a
missed notification only adds delay.

## Annotated Contents

- [Placement](#placement) - **Mandatory:** Who receives an instance and what it reserves.
- [Scaling](#scaling) - **Mandatory:** Which release a new instance gets and which instance leaves first.
- [Starting](#starting) - **Mandatory:** The gate, and what a held deployment may not do.
- [Progress](#progress) - **Mandatory:** The unavailability limit, readiness, and the active release.
- [Failure and cancellation](#failure-and-cancellation) - **Mandatory:** What stops, and what each instance keeps.
- [Commands](#commands) - **Mandatory:** Starting, stopping, and restarting one instance.
- [Unreachable agents](#unreachable-agents) - **Mandatory:** Stale and revoked agents.
- [Evidence intake](#evidence-intake) - **Mandatory:** How delivered journals enter the audit log.
- [Concurrency](#concurrency) - **Mandatory:** Lock order and lease recovery with several servers.

## Placement

An instance goes to an agent that reports, is not cordoned, has every label the target asks for, and has an available
provider with the capabilities the release needs. The agent must also have enough unreserved memory, CPU, and host
ports, and its provider must have room for another instance. Among those, the agent with the fewest instances of the
target wins, then the one with the fewest instances overall.

Reservations are made under one lock for each workspace, so concurrent placement cannot promise the same capacity twice.
During an update an instance reserves the larger of its old and new needs until the agent confirms the release. A
provider without `lifecycle` reserves nothing, because it runs no process.

An instance that fits nowhere stays `pending`, and capacity reports a reason for each agent. Placing an instance raises
its placement generation, which fences every earlier assignment as `agent-protocol.md` describes. The reconciler places
only instances without an agent and never moves one by itself. Changed labels therefore affect only later placements, and
the provider cannot change while instances exist.

## Scaling

A new instance gets the target's active release. If a rollout is in progress it joins that rollout and gets its release
instead. Neither needs approval.

Scaling down removes instances of revoked agents first, then unplaced ones, then those that are not ready, then those
with the highest number. An agent removes each through a `remove` operation, which is retried with increasing delays. An
instance no agent has ever touched is removed at once. Its record is kept, and its number becomes free.

## Starting

One function creates deployments and another starts them. Starting asks the gate in the transaction that begins the
rollout, and the gate allows, holds, or refuses. Without a configured gate every deployment starts when it is created. A
gate that fails returns `policy_unavailable`.

A held deployment is `awaiting_approval`. It has no operations, does not change the active release, and neither replaces
nor blocks another deployment. It can be cancelled. It keeps the provider, labels, and unavailability limit it was
requested with, and starting it after any of them changed fails with `deployment_outdated`. The number of replicas may
change.

A deployment that starts replaces an unfinished one, which becomes `cancelled`. Queued work is withdrawn, agents are
asked to stop work they hold, and the new deployment waits for each such instance.

The release's manifest digest is fixed when the deployment is requested. The gate judges that digest, every operation
carries it, and a release whose content no longer matches it is never sent. An instance created outside a rollout uses
the digest of the deployment that brought the active release.

The gate is asked again whenever an agent is about to receive one of the deployment's operations. If it no longer allows
the deployment, the operation is withdrawn and the deployment returns to `awaiting_approval`. Work already with an agent
finishes. Starting it again continues with the instances that remain. If the gate fails, the operation stays queued and
the agent receives its other work.

## Progress

A deployment updates at most `maxUnavailable` instances at a time. An instance that should be running and is not ready,
has no agent, or cannot be observed counts towards the limit, whatever the cause. Those instances are updated first
where possible, because updating them takes nothing further away. Instances a user stopped do not count and stay
stopped.

An update succeeds when its agent reports readiness, or maintained files for a provider without `lifecycle`. If nothing
can start, the deployment waits and its message says what for.

The release becomes active only when every instance has it. Until then a rollback target and any later replacement still
use the previous one. A deployment to zero instances succeeds at once.

## Failure and cancellation

The first failed update stops the rollout. Queued work is withdrawn, work with an agent finishes, and the deployment is
`failed`. Instances already updated keep the new release. The active release does not change. An instance whose update
failed wants the release it last ran successfully, which its agent has restored.

Cancelling does the same and also asks agents to stop work in progress. If every update had already succeeded, the
deployment is `succeeded`.

The reconciler never retries a release that failed on an instance. Create another deployment to retry it, to finish the
remaining instances, or to return to an earlier release.

## Commands

`start`, `stop`, and `restart` record whether the instance should run and queue an operation behind any update. A later
command replaces one that is still queued. A command is refused while the instance is being removed, has no agent, or
has no release, and with `provider_unsupported` when its provider lacks `lifecycle`.

## Unreachable agents

An agent that has not reported for 35 seconds is offline and its instances are `unknown`. They keep their reservations
and are not replaced, because they may still be running. The same applies while an agent's provider is unavailable.

A revoked agent can do nothing more. Its open operations fail with `agent_revoked`, and its instances leave rollouts and
the unavailability limit. They are not replaced automatically. Scaling down removes them from Runtime without confirming
that the application stopped.

## Evidence intake

`disconnected-operation.md` defines the journal. A batch holds at most 500 records in sequence order and commits
together with the sequence it acknowledges. Leases are not considered.

| Found | Recorded as |
| --- | --- |
| A sequence is missing | `evidence.missing` with the range, which then counts as received |
| A repeat differs from the original | `evidence.altered` with `repeat_altered`, once |
| A record does not match its own hash | `evidence.altered` with `hash_mismatch`, and its content is discarded |
| A record does not follow the one before it | `evidence.altered` with `chain_broken`, beside the record itself |
| A known agent starts another journal | `evidence.replaced` with the last sequence of the old one |
| Events were lost to a full journal | `evidence.lost` with the counts |
| An unknown word, or a resource that never belonged to the agent | `evidence.refused`, without the content |

None of these stops later records from being accepted. Only known actions, phases, and codes are stored, and only paths
that belong to a release the instance was given. An unknown code becomes `unrecognised`.

## Concurrency

Every change to a target's instances holds the target's row, then the workspace's placement lock, then an operation. A
transaction that takes them in another order can deadlock.

A server reissues an expired lease only after it has reached the database for one full lease duration without a failure.
Each server waits for itself. One that has been ready for that long is one that agents could have renewed with.

An operation is issued only when its instance has no earlier unfinished one, and only under the placement generation it
was created with. One whose instance has been placed again ends with `placement_superseded`. A reissued operation keeps
its identity, instance, and release, and has a higher attempt. The attempt is checked again after secrets are read, so they reach only
the attempt that holds the lease. Blob requests carry no attempt, and are allowed for releases the agent's own instances
and open operations need.
