# MCP Server

`runtime mcp` serves the Model Context Protocol over standard input and output, so an assistant can work with Runtime.
It lives in `internal/mcp` and is built on the official Go SDK, `github.com/modelcontextprotocol/go-sdk`.

## Annotated Contents

- [Boundary](#boundary) - **Mandatory:** What the server may use and do.
- [Tools](#tools) - **Reference:** The tool set.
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
- A new capability reaches MCP through the public API first. Add a tool only for a workflow, not for each endpoint.

## Tools

| Tool | Changes | Purpose |
| --- | --- | --- |
| `find` | No | List workspaces, scopes, applications, environments, instances, agents, secret names, drafts, revisions, releases, deployments, operations, proposals, assets, discovered files, searches, backups, backup policies, workflows, workflow runs, datastores, instance migrations, and bulk operations, or summarise application metrics |
| `inspect` | No | One resource, with an application's targets, an instance's application metrics, a draft's changes, a workflow's schedules, a datastore's outputs, a bulk operation's results, or what a waiting deployment needs |
| `read_configuration` | No | Effective files, variables, and workload with their origins, or one file's content |
| `preview_draft` | No | Changes, affected applications, violations, conflicts, readiness, and one application's diff |
| `preview_conversion` | No | What converting variables between plaintext and secrets affects, and the confirmation that exposing needs |
| `preview_bulk` | No | Resolve bulk operation targets and return the digest needed to start one |
| `inspect_proposal` | No | A proposal, its digests and requirements, changes, and decisions |
| `read_policies` | No | Policies, or those that apply at one place |
| `read_quotas` | No | Delegated quotas at visible scopes, optionally filtered by scope, principal, or resource |
| `preview_quotas` | No | Effective limits, current use, and remaining room at a scope for one principal |
| `follow` | No | Wait for a deployment, operation, backup, restore, or workflow run, with progress |
| `read_console` | No | Read or search an instance's recent console output |
| `list_files`, `read_file` | No | A folder, or a text file, in an instance's live directory |
| `inspect_group` | No | What a group contains and why, its members or instances, the groups that include something, and members that wait for access |
| `read_discovered_file` | No | The collected text of a file that no release owns, with references for recognised credentials |
| `read_live_changes` | No | Live changes that Loop recorded, one of them with its difference, or its credentials with the decisions that are open |
| `read_monitoring` | No | Combined health, current use, attention, and members of a workspace, group, or application, with server filters and paging |
| `read_usage` | No | One instance's current measurement and 24-hour history, with explicit range, bucket, and aggregation |
| `sample_usage` | No | A bounded live sample of one instance's measurement stream, resumable from the last event ID |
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
| `manage_backup` | Destructive | Create, restore, delete, protect or unprotect a backup, or accept a completed restore |
| `manage_bulk` | Destructive | Start, pause, resume, cancel, or retry a bulk operation |
| `manage_quotas` | Destructive | Create a delegated quota, change its limit, or remove it |
| `manage_workflow` | Destructive | Start a workflow run, or cancel or retry a run |

Each tool declares input and output schemas and read-only and destructive annotations. Annotations are hints for the
client. The server's permission checks are the control.

`decide_live_credential` names a credential by its key and the digest of the change. It neither takes nor returns a value
and cannot say whether a secret equals the live value. Rotating a secret and declaring that something is no credential
affect more than the file at hand, so a person does both elsewhere.

Not offered: sending console commands, changing live files, revealing or writing secret values, uploading or downloading
assets, ending a suspension of Loop, tokens, members, grants, creating, moving, or deleting groups, policy edits,
administrative proposals, cancelling proposals, emergency overrides, agent management, audit restarts and destinations,
master keys, storage profiles, and installation-wide audit history. Use the command line for those, or the dashboard
where it has them.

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
