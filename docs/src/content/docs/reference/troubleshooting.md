---
title: Troubleshooting
description: Finding the cause of a problem by its symptom, from sign-in to a deployment that does not become ready.
status: experimental
sidebar:
    order: 5
---

This page is organised by what you see. If you have a code such as `port_conflict`, the
[list of error codes](/docs/runtime/reference/error-codes) explains each of them.

## Where to look first

| Question | Command |
| --- | --- |
| Did the deployment succeed? | `runtime deployment list --app storefront/web --env production` |
| Why did it fail? | `runtime operation list --deployment <deployment-id>` shows a code and a message for each instance |
| What does the application say? | `runtime console history <instance-id>` prints its latest output |
| Is the machine connected? | `runtime agent list` |
| Who changed something? | `runtime audit list`, or the page **Activity** in the dashboard |

Runtime assigns an ID to every request that it refuses, which the client prints and the dashboard shows. The same ID is
in the log of the server. An operator can therefore find out more about exactly this request, even where the answer is
deliberately brief.

The logs of the server and the agent are in their containers:

```sh
cd /opt/runtime
docker compose logs server --tail 100
docker compose logs agent --tail 100
```

Runtime never writes the value of a secret to them.

## Signing in and permissions

### The client cannot reach the server

`Could not reach the server`, with exit code 9, means that no connection was made. Check the address with
`runtime context list`. If the message mentions a certificate, your computer does not trust its issuer.
[Without a domain](/docs/runtime/getting-started/installation#without-a-domain) explains how to use a certificate of
your own.

### The dashboard loads, but every action is refused

The code `origin_rejected` means that the address in your browser is not the one in `RUNTIME_PUBLIC_URL`. The server
compares them to protect you from other websites that act in your name. Use the configured address, or correct the
setting including `https://` and the port, and restart the server.

### The client signs in, but every change is refused

The client reports `origin_rejected` if it reaches the server by another address than `RUNTIME_PUBLIC_URL`, such as
`RUNTIME_AGENT_URL`. Sign in again and name the public address too. The client keeps both in its context:

```cli
runtime login --server https://runtime.internal.example.com --public-url https://runtime.example.com --email ada@example.com
```

### Sign-in reports too many attempts

`rate_limited` protects accounts from guessing. Wait for the time that the message gives. If everybody is affected at
once, the server probably sees all visitors under the address of your proxy. Enter the address range of the proxy in
`RUNTIME_TRUSTED_PROXIES`, as described under [installation](/docs/runtime/getting-started/installation).

### A passkey cannot be added

Browsers allow passkeys only on a page with a host name and HTTPS. With an IP address or plain HTTP, Runtime answers
`passkeys_unavailable`.

### Something does not exist, although a colleague sees it

Runtime answers `not_found` both if something does not exist and if you may not see it. Otherwise it would reveal names
to people without access. Ask an administrator to compare your grants. `forbidden`, on the other hand, means that you
may see the resource, and names the permission you lack.

### A token stopped working

`unauthenticated` can have several causes that Runtime does not tell the caller. The token may have expired or been
revoked, it may be used from an address outside its `--network`, or the person who created it has left the workspace.
The audit log shows which of them applies.

## Machines

### A machine is offline

The applications on it continue to run. Only changes have to wait. Look at the log of the agent on the machine:

- **`connection refused` or a timeout.** The agent cannot reach the address in `RUNTIME_SERVER_URL`. It tries again by
  itself and needs no restart.
- **A certificate error.** The machine does not trust the issuer of the server's certificate, or its clock is wrong.
- **`protocol_unsupported`.** Agent and server have versions that do not understand each other. Update the older one.

If the log shows no errors, look for a firewall between the two. The agent only opens connections to the server, and
never the reverse.

### A new machine cannot be added

`enrolment_invalid` means that the token has expired, has been used, or was copied incompletely. Create another one, as
[Add a machine](/docs/runtime/getting-started/add-a-machine) describes. An agent that has already joined no longer
needs the token.

## Publishing

### The configuration cannot be published

The preview names each problem together with the file or variable that causes it. The most frequent ones are these:

| Code | What to do |
| --- | --- |
| `variable_undefined` | Define the variable at the application or above, or correct the spelling of `${…}` in the file |
| `invalid_workload` | Correct the field that the message names. The [configuration reference](/docs/runtime/reference/api) lists all fields |
| `workload_incomplete` | The provider of the application's target needs an image. Set `image` in the workload of the application, or of a group above it |
| `mandatory_override` | Somebody has fixed this value further up. Change it there, or remove your entry |
| `patch_without_base`, `patch_conflict` | The inherited file is missing or has changed. Look at the effective file and adapt the patch |
| `credentials_detected` | A file contains something that looks like a password. [Store it as a secret](/docs/runtime/configuration/secrets), or allow it if it is harmless |

### `conflict`

Somebody published a change to the same path after you had started your draft. Runtime does not merge the two by itself.
Read what has changed, start a new draft, and apply your change again.

### `approval_required`

A policy demands that others review the change. Submit the draft as a change request, as
[Approvals](/docs/runtime/security/approvals) explains.

### The change is published, but the application still behaves as before

Publishing does not change a running application. Deploy it, or let a [policy](/docs/runtime/loop) apply published
changes. `runtime release list --app storefront/web --env production` shows which revision the latest release contains.

## Deployments that do not start

| What you see | Cause and remedy |
| --- | --- |
| `target_missing` | Nobody has set where and how often the application should run. Use `runtime target set` with `--provider` and `--replicas` |
| `deployment_active` | Another deployment is still running. Wait for it or cancel it |
| `awaiting_approval` | A policy demands an approval for deployments. `runtime deployment approval` shows what is missing |
| The instance remains `pending` | No machine fits. `runtime capacity` gives the reason |

`runtime capacity` distinguishes these reasons:

| Reason | Remedy |
| --- | --- |
| Too little memory or processor | Lower what the workload [reserves](/docs/runtime/applications/limits), or add a machine. What counts is the reservation and not the actual use |
| The port is taken | Another instance has the same fixed port. Use an automatic one, or another machine |
| A label is missing | Correct the labels of the target or of the agent |
| The machine takes no new instances | `runtime agent update <agent> --uncordon` allows new instances again |
| The provider is missing or unavailable | The agent does not offer this provider, or Docker does not answer on the machine |

## Deployments that fail

If an instance had a working release before, Runtime restores it, and the application usually continues to run. You can
therefore look for the cause calmly.

### The application was not ready

This is the most frequent failure. The container started, but the check did not succeed in time. In this order:

1. Read the output of the application. It often ended with an error of its own, such as a missing variable or a database
   that it cannot reach.
2. Compare the port and path in `readiness` with what the application offers.
3. Check whether the program listens on `0.0.0.0`. If it listens on `127.0.0.1`, nothing outside of its container can
   reach it.
4. If it only needs longer, raise the time limit.

[Readiness](/docs/runtime/deployment/readiness) explains the check and its settings.

### Other codes

| Code | Cause and remedy |
| --- | --- |
| `preparation_failed` | Usually the image. The message shows whether it does not exist or whether its registry needs [access](/docs/runtime/deployment/providers/docker) |
| `port_conflict` | A program outside of Runtime uses the port. `ss -ltnp` on the machine shows which |
| `insufficient_space` | The disk is full. Nothing was changed. `docker system df` shows what old images occupy |
| `limit_exceeded` | The application has stored more than its workload allows. Delete files or raise the [limit](/docs/runtime/applications/limits) |
| `hook_refused` | The administrator of the machine has to permit the [hook](/docs/runtime/deployment/hooks) first |
| `change_hook_failed` | A [change hook](/docs/runtime/deployment/hooks#change-hooks) with `onFailure: rollback` failed, and the previous files are back. The events of the operation show its output |
| `path_obstructed` | The application has created a folder or link where the release has a file. Move it away |
| `outcome_unknown` | The connection or the agent failed at a critical moment. Check the state of the instance, and then deploy again |
| `restore_failed`, `instance_damaged` | Neither the new nor the old release works. [Recovery](/docs/runtime/deployment/rollback) describes the next steps |

## Running applications

### The application cannot be reached

[Networking](/docs/runtime/applications/networking#finding-a-connection-problem) goes through the possible causes, from
the program itself to the firewall.

### It restarts again and again

`runtime instance crashes` shows when it ended and with which exit code. Code 137 usually means that it used more memory
than it is allowed to. After several crashes in a short time, Runtime gives up and sets the instance to `failed`, until
somebody starts it or deploys again.

### A file that I edited is back to its old content

The file belongs to a release, and each deployment restores it. Change it in the configuration. Alternatively, let
[Live changes](/docs/runtime/loop) take over changes that are made in the running application.

### Data is missing after scaling

Every instance has files of its own, and a new one starts empty. The data of a removed instance is kept on its machine
for some time. `runtime data list` shows it, and [Storing data](/docs/runtime/applications/volumes) explains how to take
it over.

## Console and files

| Code | Cause and remedy |
| --- | --- |
| `agent_unreachable` | The machine is offline. Console and files need a connection |
| `instance_busy` | A deployment or another change is in progress. Try again shortly |
| `path_managed` | The file belongs to a release. Change it in the configuration |
| `file_changed` | Somebody else has saved the file since you opened it. Load it again, so that you do not overwrite their change |
| `path_protected` | A policy or a template protects the path from you |
| `secret_protected` | The file contains a secret, which you may not reveal |

## Assets and storage

| Code | Cause and remedy |
| --- | --- |
| `asset_storage_missing` | The server has no place for assets. Set a directory or [object storage](/docs/runtime/integrations/object-storage) |
| `storage_moved` | The settings name another location than before. Return to the old one, or [move the files](/docs/runtime/integrations/object-storage#moving-to-another-location) |
| `storage_unavailable` | The storage does not answer or refuses access. `runtime storage check` names the cause |
| `asset_too_large` | The file exceeds the limit of the installation, which the operator can change with `RUNTIME_ASSET_LIMIT_BYTES` |
| `release_expired` | The files of this old release have been deleted according to your retention rules. Create a new release |

## If you need help

Describe what you did and what you expected, and add:

- the output of `runtime version`,
- the error code and the request ID,
- for a failed deployment, the output of `runtime operation list --deployment <deployment-id>`.

Messages of an operation can contain text from the application or from Docker, so read them before you publish them.
Never send tokens, the master key, or the file `.env` to anybody.
