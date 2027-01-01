# Disconnected Operation

Losing contact with the control plane never stops an application, and never authorises anything new. This guide defines
what an agent may do from what it already holds, and how both sides agree again afterwards.

## Annotated Contents

- [Continuing and authorising](#continuing-and-authorising) - **Mandatory:** What is allowed without the control plane.
- [Held operations](#held-operations) - **Mandatory:** Exact authorisation, expiry, and safe repetition.
- [Retained policy](#retained-policy) - **Mandatory:** Verification, freshness, and behaviour as policy ages.
- [Live changes while offline](#live-changes-while-offline) - **Mandatory:** Drift, timers, and queued observations.
- [Evidence journal](#evidence-journal) - **Mandatory:** Durable local audit events and their identity.
- [Exhaustion](#exhaustion) - **Mandatory:** What stops, what continues, and optional stricter enforcement.
- [Control-plane outages](#control-plane-outages) - **Mandatory:** Refusal rules on the server.
- [Reconnection](#reconnection) - **Mandatory:** The order of recovery and how conflicts are settled.

## Continuing and authorising

| Without the control plane | Allowed |
| --- | --- |
| Applications keep running, and crashed ones restart on their active release within their crash policy | Yes |
| Starting active releases again after the machine restarts, for instances that should be running | Yes |
| Finishing a promotion that has begun, or restoring the last known good release after it fails | Yes |
| Recovering an interrupted promotion from its journal | Yes |
| Returning traffic that an interrupted operation took away, as `deployment-rollouts.md` describes | Yes |
| Erasing files whose configured retention has ended | Yes |
| Restoring already published content over drift, when retained policy requires it | Yes |
| Finishing the placement of a transferred file that has begun | Yes |
| Beginning a promotion, start, stop, restart, or removal after its lease expired | No |
| Beginning or continuing a transfer without a valid claim, also directly between agents | No |
| Starting an instance that was stopped for its final copy to another machine | No |
| Publishing a change, opening or approving a proposal, or starting a deployment | No |
| Using a policy that is less strict than the last verified one | No |

Everything allowed either preserves what was authorised earlier or returns to it. The agent has no local command
that grants new authority. A machine administrator can still change files and processes directly. That is drift with an
`unknown` author, not a Runtime operation.

## Held operations

A lease authorises work to begin, not only to report it. The agent counts lease time on a monotonic clock from the
moment it sent the last successful claim or renewal, so a slow reply or changed system clock cannot extend it. If
renewal has not succeeded by then, the agent stops at the next safe point and does not begin to change the instance.

Once it has begun, the operation runs to completion even if the lease expires, because stopping halfway would take the
application down. The result is then evidence rather than a result: the server may already have issued another attempt.
It records what happened and lets the new attempt converge.

An agent that gives an attempt up before it began records that as well, with `lease_expired` or `lease_lost`, so that
nobody has to guess whether the instance was touched. What the evidence says about an attempt without a result is shown
with the attempt, in the operation. It never changes the state of the operation.

### Exact authorisation

A claimed operation authorises one attempt and nothing else. It names the agent, instance, placement generation,
operation, attempt, kind, and, for a deployment, the release ID and manifest digest that passed the gate. The agent
refuses an operation addressed to another agent, with an older placement generation, or whose manifest does not match its
digest. Validity is the lease. Secrets are delivered with the
attempt and are not kept for another.

The agent durably records each attempt before acting on it. It refuses an attempt it has already seen, a lower attempt,
and any operation it has completed. This holds after a restart and against a repeated server response.

### Repeated operations

An operation reissued with a higher attempt continues from recorded effects instead of repeating them:

- A completed operation returns its recorded outcome without acting again.
- `restart` records the process it replaced. If a different process is already running because of this operation, it
  only checks readiness.
- `remove` records its retention directory before moving anything, so a repeat finishes the same move and never touches
  files created by a later instance.
- `deploy` resumes from the promotion journal, and does not back up or delete the same path twice.
- A hook that is not marked `repeatable` never runs again in the same operation.
- A late attempt never acts after a newer operation has completed on the instance.

If the record itself is damaged, an effect whose outcome cannot be established is not repeated. `agent-protocol.md`
describes the recovery.

## Retained policy

The server sends each agent a policy bundle holding the effective Loop settings of every instance assigned to it. A
bundle names its agent and workspace, carries an increasing version and issue time, and is signed by the installation's
key, which the agent pins during enrolment. The agent verifies all of these, writes the bundle durably, and only then
uses it. A lower version or invalid signature is refused and recorded, and the agent keeps the bundle it had.

An agent that enrolled before bundles existed holds no key. It pins the key of the first bundle that it receives over
its authenticated connection, stores it with its identity, and logs the fingerprint once. Enrolment delivers the key
through the same channel, so this is equally trustworthy. From then on the agent accepts only that key and its
successors.

The agent reads its bundle when it starts, after every reconnection, when a report names a newer version, and once an
hour. An answer that names the version it holds confirms the bundle. Version zero confirms nothing, and the agent keeps
what it has. Before it uses the stored bundle after a restart, it verifies the bundle again and refuses one older than
the last it accepted.

The server compares what a bundle depends on at each report, so a changed policy, placement, or position of an
application needs no announcement to reach the agent. A domain that decides about an instance, for example with a ruling,
refreshes the bundle in the same transaction. A full comparison every five minutes covers whatever was missed. A new
version is issued only when the content differs, or when a quarter of the shortest freshness limit in it has passed.
Versions follow the clock, so a database restored from a backup issues higher ones than agents already hold.

An agent receives mandates only for its own instances that a `loop` policy covers. It has no bundle before the first
mandate, and an empty bundle after the last one ends.

The signature is made when the agent reads the bundle, with the master key that is active then. After a change of the
master key, the answer carries the statements by which each earlier key names its successor. The agent accepts the new
key only if they lead to it from the pinned one.

Publication, deployment, and administration policies are not sent. Only the server evaluates them, so an agent has
nothing it could relax.

Freshness runs from the server's last confirmation of the bundle. The limit is 24 hours by default. Policy may set
another, and a mandatory policy caps what descendants may choose.

| State | Behaviour |
| --- | --- |
| Current | Apply the bundle |
| Stale, past the limit | Mandatory restoration continues. Restoration that is not mandatory stops, and drift is only recorded |
| Current or stale, after a [loss](loop-synchronisation.md#safeguards) | Restore nothing until the server has judged it |
| Missing or unverifiable | Change nothing. Drift is still counted on the instance, but its changes are not captured |

An operation carries its own authorisation from the server's gate, so the agent performs it whatever the state of the
bundle. An instance in [quarantine](#prolonged-noncompliance) is the exception.

Age never makes an agent more permissive: a tolerated change is not accepted, and a mandatory rule does not lapse.
Restoring from stale mandatory policy could undo an edit approved during the outage. The live file is therefore always
backed up first, and the approved revision returns through the normal path.

## Live changes while offline

The agent records each detected change as an observation with its base release, path, digests, time, and retained policy
version. Content that contains protected substitutions stays on the machine and is marked as such. An observation is
never a revision or an approval.

An operation may replace files that somebody has just edited, including an edit that has not settled yet. The agent
records such edits before the operation writes anything, and sends them later for the release they were made against.

A tolerance limit continues to run offline. The agent adds elapsed time across restarts and never lets a clock moved
backwards extend the limit. When the limit passes, it applies the policy's follow-up. `escalate` is journalled
locally and raised on reconnection.

Several observations of one path are reduced to the latest content, the times of the first and the latest change, and a
count. Earlier content in between is not kept.

## Evidence journal

The agent keeps an append-only journal of consequential local events: operations begun and ended, promotion, rollback,
recovery, crashes, exceeded storage limits, removed images, drift, restoration, policy refusals, and lost contact. An event is flushed to disk before the action it
announces begins, and its outcome follows as a second event. An announcement without an outcome therefore shows that the
agent was interrupted.

Each event carries the agent, a journal ID created with the journal, a sequence number, a unique event ID, a hash
linking it to the previous event, and both its local time and the operation or policy that applied. Secret values, file
content, and provider error text are never included.

The server accepts events in order and returns the highest sequence it has committed to the audit log. The agent deletes
only acknowledged events. An event is identified by journal and sequence:

- A repeated event with the same hash is acknowledged and not recorded again.
- A repeated event with a different hash is refused and recorded as an integrity failure.
- A missing sequence is recorded as a gap, never silently skipped.
- A summary of lost events is fixed before it is first sent, so a restart before the acknowledgement repeats the same
  counts instead of adding to them.
- A new journal ID from a known agent is recorded with the last sequence received from the old one, because events may
  be lost.

The server adds its receive time and marks late events. Agent time is reported and never used for ordering or for
deciding authorisation. Evidence is accepted for an operation whose lease was lost.

## Exhaustion

The journal has a fixed size, reserved on disk when the agent starts, with part kept back for events that end or repair
work already begun.

1. **Three quarters full.** Repeated drift observations are combined, and the agent reports pressure if it is connected.
2. **Ordinary space full.** The agent claims no operations and starts no optional restoration. Mandatory restoration and
   work already begun use the reserve.
3. **Reserve full.** Mandatory restoration pauses and the instance is marked `noncompliant`. A fixed summary record
   counts events that could not be kept, by kind, with their first and last times.

The oldest events are never overwritten. Applications keep running at every stage. The same rules apply when the journal
cannot be written for any other reason. An instance is never reported compliant for a period whose evidence was lost.

### Prolonged noncompliance

Noncompliance changes nothing about a running application unless a policy says otherwise. A `loop` policy may set
`noncompliance`, which applies after a grace period:

| Action | After the grace period |
| --- | --- |
| `continue` | The application keeps running. This is the default |
| `escalate` | An attention event is raised, and repeated until compliance returns |
| `quarantine` | Published ports are withdrawn while the process keeps running, and only repair is accepted |
| `shutdown` | The application is stopped gracefully and stays stopped until an operator starts it |

`quarantine` and `shutdown` must be chosen explicitly with a grace period, and require a provider with the matching
capability. A policy the provider cannot enforce is refused when it is saved. An instance that such a policy covers is
not placed on a provider that cannot enforce it, and capacity names `noncompliance_unsupported` as the reason. If a
provider loses the capability later, or an instance that is already placed comes under the policy by moving, the
instance shows the action and the missing capabilities as `unenforced`, so the policy never appears to be in force. It
keeps running. The agent counts the grace period offline, using the elapsed-time rules above, and announces the
action in the journal before taking it. If even that cannot be written, a mandatory action still proceeds and is
reported from the fixed summary record. Quarantine ends when compliance returns.

- **Only repair is accepted** means that a quarantined instance can be deployed, reinstalled, stopped, removed, and
  erased. Every other operation fails with `instance_quarantined`. An application that a repair starts is withdrawn
  again directly afterwards.
- **Docker cannot withdraw a port from a running container.** The agent therefore takes the container off its network,
  and the application loses its outgoing connections as well until the quarantine ends.
- **A shutdown happens once.** If an operator starts the application again before compliance returns, the agent does not
  stop it a second time. When compliance returns, the application stays stopped.
- **A missing bundle ends nothing.** A quarantine or shutdown in force remains until a verified bundle shows compliance.
  A bundle that is only stale leads to the action once the grace period has passed.

## Control-plane outages

- If PostgreSQL is unavailable, every request that changes state fails. Nothing is queued in memory to be applied later.
- If policy or approval state cannot be read, the gate refuses with `policy_unavailable`. It never assumes there is no
  policy.
- If the audit record cannot be written, the change fails as described in `audit-log.md`.
- Expired leases are not reissued until one full lease duration after the server becomes ready, so agents can renew or
  deliver results first.
- Approval limits and tolerance deadlines continue during an outage and are evaluated before new work starts.

An emergency override also needs the control plane. There is no offline override.

## Reconnection

1. The agent authenticates and both sides check the protocol version. A revoked agent is refused and keeps its journal.
2. The agent obtains and verifies the current policy bundle.
3. It delivers journalled evidence and held results, oldest first.
4. It sends a complete state report.
5. It submits drift observations. The server evaluates each one against current policy and the current revision. A
   change made under a `direct` policy becomes a proposal, or stays drift, if current policy says so. A conflicting base
   follows normal conflict rules.
6. It claims work once policy is current and the journal has ordinary space. A long journal continues to drain
   meanwhile.

Sessions and [file transfers](file-transfers.md#interfaces) use separate channels and do not wait for this order. The
server authorises each of them at the moment the agent asks.

[File jobs](instance-sessions.md#file-jobs) keep preparing without contact, but put nothing in place until the server has
confirmed the author's access again. A cancellation made during an outage reaches the job when the channel is open.

The server checks the gate again when an agent claims a deployment operation. If its approval was invalidated, or a
stricter policy applies, the deployment returns to `awaiting_approval` and the operation is not issued. Agents that
reconnect together spread their requests with random delays.

### Work that ended differently on each side

An operation can end on the server while its agent finishes it without contact, for example because the approval was
withdrawn, somebody cancelled the deployment, or no attempts were left.

| On the server | The agent | What follows |
| --- | --- | --- |
| Still queued | Finished it | The next attempt returns the recorded outcome and settles the operation |
| Still queued, approval withdrawn | Never began it | The operation is cancelled with `approval_required`, and the instance is unchanged |
| Still queued, approval withdrawn | Finished it | As above, and the instance runs a release that is not wanted |
| Failed or cancelled | Finished it | The operation keeps its state, and the instance runs a release that is not wanted |

In the last two cases the server records `operation.contradicted` with the agent as the reporter and raises
`attention.raised`, once for the operation and whichever of the two arrives first. The instance names the operation, the
deployment, and the release as its `deviation` for as long as it runs that release. Runtime does not change it back by
itself, because that would be new work that nobody approved. Deploying a release to the application settles it, also the
one that is already active.

A deployment held at a claim says that it had started, what is missing, and which approvals no longer count and why: the
reviewer left the workspace or may no longer review, or the token was revoked or has expired.

An instance's compliance during the outage is reported as `unknown` until its evidence has been processed.
