# MCP Server

`runtime mcp` serves the Model Context Protocol over standard input and output, so an assistant can work with Runtime.
It lives in `internal/mcp` and is built on the official Go SDK, `github.com/modelcontextprotocol/go-sdk`.

## Annotated Contents

- [Boundary](#boundary) - **Mandatory:** What the server may use and do.
- [Tools](#tools) - **Reference:** The tool set.
- [Results and errors](#results-and-errors) - **Mandatory:** Bounds, untrusted text, secrets, and refusals.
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
| `find` | No | List workspaces, scopes, applications, environments, instances, agents, secret names, drafts, revisions, releases, deployments, operations, proposals, assets, discovered files, and searches, or summarise application metrics |
| `inspect` | No | One resource, with an application's targets, an instance's application metrics, a draft's changes, or what a waiting deployment needs |
| `read_configuration` | No | Effective files, variables, and workload with their origins, or one file's content |
| `preview_draft` | No | Changes, affected applications, violations, conflicts, readiness, and one application's diff |
| `preview_conversion` | No | What converting variables between plaintext and secrets affects, and the confirmation that exposing needs |
| `inspect_proposal` | No | A proposal, its digests and requirements, changes, and decisions |
| `read_policies` | No | Policies, or those that apply at one place |
| `follow` | No | Wait for a deployment or operation, with progress |
| `read_console` | No | Read or search an instance's recent console output |
| `list_files`, `read_file` | No | A folder, or a text file, in an instance's live directory |
| `inspect_group` | No | What a group contains and why, its members or instances, the groups that include something, and members that wait for access |
| `read_discovered_file` | No | The collected text of a file that no release owns, with references for recognised credentials |
| `read_live_changes` | No | Live changes that Loop recorded, one of them with its difference, or its credentials with the decisions that are open |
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
