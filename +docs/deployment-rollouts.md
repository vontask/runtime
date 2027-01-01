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
- [Automatic rollback](#automatic-rollback) - **Mandatory:** When a failed rollout returns the previous release.
- [Live deployments](#live-deployments) - **Mandatory:** Replacing files while the application keeps running.
- [Rolling restarts](#rolling-restarts) - **Mandatory:** Restarting an application within its limits.
- [Commands](#commands) - **Mandatory:** Starting, stopping, and restarting chosen instances.
- [Lifecycle hooks](#lifecycle-hooks) - **Mandatory:** Draining, validation, and returning traffic.
- [Hook permissions](#hook-permissions) - **Mandatory:** Who may define a command that runs on a machine.
- [Hook failures](#hook-failures) - **Mandatory:** What each failure, cancellation, or crash leaves behind.
- [Unreachable agents](#unreachable-agents) - **Mandatory:** Stale and revoked agents.
- [Evidence intake](#evidence-intake) - **Mandatory:** How delivered journals enter the audit log.
- [Concurrency](#concurrency) - **Mandatory:** Lock order and lease recovery with several servers.

## Placement

An instance goes to an agent that reports, is not cordoned, has every label the target asks for, and has an available
provider with the capabilities the release needs. The provider must also be able to carry out the `noncompliance` action
of a `loop` policy that covers the instance. The agent must also have enough unreserved memory, CPU, and host
ports, and its provider must have room for another instance. A host port counts as taken if an instance reserves it or
was given it by the agent. Among those, the agent with the fewest instances of the target wins, then the one with the
fewest instances overall.

Placement uses the workload's `resources` and ignores its `limits`, so limits may add up to more than a machine has.
`agent-protocol.md` describes how limits are enforced.

Reservations are made under one lock for each workspace, so concurrent placement cannot promise the same capacity twice.
During an update an instance reserves the larger of its old and new needs until the agent confirms the release. A
provider without `lifecycle` reserves nothing, because it runs no process.

An instance that fits nowhere stays `pending`, and capacity reports the cause and a reason for each agent, as
`system-architecture.md` describes. Placing an instance raises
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

Creating a deployment and starting it are separate steps. Starting asks the gate in the transaction that begins the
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

By default the first failed update stops the rollout. Queued work is withdrawn, work with an agent finishes, and the
deployment is `failed`. Instances already updated keep the new release. The active release does not change. An instance
whose update failed wants the release it last ran successfully, which its agent has restored.

A workload can set `rollout.failureThreshold` to the number of failed instances that stops the rollout. Below it the
other instances are still updated, but any failure makes the deployment `failed`, and its release does not become
active. The rollout also stops below the threshold once nothing is in progress and the instances that are down use up
`maxUnavailable`, because it could never continue.

Cancelling does the same and also asks agents to stop work in progress. If every update had already succeeded, the
deployment is `succeeded`.

The reconciler never retries a release that failed on an instance. Create another deployment to retry it, to finish the
remaining instances, or to return to an earlier release.

## Automatic rollback

An application asks for this with `rollout.rollback` in its workload. When such a deployment fails, Runtime creates
another one that returns every instance to the release that was active before. It follows these rules:

- It happens only if an instance runs, or should run, the failed release. When the agents have already restored every
  instance themselves, there is nothing to undo.
- It passes the gate like any other deployment, so it can wait in `awaiting_approval`. It keeps the author of the failed
  deployment, who therefore still cannot approve it where a policy forbids that. The audit log names the system as the
  one who acted.
- If the gate refuses it, or its release has expired, the failed deployment's message says so and the refusal is
  audited. If policy cannot be read, the failed deployment stays unfinished until the reconciler can decide.
- A deployment with `rollbackOf` never causes another rollback, so two failing releases cannot alternate.
- A deployment that somebody cancelled is not rolled back.

## Live deployments

A deployment with `live` replaces files without stopping the application. Only live application creates one, as
`loop-synchronisation.md` describes. Requests through the API are always ordinary deployments, which leave an
application running only if its workload sets `live`.

It keeps to the gate, `maxUnavailable`, readiness, and the failure threshold like any other. It was compared with the
release that was active at the time, so starting it after another deployment has begun or finished fails with
`deployment_outdated`. An automatic rollback of a live deployment is live as well.

The agent compares the releases again, including the values of variables and secrets. It refuses with `restart_required`
before anything changes if more than files differs, if the application is not running although it should be, or if the
active release has not been confirmed as good. A stopped instance receives the files and stays stopped. An instance that
has no release yet gets an ordinary deployment.

Traffic is never taken away, so `drain` and `restore` do not run. After the files are in place the agent waits for
readiness, runs `validate`, and waits for readiness again. An application that has to be told to read its files again
can be told so in `validate`. Mark that hook as `repeatable`. If readiness or validation fails, the agent puts the
previous files back under the running application and runs the previous release's `validate` for them.

## Rolling restarts

Restarting an application creates a deployment of kind `restart`. It keeps to `maxUnavailable`, readiness, and the
failure threshold like an update, and restarts each instance on the release it already has. It needs the
`instance.control` permission, also to cancel it. It changes no release and therefore does not pass the gate.

A restart leaves out instances that somebody stopped, and never adds instances. It is refused with `not_deployed`
without an active release, with `deployment_active` while another deployment is running, and with `nothing_to_restart`
when no instance is running. A release deployment that starts replaces an unfinished restart.

## Commands

`start`, `stop`, and `restart` record whether the instance should run and queue an operation behind any update.
`reinstall` keeps that record and runs the installation again. It is refused with `nothing_to_install` when the active
release has no installation procedure. A later
command replaces one that is still queued. A command is refused while the instance is being removed, has no agent, or
has no release, and with `provider_unsupported` when its provider lacks `lifecycle`.

One request can command up to 100 instances. Each is checked, committed, and audited separately, so the response lists
an operation or an error for every instance and one refusal does not affect the others. `maxUnavailable` does not apply,
because the person chose the instances. Use a rolling restart to keep an application available.

## Lifecycle hooks

Hooks let a load balancer, proxy, or the application itself prepare for a stop. They belong to the workload, so they are
reviewed, released, and rolled back with it:

```json
{
  "hooks": {
    "drain": {"kind": "http", "method": "POST", "url": "http://balancer.internal:8404/drain", "waitSeconds": 5},
    "validate": {"kind": "command", "command": ["smoke-test", "${runtime.port.web}"], "timeoutSeconds": 60},
    "restore": {"kind": "http", "method": "POST", "url": "http://balancer.internal:8404/restore", "repeatable": true}
  }
}
```

| Hook | Runs | Success means |
| --- | --- | --- |
| `drain` | Before a running application is stopped | New work goes elsewhere and existing work has finished |
| `validate` | After readiness, before traffic returns | The application may receive traffic |
| `restore` | After validation, or when a drained application is not stopped after all | Traffic has returned |

A deployment uses the hooks of the release it brings, including `drain`. Other operations use those of the active
release. A first deployment has nothing to drain, and a removal only drains. When a failed release is replaced by the
one before it, that release's `restore` runs without another validation, and an instance counts as ready only once
`restore` has succeeded. Hooks do not run when a provider restarts a crashed application or a machine starts again, and
are ignored for a provider without `lifecycle`. `drain` requires `restore`, because a cancelled operation could not
return traffic otherwise.

**Kinds.** `command` runs a program on the agent's machine, `http` sends a request, and `console` sends one line through
a provider with the `console` capability. Placement leaves out agents whose provider lacks a capability that a hook
needs. An older agent refuses a release with hooks, because its manifest has format 3.

**Identity.** Every instance of a release has the same hook, so the agent says which one is meant. An HTTP request
carries the headers `Runtime-Hook-Phase`, `Runtime-Instance-Id`, `Runtime-Instance-Name`, and `Runtime-Operation-Id`,
which a release cannot replace. A program gets the same values as `RUNTIME_HOOK_PHASE`, `RUNTIME_INSTANCE_ID`,
`RUNTIME_INSTANCE_NAME`, and `RUNTIME_OPERATION_ID`. Neither proves who sent a request. Give the hook a secret variable
in a header for that. Text in a hook can refer to variables, as `configuration-resolution.md` describes.

**Limits.** A run may take 30 seconds unless `timeoutSeconds` allows up to 3600. `waitSeconds` waits after a success,
for a balancer that answers before its connections have finished. `retries` allows up to 10 more runs and requires
`repeatable`, which declares that running the hook again does no harm.

**Results.** Each run is an operation event with its phase, kind, state, error code, number, and duration, and is
recorded in the agent's evidence journal. Output is limited to 2048 bytes. Control characters and the release's secret
values, also in common encodings, are removed before it leaves the machine. A secret that a hook transforms in another
way cannot be recognised, so hooks should not print them.

## Hook permissions

A release can only name a command. In the agent's own configuration, the machine's administrator decides which names
exist and which program each one runs. The control plane cannot read or change that list, and an agent allows no command
by default. Without this rule, anyone who can publish a workload could run any program as the agent's account.

| Setting | Allows | Default |
| --- | --- | --- |
| `RUNTIME_HOOK_COMMANDS` | Programs by name, such as `smoke-test=/usr/local/bin/smoke-test` | None |
| `RUNTIME_HOOK_DESTINATIONS` | Guarded addresses, such as `127.0.0.1:8404` or `169.254.10.0/24` | None |

A release still chooses the arguments, so an allowed program must treat them as untrusted input. Do not allow a shell or
an interpreter. The program runs as the agent's account without a shell or input. Of the agent's environment it gets
only basic variables such as `PATH`, and none of the agent's settings. Whatever it started is ended with it.

HTTP hooks can reach other machines without local permission, including private networks. Loopback, link-local,
multicast, and cloud metadata addresses and the machine's own addresses need it. The agent checks the address it
connects to, not only the name, follows no redirect, and uses no proxy. A status from 200 to 299 is a success.

A hook that the agent does not allow fails the operation with `hook_refused` before anything changes.

## Hook failures

| What happens | Result |
| --- | --- |
| `drain` fails | `restore` runs, the application keeps running, and the operation fails with `drain_failed` |
| `drain` fails with `onFailure: continue`, or during a removal | The operation continues |
| `validate` fails during a deployment | The previous release is restored, and the operation fails with `validation_failed` |
| `restore` fails during a deployment | The previous release is restored, and the operation fails with `restore_failed` |
| Either fails during a start or restart | The application runs without traffic, is not ready, and the operation fails |
| The operation is cancelled during `drain` | The hook is stopped, `restore` runs, and the operation is `cancelled` |
| The operation is cancelled later | It runs to completion, because the application has been stopped |

An instance left without traffic says so and uses up `maxUnavailable`. Correct the cause and send `start`, which
validates the running application and returns its traffic.

**Crashes.** The agent records a hook on disk before running it. After a crash it cannot know whether the hook finished.
A `repeatable` hook runs again. Any other hook runs at most once in an operation, so the next attempt records
`hook_interrupted` and treats it as failed, with the result in the table. The same applies when the record itself was
lost. An agent that restarts while the control plane is unreachable still returns traffic to an application that is
running and ready, under the same rule. Mark `restore` as `repeatable` wherever possible, because otherwise a crash
during it leaves the instance without traffic until somebody acts.

An agent fenced by a newer placement stops the application without draining it.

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
