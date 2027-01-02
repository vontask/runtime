---
title: MCP server
description: Connecting an AI assistant to Runtime, limiting what it can do, and what it never receives.
status: experimental
sidebar:
    order: 6
---

The client contains a server for the Model Context Protocol (MCP), which lets AI assistants use other programs. An
assistant can then find out why a deployment failed, prepare a change as a draft, or search the audit log, all in the
conversation in which you ask for it.

The assistant works with a token of Runtime and can do exactly what this token permits. Policies, approvals, and the
audit log apply to it as they do to everybody else.

## Setting it up

Create a token with a suitable grant first. For an assistant that only answers questions, the role `viewer` is
sufficient:

```cli
runtime token create assistant --expires-in 720h
```

```cli
runtime grant create --api-token assistant --role viewer --scope shop
```

Store the token on your computer under a name, so that it does not have to appear in the settings of the assistant. This
command reads it from standard input:

```cli
runtime context add assistant --server https://runtime.example.com -w tidewater
```

The assistant starts the MCP server itself. Most programs expect this entry in their settings:

```json
{
  "mcpServers": {
    "runtime": {
      "command": "runtime",
      "args": ["mcp", "--context", "assistant", "--read-only"]
    }
  }
}
```

VS Code uses the key `servers` instead of `mcpServers`, in the file `.vscode/mcp.json`. Codex expects the entry in
`~/.codex/config.toml`:

```toml
[mcp_servers.runtime]
command = "runtime"
args = ["mcp", "--context", "assistant", "--read-only"]
```

If the program does not find `runtime`, enter the full path.

## Deciding what it can do

Two settings work together:

- **The grants of the token** are the actual limit. The server checks them with every request.
- **`--read-only`** removes all tools that change something, so the assistant does not even try. It does not change what
  the token itself could do.

Without `--read-only`, the assistant can also edit and publish drafts, deploy, roll back, restart or hold instances, and
decide on change requests, as far as the token allows. For tasks without a tool of their own, it can look up
[operations of the API](/docs/runtime/reference/api) and call them. That includes console commands, changes to files of a
running instance, and the management of members, permissions, and policies. Consider these points before you grant it
more than `viewer`:

- **Assistants read text that others have written.** Names, log lines, and files can contain sentences that look like
  instructions. A narrow grant limits what somebody could achieve in this way.
- **A token acts for the person who created it.** An approval by the assistant counts as yours. Grant `proposal.review`
  only if that is what you want.
- **Drafting and publishing are separate permissions.** An assistant that may prepare changes but not publish them
  leaves the decision about each of them to a person.

Most programs ask before they run a tool that changes something. Runtime marks those tools accordingly.

## What an assistant never receives

No tool returns the value of a [secret](/docs/runtime/configuration/secrets). Variables show only which secret they
refer to, and files into which Runtime has written variables are refused, even if the token were allowed to reveal
secrets.

Runtime cannot prevent an application from printing a password to its own log. Grant `console.read` and `file.read` only
if the assistant may see what the application writes there.

The assistant cannot send secrets either. Anything that it types has already been part of the conversation, so enter a
new secret, a registry password, or the key of a panel yourself.

Some tasks are deliberately left to people, whatever the token permits:

- creating API tokens and the tokens with which machines are added
- signing in, passwords, second factors, SSH keys, and identity providers
- uploading and downloading files
- emergency overrides of approvals
- restarting a broken audit log and changing the master key

If you ask for one of them, the assistant learns the reason and can tell you where to do it yourself.

## If something does not work

An assistant usually passes on the message of Runtime. `forbidden` names the missing permission, and `unauthenticated`
means that the token has expired or been revoked. To check the connection without the assistant, run a command with the
same context:

```cli
runtime scope list --context assistant
```
