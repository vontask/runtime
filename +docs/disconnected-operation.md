# Disconnected Operation

Losing contact with the control plane never stops an application, and never authorises anything new. This guide defines
what an agent may do from what it already holds, and how both sides agree again afterwards.

## Annotated Contents

- [Continuing and authorising](#continuing-and-authorising) - **Mandatory:** What is allowed without the control plane.
- [Held operations](#held-operations) - **Mandatory:** The point after which work may no longer begin.
- [Retained policy](#retained-policy) - **Mandatory:** Verification, freshness, and behaviour as policy ages.
- [Live changes while offline](#live-changes-while-offline) - **Mandatory:** Drift, timers, and queued observations.
- [Evidence journal](#evidence-journal) - **Mandatory:** Durable local audit events and their identity.
- [Exhaustion](#exhaustion) - **Mandatory:** What stops, what continues, and how loss is reported.
- [Control-plane outages](#control-plane-outages) - **Mandatory:** Refusal rules on the server.
- [Reconnection](#reconnection) - **Mandatory:** The order of recovery and how conflicts are settled.

## Continuing and authorising

| Without the control plane | Allowed |
| --- | --- |
| Applications keep running, including a provider restarting a crashed one on its active release | Yes |
| Starting active releases again after the machine restarts, for instances that should be running | Yes |
| Finishing a promotion that has begun, or restoring the last known good release after it fails | Yes |
| Recovering an interrupted promotion from its journal | Yes |
| Restoring already published content over drift, when retained policy requires it | Yes |
| Beginning a promotion, start, stop, restart, or removal after its lease expired | No |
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

## Retained policy

The server sends each agent a policy bundle holding the effective Loop settings of every instance assigned to it. A
bundle names its agent and workspace, carries an increasing version and issue time, and is signed by the installation's
key, which the agent pins during enrolment. The agent verifies all of these, writes the bundle durably, and only then
uses it. A lower version or invalid signature is refused and recorded, and the agent keeps the bundle it had.

Publication, deployment, and administration policies are not sent. Only the server evaluates them, so an agent has
nothing it could relax.

Freshness runs from the server's last confirmation of the bundle. The limit is 24 hours by default. Policy may set
another, and a mandatory policy caps what descendants may choose.

| State | Behaviour |
| --- | --- |
| Current | Apply the bundle |
| Stale, past the limit | Mandatory restoration continues. Restoration that is not mandatory stops, and drift is only recorded |
| Missing or unverifiable | Record drift and change nothing. Accept no operation that needs policy |

Age never makes an agent more permissive: a tolerated change is not accepted, and a mandatory rule does not lapse.
Restoring from stale mandatory policy could undo an edit approved during the outage. The live file is therefore always
backed up first, and the approved revision returns through the normal path.

## Live changes while offline

The agent records each detected change as an observation with its base release, path, digests, time, and retained policy
version. Content that contains protected substitutions stays on the machine and is marked as such. An observation is
never a revision or an approval.

A tolerance limit continues to run offline. The agent adds elapsed time across restarts and never lets a clock moved
backwards extend the limit. When the limit passes, it applies the policy's follow-up. `escalate` is journalled
locally and raised on reconnection.

Several observations of one path are reduced to the first and latest content plus a count.

## Evidence journal

The agent keeps an append-only journal of consequential local events: operations begun and ended, promotion, rollback,
recovery, drift, restoration, policy refusals, and lost contact. An event is flushed to disk before the action it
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

The server checks the gate again when an agent claims a deployment operation. If its approval was invalidated, or a
stricter policy applies, the deployment returns to `awaiting_approval` and the operation is not issued. Agents that
reconnect together spread their requests with random delays.

An instance's compliance during the outage is reported as `unknown` until its evidence has been processed.
