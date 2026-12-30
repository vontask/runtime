# Agent Protocol

Agents make outbound HTTPS requests to the control plane. Managed machines need no inbound access. The wire types are in
`internal/protocol`.

## Annotated Contents

- [Requests](#requests) - **Mandatory:** The endpoints and their authority.
- [Leases](#leases) - **Mandatory:** Timing, renewal, and fencing.
- [Operations](#operations) - **Mandatory:** What each operation kind guarantees.
- [Reports](#reports) - **Mandatory:** How observed state is replaced.
- [Providers](#providers) - **Mandatory:** Capabilities instead of assumed uniformity.

## Requests

| Request | Purpose |
| --- | --- |
| `POST /agent/v1/enrol` | Exchange a single-use token for an agent ID and credential |
| `POST /agent/v1/reports` | Replace the agent's observed state, capacity, and provider capabilities |
| `POST /agent/v1/claims` | Wait for one operation. Returns `204` when the wait ends without work |
| `POST /agent/v1/operations/{id}/renewals` | Extend a lease and deliver progress events |
| `POST /agent/v1/operations/{id}/results` | Record the final result |
| `POST /agent/v1/evidence` | Deliver journalled audit events. Returns the highest sequence committed |
| `GET /agent/v1/policies` | Read the signed policy bundle for this agent |
| `GET /agent/v1/blobs/{digest}` | Read content referenced by a release assigned to this agent |

All requests except enrolment carry `Authorization: Bearer <credential>` and `Runtime-Protocol: <integer>`. Errors use
the public API's structured error body.

## Leases

A lease lasts 30 seconds and the agent renews it every 10. A renewal or result must name the current attempt. A mismatch
returns `lease_lost`, after which the agent stops at the next safe point and reports nothing further for that attempt
except audit evidence. An agent that cannot renew treats its lease as expired when its own monotonic clock reaches the
lease duration, and may not begin changing the instance after that. A repeated result for an attempt already recorded
returns success. A renewal response may ask the agent to cancel. Cancellation is honoured until promotion begins. After
that the operation runs to completion.

The agent writes a finished result to disk before sending it and retries until the server accepts or rejects it.

## Operations

- `deploy` ensures the instance exists with the release's workload definition, promotes the release, starts it if it
  should be running, and waits for readiness.
- `start`, `stop`, and `restart` change only the process.
- `remove` deletes the provider's instance and moves its files to a dated retention directory. Before the move it erases
  everything that may hold a secret: files rendered from templates, backups of them, and stored release trees. Other
  application data is never erased immediately.

An agent runs operations for different instances concurrently up to its configured limit.

## Reports

An agent reports every 10 seconds and after an instance changes. A report is complete: an instance it omits is no longer
present on that agent. When a provider cannot be reached, the agent still lists the instances it knows from its own
records and marks the provider unavailable. The server treats those instances as `unknown`. An incomplete observation is
never evidence of removal. Reports carry an increasing sequence, and an older sequence is ignored. The server uses its
own receive time for freshness, so agent clock errors cannot make stale state look current.

## Providers

A provider declares its capabilities, and the server refuses an operation or placement the provider cannot perform.

| Provider | Lifecycle | Behaviour |
| --- | --- | --- |
| `docker` | Yes | Runs one container for each instance with its `files` directory mounted |
| `files` | No | Maintains files for an application that something else runs |

Providers label what they create with the instance ID. After a restart the agent finds its instances from those labels,
so losing agent state cannot cause a duplicate.
