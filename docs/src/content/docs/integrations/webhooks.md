---
title: Webhooks and events
description: Receiving a signed message when something changes, verifying it, and following events as a stream.
status: experimental
sidebar:
    order: 2
---

A webhook sends a message to an address of your choice whenever something happens in a workspace. Use it to post
deployments to a chat, start a test after a rollout, or ask another system for an approval.

A message says what happened and to what, but contains no names, configuration, or output. The receiver gets the details
through the API with its own token. A webhook can therefore never reveal more than the receiver is allowed to see.

## Creating a webhook

You need the permission `policy.manage` for the whole workspace. Webhooks are managed with the client or the API, as the
dashboard has no page for them yet:

```cli
runtime webhook create pipeline --url https://hooks.example.com/runtime --type "deployment.*"
```

The command prints the signing secret, which cannot be shown again. Repeat `--type` for several events, or leave it out
to receive all of them. A workspace can have ten webhooks.

The address must use HTTPS with a certificate that the server trusts. Runtime refuses private and local addresses,
because otherwise anybody who can create a webhook could reach systems in your internal network through the server. If
the receiver is there on purpose, the operator of the server permits its network, for example with
`RUNTIME_DELIVERY_NETWORKS=10.20.0.0/16`.

## What a message contains

```json
{
  "id": "3408-1129",
  "type": "deployment.finished",
  "workspaceId": "01a2ced0-03d9-7134-8966-8c88dad3c9c6",
  "resourceId": "01a2cef0-b34f-7bd8-99bd-323c7f8f6234",
  "scopeId": "01a2cedf-c88b-76e5-a785-1b6e5da1393f",
  "environmentId": "01a2ced0-044f-71fa-a752-3c02535dcd9e",
  "state": "succeeded",
  "at": "2027-01-01T01:50:10.902255Z"
}
```

`state` is the state at the moment when Runtime prepared the message, which can be later than the event. After a quick
deployment, even the message about its creation may already say `succeeded`.

These events are the most useful ones:

| Event | When |
| --- | --- |
| `deployment.finished` | A deployment has ended. `state` says how |
| `deployment.held` | A deployment waits for an approval |
| `proposal.approval_required` | A change of the configuration waits for an approval |
| `revision.published` | Somebody published configuration |
| `instance.updated` | The state of an instance changed |
| `agent.offline` | A machine has been silent for 90 seconds. Its applications continue, but cannot be changed |
| `agent.online` | A machine that was announced as offline reports again |
| `agent.updated` | A machine reports again after an interruption, or its settings changed |
| `agent.update_changed` | The update of a machine's agent began, ended, or failed |
| `runtime.update_available` | A newer release of Runtime can be installed |
| `runtime.update_changed` | An update of Runtime, or the replacement of its server, changed its state |
| `runtime.update_settings_changed` | The settings for updates of Runtime changed |
| `runtime.backup_failed` | A backup of Runtime itself failed |
| `runtime.backup_overdue` | A destination has had no successful backup of Runtime for too long |
| `runtime.backup_succeeded` | A backup of Runtime itself is complete |
| `runtime.backup_settings_changed` | The settings for backups of Runtime changed |
| `attention.raised`, `attention.resolved` | A problem with [live changes](/docs/runtime/loop) has lasted for five minutes, and has ended |

To find the names of other events, run `runtime events` and carry out the action that interests you.

## Receiving messages

A receiver has three duties:

1. **Verify the signature.** Anybody who learns the address of the receiver could send messages to it.
2. **Answer quickly** with a status from 200 to 299. Runtime waits for 15 seconds and regards anything else, including a
   redirect, as a failure. Put longer work into a queue.
3. **Ignore an `id` that it has already processed.** If a server fails at the wrong moment, a message can arrive twice.

Messages can also arrive in a different order, since one that failed is repeated while later ones go ahead. Do not
reconstruct a state from the sequence of messages. Read the current state through the API instead.

### Verifying the signature

Runtime signs messages as the [Standard Webhooks](https://www.standardwebhooks.com) specification describes, for which
libraries exist in many languages. In Python, the verification needs only the standard library:

```python
import base64
import hashlib
import hmac
import time


def verified(secret: str, headers, body: bytes) -> bool:
    identity = headers.get("webhook-id", "")
    timestamp = headers.get("webhook-timestamp", "")

    if not timestamp.isdigit() or abs(time.time() - int(timestamp)) > 300:
        return False

    key = base64.b64decode(secret.removeprefix("whsec_"))
    content = f"{identity}.{timestamp}.".encode() + body
    expected = base64.b64encode(hmac.new(key, content, hashlib.sha256).digest()).decode()
    signatures = headers.get("webhook-signature", "").split()

    return any(hmac.compare_digest(f"v1,{expected}", signature) for signature in signatures)
```

Pass the body exactly as it was received. If you parse the JSON first and write it again, the signature no longer
matches. The comparison of the time prevents somebody from recording a message and sending it again later.

### Replacing the secret

```cli
runtime webhook rotate-secret <webhook> --overlap 24h
```

During the overlap, each message carries a signature with the old and one with the new secret, and the code above
accepts either. You can therefore change the receiver over at any time in this period. If a secret has leaked, use
`--overlap 0s`, which makes the old one useless immediately.

## When a receiver fails

Runtime repeats a message with increasing delays for three days. `runtime webhook list` shows the state of each webhook
and its latest problem, and the history shows single messages:

```cli
runtime webhook deliveries <webhook> --state failed
```

| Problem | Meaning |
| --- | --- |
| `rejected` | The receiver answered with an error, whose number is shown under `STATUS`. 401 usually means that the receiver uses another secret |
| `redirected` | The receiver answered with a redirect, which Runtime does not follow. Use the final address |
| `tls_failed` | The certificate is invalid, or the server does not trust its issuer |
| `unreachable`, `timed_out` | No connection could be made, or the answer took longer than 15 seconds |
| `address_forbidden` | The name leads to a private address that the operator has not permitted |

`runtime webhook retry` sends a message again, including one that had been delivered.

If a receiver accepts nothing for three days, Runtime stops sending, and the webhook becomes `suspended`. Enable it
again with `runtime webhook update <webhook> --enabled`. It then receives the messages that were still waiting, but
not the events that happened in between, so let the receiver read the current state once.

## Approvals from another system

If a [policy](/docs/runtime/security/approvals) requires approvals, `proposal.approval_required` and `deployment.held`
tell an external system that a decision is needed. The system then reads the change and approves or rejects it through
the API, like any other reviewer. The answer to the webhook itself never counts as an approval, whatever it contains.

Give this system an account of its own. A token counts as the person who created it, and nobody can approve their own
change if the policy separates these duties.

## Following events as a stream

A program that runs all the time can hold a connection open instead of offering an address, which also works behind a
firewall:

```cli
runtime events
```

The API provides the same events as server-sent events at `/api/v1/workspaces/{workspaceId}/events`. If the connection
breaks, the client sends the ID of the last event it received as `Last-Event-ID`, and Runtime continues from there. The
event `stream.reset` says that this position is no longer stored. The program then has to read the current state again.
