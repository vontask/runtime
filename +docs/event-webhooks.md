# Event Webhooks

A webhook tells a system outside Runtime that something changed in a workspace. Its messages identify the change and
never contain configuration, so the receiver reads the details through the API with its own permissions.

## Annotated Contents

- [Messages](#messages) - **Mandatory:** What a message contains, and why it is not a source of truth.
- [Signatures](#signatures) - **Mandatory:** Verifying a message, and replacing the signing secret.
- [Delivery](#delivery) - **Mandatory:** Duplicates, order, retries, and what several servers do.
- [Failing endpoints](#failing-endpoints) - **Mandatory:** When a webhook is disabled, and how to resume it.
- [Attention](#attention) - **Mandatory:** Problems with live changes that somebody should look at.
- [Agents](#agents) - **Mandatory:** When an agent is announced as offline or online.
- [Runtime updates](#runtime-updates) - **Reference:** Updates of the control plane and agents.
- [Backups of Runtime](#backups-of-runtime) - **Reference:** Events about backups of the control plane.
- [Approvals](#approvals) - **Mandatory:** How an outside system learns of a pending decision and records one.
- [Management](#management) - **Mandatory:** Permissions, policies, limits, and permitted addresses.

## Messages

A message is a JSON object with the event's `id`, `type`, `workspaceId`, and time, and where they apply the
`resourceId`, `scopeId`, `environmentId`, and `state`. It never holds a name, a configuration value, a secret, or text
from an application. Anything added to a message must keep that rule, because the endpoint has no permissions of its own
that could limit what it receives.

The events are the same ones that `GET /events` streams, with the same IDs. A webhook gets every event of its workspace,
or only the types it names. `deployment.*` names every type that begins with `deployment.`.

`state` is the state that a deployment, operation, instance, agent, proposal, or draft had when Runtime prepared the
message, which can be later than the event. Read the resource before acting on it.

## Signatures

Messages follow the [Standard Webhooks](https://www.standardwebhooks.com) specification, so its libraries can verify
them. The signature is an HMAC-SHA256 over the ID, the time of the attempt, and the exact body:

| Header | Content |
| --- | --- |
| `webhook-id` | The event ID, equal to `id` in the body |
| `webhook-timestamp` | When this attempt was signed, in Unix seconds |
| `webhook-signature` | One or more signatures separated by spaces, each beginning with `v1,` |

A receiver verifies the signature before it reads the body and rejects a timestamp more than a few minutes old.
Otherwise somebody who recorded a message could send it again later.

Runtime creates the secret and shows it once, when the webhook is created or its secret is rotated. After a rotation the
previous secret signs beside the new one for 24 hours, or for the overlap that the caller chooses. A receiver that knows
either secret accepts every message in that time, so it can change over without losing any. A second rotation during the
overlap fails with `rotation_pending`, because it would cut short the time that was promised. An overlap of zero is
always allowed and ends every earlier secret at once. Use it when a secret has leaked.

## Delivery

An endpoint accepts a message by answering with a 2xx status within 15 seconds. Runtime does not follow redirects, and
ignores, never stores, and never logs what the endpoint writes in its answer.

- **Duplicates.** Delivery is at least once. If a server stops after the endpoint accepted a message and before that was
  recorded, another server sends it again. The receiver must discard an ID that it has already processed.
- **Order.** Runtime sends one message at a time to each webhook, oldest first. A message that failed waits for its own
  retry while later ones go ahead, so one that an endpoint cannot process does not hold back the rest. A receiver must
  therefore not depend on the order. Reading the current state through the API avoids the problem.
- **Running changes.** A message waits until every older change in Runtime's own database has ended, so that none is
  passed over. Other databases on the same PostgreSQL server do not delay it.
- **Several servers.** They share the work through leases in the database. A slow endpoint occupies one of the eight
  messages that a server can send at the same time.

The delay between attempts grows to one hour for a message, and to five minutes for a webhook whose endpoint accepts
nothing. After an outage the waiting messages follow the first success without waiting for their own delays.

Runtime keeps each message, its state, its number of attempts, and the code or HTTP status of its latest failure for
seven days. `POST /webhooks/{webhookId}/deliveries/{deliveryId}/retry` sends a failed message again.

## Failing endpoints

A message is retried for 72 hours and then becomes `failed`. A webhook that has accepted nothing for 72 hours is
disabled and its state becomes `suspended`, which the audit log records as `webhook.disabled`. The third failure in a
row is recorded as `webhook.failed`, and the next success as `webhook.recovered`.

Enabling the webhook again continues with the messages that were still waiting. Events that happened while it was
disabled are not sent, so a receiver that needs a complete picture reads the current state through the API after an
interruption. The boundary is not exact: an event that was recorded moments before a webhook was created or enabled can
still be sent.

## Attention

Loop announces each state that a live change reaches as `loop_change.` with the state's name. Most of these need nobody.
Two further events are meant for alerts:

| Event | Meaning |
| --- | --- |
| `attention.raised` | A problem with live changes, such as a conflict or a suspension, has lasted for five minutes |
| `attention.resolved` | A problem that was raised has ended |

Each problem is announced once, however often Loop runs into it again.

## Agents

| Event | Meaning |
| --- | --- |
| `agent.offline` | An agent has been silent for 90 seconds |
| `agent.online` | An agent that was announced as offline has reported again |

Screens show an agent as offline after 35 seconds. The events wait longer, so that a short interruption announces
nothing. The announced state is stored with the agent and changes in the transaction that records the event, which is
also an audit record by `system`. Several servers therefore announce each change once. A server judges silence only after
it has run, and reached the database without a pause, for 90 seconds. Revoked agents and agents that never reported are
not announced. There is one event for an agent and none for its instances.

## Runtime updates

| Event | Meaning |
| --- | --- |
| `runtime.update_available` | A newer release was verified and can be installed |
| `runtime.update_changed` | A run, or the replacement of the control plane, changed its state |
| `runtime.update_settings_changed` | An administrator changed the channel, pin, policy, or windows |
| `agent.update_changed` | The replacement of an agent in this workspace changed its state |

The first three concern the installation and are therefore sent to every workspace. None of them carries details, since
only an administrator of the installation may read them. `runtime-updates.md` defines the runs.

## Backups of Runtime

| Event | Meaning |
| --- | --- |
| `runtime.backup_succeeded` | A backup of the control plane is complete, or another tool reported one |
| `runtime.backup_failed` | A backup of the control plane failed for good, or another tool reported a failure |
| `runtime.backup_overdue` | A destination has had no success for the configured time. It is announced once |
| `runtime.backup_settings_changed` | An administrator changed the mode, schedule, retention, or warning |

Like updates, these concern the installation and are sent to every workspace without details.
[control-recovery.md](control-recovery.md) defines the backups. Those of instances have events of their own.

## Approvals

These events tell an approval system to look:

| Event | Meaning |
| --- | --- |
| `proposal.approval_required` | A submitted proposal needs an approval |
| `proposal.approvals_changed` | A publication, or a change of policies or access, may have invalidated an approval |
| `deployment.held` | A deployment waits for an approval |
| `deployment.approvals_changed` | A change of policies or access may have invalidated a deployment's approval |

A token that expires or is revoked also invalidates its approvals, without an event. The events only announce. The gate
in `change-governance.md` calculates the requirements when somebody publishes or starts the change, whether or not an
event was delivered. **An endpoint's answer is never an approval**, whatever it contains.

To decide, the system reads the proposal or deployment and calls the ordinary approval or rejection endpoint with an API
token. Every rule for reviewers applies to it:

- The token needs `proposal.review` wherever the change applies.
- It acts for the user who created it. The two count as one person, and neither can approve a change that the user wrote
  when the policy separates duties. Give an approval system a user of its own.
- An approval names the digests that were reviewed. It fails if the change has moved on, and stops counting when the
  content or impact changes, or when the token is revoked or expires.

## Management

Reading webhooks and their history needs `audit.read` at the root of the workspace, and changing them needs
`policy.manage` there. A workspace has at most ten. Every change is audited, and the audit record names only the host of
the address, because some receivers put a token in the path.

An `administration` policy governs enabling and disabling a webhook, the types it gets while it is enabled, and its
deletion. Create it disabled, then propose to enable it. A new name or a new secret needs no approval.

The rules for addresses are those of audit destinations in `audit-log.md`, including `RUNTIME_DELIVERY_NETWORKS`.
Signing secrets are encrypted under the master key and move to a new one as `key-rotation.md` describes.
