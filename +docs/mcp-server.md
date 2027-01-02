# MCP Server

`runtime mcp` serves the Model Context Protocol over standard input and output, so an assistant can work with Runtime.
It lives in `internal/mcp` and is built on the official Go SDK, `github.com/modelcontextprotocol/go-sdk`.

## Annotated Contents

- [Boundary](#boundary) - **Mandatory:** What the server may use and do.
- [Tools](#tools) - **Reference:** The tool set.
- [Generic calls](#generic-calls) - **Mandatory:** Operations without a tool of their own, and what is refused.
- [Results and errors](#results-and-errors) - **Mandatory:** Bounds, untrusted text, secrets, and refusals.
- [Monitoring and usage](#monitoring-and-usage) - **Mandatory:** Overview, history, bounded live sampling, and permissions.
- [Delegated quotas](#delegated-quotas) - **Mandatory:** Listing, previewing, and managing quota limits with permission and visibility rules.
- [Setup](#setup) - **Reference:** Connecting common clients.

## Boundary

The server is a client of the public API, exactly like the command line. It takes the server address, credential, and
default workspace from the same flags, environment variables, and context (`--context`, `RUNTIME_SERVER`,
`RUNTIME_TOKEN`, `--token-file`, `RUNTIME_WORKSPACE`). It has no database access, no extra privilege, and no endpoint of
its own.

- Permissions, policy, and auditing are the server's. A tool never works around a refusal.
- A token acts for the user who created it. An approval through MCP counts as that person's, so it does not count on
  their own change, whichever of their tokens made it.
- Grant a token only what the assistant should do. A token that may review can approve and reject other people's
  proposals and deployments.
- `--read-only` leaves every tool that changes anything unregistered. It does not replace a narrow grant, because the
  credential itself is unchanged.
- A new capability reaches MCP through the public API first. Add a dedicated tool for a workflow that assistants carry
  out often, or that needs names resolved, a preview, or an explanation of what follows. An endpoint alone is no reason
  for a tool, because `describe_api` and `call_api` already reach it. Where a dedicated tool replaces an operation, name
  it in `served` in `internal/mcp/explorer.go`, so that the generic tools refer to it.

## Tools

| Tool | Changes | Purpose |
| --- | --- | --- |
| `find` | No | List workspaces, scopes, applications, environments, instances, agents, secret names, drafts, revisions, releases, deployments, operations, proposals, assets, discovered files, searches, backups, backup policies, workflows, workflow runs, datastores, instance migrations, bulk operations, and sources for imports, or summarise application metrics |
| `inspect` | No | One resource, with an application's targets, an instance's application metrics, a draft's changes, a workflow's schedules, a datastore's outputs, a bulk operation's results, or what a waiting deployment needs |
| `read_configuration` | No | Effective files, variables, and workload with their origins, or one file's content |
| `preview_draft` | No | Changes, affected applications, violations, conflicts, readiness, and one application's diff |
| `preview_conversion` | No | What converting variables between plaintext and secrets affects, and the confirmation that exposing needs |
| `preview_bulk` | No | Resolve bulk operation targets and return the digest needed to start one. For a hold or release, also which listed instances it would skip |
| `inspect_proposal` | No | A proposal, its digests and requirements, changes, and decisions |
| `read_policies` | No | Policies, or those that apply at one place |
| `read_quotas` | No | Delegated quotas at visible scopes, optionally filtered by scope, principal, or resource |
| `preview_quotas` | No | Effective limits, current use, and remaining room at a scope for one principal |
| `follow` | No | Wait for a deployment, operation, backup, restore, or workflow run, with progress |
| `read_console` | No | Read or search an instance's recent console output |
| `list_files`, `read_file` | No | A folder, or a text file, in an instance's live directory |
| `search_files` | No | Files and folders of an instance by name, content, or kind, with regular expressions and limits. Files that may contain secrets are never searched for content, and the result names each limit that made it incomplete |
| `inspect_group` | No | What a group contains and why, its members or instances, the groups that include something, and members that wait for access |
| `read_discovered_file` | No | The collected text of a file that no release owns, with references for recognised credentials |
| `read_live_changes` | No | Live changes that Loop recorded, one of them with its difference, or its credentials with the decisions that are open |
| `read_monitoring` | No | Combined health, current use, attention, and members of a workspace, group, or application, with server filters and paging |
| `read_usage` | No | One instance's current measurement and 24-hour history, with explicit range, bucket, and aggregation |
| `sample_usage` | No | A bounded live sample of one instance's measurement stream, resumable from the last event ID |
| `read_recovery` | No | Whether Runtime itself is backed up, each destination with its last success, and past attempts. Needs the session of an administrator of the installation |
| `read_updates` | No | The installed and available version of Runtime, its updaters, and runs or agents. Needs the session of an administrator of the installation |
| `search_audit`, `verify_audit` | No | Audit history of a workspace, a group, or an instance, and the integrity of the workspace's log |
| `preview_group` | No | What a change to a group's members or rule would add, remove, and refuse |
| `create_draft` | Adds | Start a draft |
| `revert_revision` | Adds | Start a draft that returns to a revision or undoes one, with what was left out |
| `edit_draft` | Destructive | Set, delete, or remove a change, including a reference to an uploaded asset, or discard the draft |
| `publish_draft` | Destructive | Publish a draft, where no policy requires a proposal |
| `convert_variables` | Destructive | Convert variables between plaintext and secrets |
| `submit_proposal` | Adds | Submit a draft for review |
| `decide` | Destructive | Approve, reject, or comment on a proposal, or approve or reject a waiting deployment |
| `decide_live_changes` | Destructive | Publish, propose, restore, keep, or retry live changes |
| `decide_live_credential` | Destructive | Store a withheld credential as a secret, or refer to an existing secret instead |
| `publish_proposal` | Destructive | Publish an approved proposal |
| `deploy`, `rollback` | Destructive | Roll out a release, or return to an earlier one |
| `change_group` | Destructive | Include or remove members, or change the rule, at the version of the group that was previewed |
| `control` | Destructive | Start or cancel a deployment, start, stop, or restart one or several instances, or restart an application within its limits |
| `manage_backup` | Destructive | Create, restore, delete, protect or unprotect a backup, accept or undo a completed restore, or delete the data it replaced |
| `manage_bulk` | Destructive | Start, pause, resume, cancel, or retry a bulk operation that starts, stops, restarts, holds, or releases instances or runs their change hooks |
| `manage_quotas` | Destructive | Create a delegated quota, change its limit, or remove it |
| `manage_workflow` | Destructive | Start a workflow run, or cancel or retry a run |
| `describe_api` | No | Search the operations of the API, or describe one operation or schema |
| `call_api` | Destructive, or no with `--read-only` | Run one operation of the API that has no tool of its own |

Each tool declares input and output schemas and read-only and destructive annotations. Annotations are hints for the
client. The server's permission checks are the control.

`decide_live_credential` names a credential by its key and the digest of the change. It neither takes nor returns a value
and cannot say whether a secret equals the live value. Rotating a secret and declaring that something is no credential
affect more than the file at hand, so a person does both elsewhere.

`manage_bulk` demands the digest of a preview for every operation that it starts. `hold` also needs a reason and accepts
`expiresAt`, and `release` accepts a reason. `preview_bulk` for one of these two marks each listed instance as `skipped` when
it already has a hold of its own, or has none to release. A hold on a scope above an instance does not count, because a
bulk release leaves it in place.

Console commands, other changes to live files, members, grants, groups, policies, agents, holds on a scope, audit
destinations, storage profiles, and installation-wide history have no tool of their own and are reached through
`call_api`. That includes [file jobs](instance-sessions.md#file-jobs), which a client starts, follows, and cancels with
`startFileJob`, `getFileJob`, and `cancelFileJob`. Copying and compressing are refused there, because either can put a
secret where another tool could read it. Not offered at all: revealing, issuing, or writing secret values, tokens, sign-in and account security,
uploads and downloads, emergency overrides, audit restarts, and the change of the master key. Use the command line for
those, or the dashboard where it has them.

## Generic calls

`describe_api` and `call_api` read the contract that is built into the client and never fetch one. `internal/explorer`
owns the search, the description, the checks, and the request, and the commands `runtime api list`, `runtime api
describe`, and `runtime api call` share it.

- `call_api` takes an `operationId` with named parameters and a JSON body. It accepts no address, method, host, or
  header. `Idempotency-Key` is a parameter of the operations that document it. If it is left out, one is generated and
  returned as `idempotencyKey`.
- Names, types, formats, limits, required values, and unknown properties are checked before anything is sent. All
  problems are reported at once, without repeating a value. Path parameters are escaped, and one that is empty, `.`, or
  `..` is refused.
- `workspaceId` may be left out, in which case the default workspace applies. Other parameters take IDs, which `find`
  returns.
- A change is sent once. If its answer does not arrive, the call fails with `outcome_unknown` and says how to find out
  what happened. The command line repeats a failed `PUT` of its own commands, but not one of `runtime api call`.
- The server authorises and audits the request like any other, so `forbidden` and `approval_required` arrive unchanged.

### What is refused

`call_api` fails with `not_callable`, and `describe_api` gives the reason, for everything that the contract marks or
that follows from its content types. Never keep a list of such operations in the client. Mark them in
`api/openapi.yaml`:

| Extension | Place | Meaning |
| --- | --- | --- |
| `x-secret: true` | Property or schema | Holds a secret. An operation that returns it, or that cannot be called without sending it, is refused. Where it is optional in a request, only the property is refused |
| `x-secret: true` | Operation | Reveals or issues a secret, or can put one where another tool would read it |
| `x-secret: true` | Parameter | Can make a secret appear in the result, so the parameter is refused |
| `x-manual: sign-in` | Operation | Signs somebody in, or changes how somebody does |
| `x-manual: person` | Operation | Overrides a safeguard or accepts a loss, which needs a person's judgement |
| `x-manual: transfer` | Operation | Begins or ends moving a file whose content a JSON call cannot carry |
| `x-manual-values` | Enumeration | Values that only a person chooses, such as allowing a detected credential |
| `x-read-only: true` | Operation | Changes nothing although its method is not `GET`, as a preview does |

Streams, files, and every other content type than JSON are refused without a mark. An operation that returns or takes a
property with a name such as `token`, `secret`, or `password` must be marked, or the property listed as harmless with a
reason in `internal/explorer/explorer_test.go`. Until then, that test fails.

- **Secrets in requests are refused as well.** A value that an assistant sends has already been in its context and in
  the history of the client. That holds for a new secret value, the password of a registry, and the key of a panel.
- **Files that Runtime rendered stay closed.** `readFile`, and copying, moving, or compressing files, can bring their
  content to light for a credential with `secret.reveal`. They are refused for every file, because the contract cannot
  tell which one is rendered. `read_file` checks the file itself.
- **Installation-wide operations follow the caller's permission.** Only those marked above are refused, which are the
  identity providers, the change of the master key, and the restart of a broken audit log.
- **`--read-only`** keeps `call_api` and limits it to `GET` and operations marked `x-read-only`. Both modes declare
  matching annotations: read-only in the first case, destructive and with effects beyond the server in the second.

### Size of results

`call_api` asks for 25 items where the operation has pages and no `limit` was given. A result has at most 64 KiB, and
`truncated` says what is missing. From a page that is too large, whole items are removed at the end together with
`nextCursor`, and the remark names the `limit` with which the same page can be read without a gap. Elsewhere, long texts
and lists are cut with a marker at the place. A description expands nested schemas as far as 48 KiB allow. Below that it
names the schema, which `describe_api` shows when asked for `schema`.

## Results and errors

- Listings are paged: 25 items by default, at most 100, with `nextCursor`. A query filters on the client side and reads
  a bounded number of pages per call, so a page may be short and still carry a cursor.
- Strings longer than 8 KiB and lists longer than 200 items are cut and marked. File content is read in 32 KiB parts.
- Every call has a time limit, one minute by default (`--call-timeout`). `follow` adds its own wait, at most ten
  minutes. A client may cancel any call. Work the server already accepted continues, so check before repeating.
- Names, messages, comments, variable values, console output, and file content are written by users and applications.
  Each result says to treat them as data. That is a hint to the model and not a security boundary, which is why grants
  must be narrow.
- No tool returns a secret that Runtime manages. Variables show which secret they refer to, and `read_file` refuses a
  file that Runtime wrote variables into, even if the credential may reveal secrets.
- `convert_variables` refuses to expose a value without a confirmation from `preview_conversion`. The two are separate
  tools, so that a person sees the affected variables and applications and a client can ask before the second call.
  Neither returns a value. An exposed one is ordinary configuration afterwards, which `read_configuration` shows.
- When `edit_draft` is refused with `credentials_detected`, it can store the values as secrets with `extract`. It has no
  way to keep them readable, because that decision belongs to a person in the dashboard or the command line.
- An application can still print a secret or write one to a file of its own. Grant `console.read` and `file.read` to an
  assistant only if it may see what the application knows.
- A failed call returns `{"error": {"code", "message", "nextStep", "requestId"}}`. A publication that needs approval
  fails with `approval_required` and names the proposal route. A deployment that needs approval is created as
  `awaiting_approval` and says who has to act.

## Monitoring and usage

The monitoring tools are clients of the public overview, usage, and usage-stream endpoints. They use the caller's
credential for every request and never read the database or resolve members outside the server's permission checks.

- `read_monitoring` accepts a workspace, an optional group or application `scope`, and the same `application`,
  `environment`, `provider`, and `label` filters as the CLI. It pages members with `limit` and `cursor`; the default is
  25 and the maximum is 100. It returns the server's overview unchanged apart from the ordinary result bounds, so
  `attention`, `counts`, `usage`, `members`, `nextCursor`, and `incomplete` keep their meaning. An overview whose target
  also matches instances the credential cannot read has `incomplete: true`; those instances are not named, counted, or
  summed in the result.
- `read_usage` needs an instance ID from `find`. It returns `current` and `points` from the instance history endpoint,
  optionally with `from`, `to`, `bucket` (`5m`, `15m`, or `1h`), and `aggregate` (`last`, `avg`, or `max`). Times are
  RFC 3339; the server clamps them to the 24-hour retention window and refuses a range that starts after it ends.
  Points longer than the ordinary 200-item bound are cut and marked; choose a coarser bucket for a full day.
- `sample_usage` opens the instance usage stream for a bounded wait. MCP over standard input and output answers each
  call with one result and offers no server-pushed notifications, so this tool does not follow indefinitely. The wait
  defaults to 5 seconds and is capped at 30 seconds, the call limit also applies, and at most 50 events are returned. The
  result contains `events`, the latest complete `usage` measurement when one arrived, and `lastEventId`. Passing that
  value as `after` resumes without duplicates. For continuous live output use `runtime instance usage --follow`; a
  stream that ends because access or the credential was withdrawn returns a structured error carrying the server's
  end code instead of a result.
- Freshness and unknown values are passed through as the server reports them. A stale measurement keeps
  `fresh: false` and its time; a value that could not be measured stays absent and named in `unknown`. Neither is ever
  replaced with zero, and sums are never recalculated on the client.
- `read_monitoring` needs `instance.read` somewhere the target reaches. `read_usage` and `sample_usage` need
  `instance.read` on that instance, and the open stream repeats the check every five seconds. All three are read-only
  tools and remain available with `--read-only`; a refusal still follows the server's permission decision.

## Delegated quotas

The quota tools are clients of the public quota endpoints. They use the caller's credential and never read the
database or resolve members outside the server's permission checks. [administrative-holds.md](administrative-holds.md)
defines resources, units, inheritance, enforcement, and the safe fields of a refusal.

- `read_quotas` lists quota definitions newest first, optionally filtered by a scope path or ID, a principal kind and
  ID, or a resource. It pages with `limit` and `cursor`; the default is 25 and the maximum is 100. The server returns
  only quotas at scopes where the caller holds `policy.manage`, so hidden scopes are absent rather than blanked.
- `preview_quotas` previews a scope and principal, defaulting to the workspace root and caller. It returns every
  resource with the applicable limits the caller may manage, including each limit's source scope, source principal,
  limit, current use, and remaining room. Limits on scopes where the caller lacks `policy.manage` are absent from the
  preview while still enforcing the limit; neither those limits nor their usage are exposed.
- `manage_quotas` with action `set` creates a quota from a scope, resource, non-negative limit, and optional principal;
  `update` changes a limit by quota ID; `delete` removes a quota by quota ID. Removing a quota stops future enforcement
  and leaves existing resources in place. The server requires `policy.manage` at the quota's scope and records
  `quota.created`, `quota.updated`, and `quota.deleted` under the credential's actor.
- A principal requires both `principalKind` (`user` or `token`) and a UUID `principalId`, and must belong to the
  workspace; the server refuses an unknown principal. Resources, principal kinds, scope references, quota IDs, and
  limits are validated before the quota request is sent. Limits are non-negative integers, and zero refuses all new
  use of the resource.
- `read_quotas` and `preview_quotas` are read-only tools and remain available with `--read-only`; `manage_quotas` is
  a destructive management tool and is not registered with `--read-only`. Every refusal follows the server's
  permission decision.
- A change that an administration policy covers fails with `approval_required`, its requirements, and the next step.
  The tools do not submit administrative proposals. A person proposes the change in the dashboard or with
  `runtime proposal request`, after which `decide` and `publish_proposal` work as for any proposal.

## Setup

Store the credential once, so that client configuration files hold no token:

```sh
runtime context add assistant --server https://runtime.example.com -w studio < token.txt
```

Claude Code:

```sh
claude mcp add runtime -- runtime mcp --context assistant
```

Claude Desktop, Cursor, and other clients that take an `mcpServers` object:

```json
{"mcpServers": {"runtime": {"command": "runtime", "args": ["mcp", "--context", "assistant"]}}}
```

VS Code, in `.vscode/mcp.json`:

```json
{"servers": {"runtime": {"type": "stdio", "command": "runtime", "args": ["mcp", "--context", "assistant"]}}}
```

Codex, in `~/.codex/config.toml`:

```toml
[mcp_servers.runtime]
command = "runtime"
args = ["mcp", "--context", "assistant"]
```

Add `--read-only` to the arguments for an assistant that should only look. Use the full path to `runtime` if the client
does not search `PATH`. Plain HTTP is refused except to a loopback address, unless the context allows it.
