---
title: Configuration
description: How files, patches, variables, secrets, assets, and templates describe an application, and where to read about each.
status: experimental
---

Configuration is everything that you write down about an application: the files it needs, the settings inside them, the
credentials it uses, and how it runs. Runtime keeps every version of it, combines what several places say, and can show
for each value where it came from.

You change configuration in a **draft**, which affects nothing. Publishing the draft creates a numbered **revision**,
and a running application receives the result only when you deploy it. If these terms are new to you, read
[Revisions and releases](/docs/runtime/concepts/revisions-and-releases) first.

## Choosing the right kind

Each kind of entry answers a different need. Most applications use three or four of them.

| You want to | Use |
| --- | --- |
| Deliver a file of up to 1 MiB, such as a configuration file or script | A [file](/docs/runtime/configuration/files-and-layers) |
| Deliver a plugin, an archive, or another large file | An [asset](/docs/runtime/configuration/assets) |
| Change a few values in a file that a group provides | A [patch](/docs/runtime/configuration/patches) |
| Keep an inherited file away from an application | An [exclusion](/docs/runtime/configuration/files-and-layers#removing-an-inherited-file) |
| Use one value in several files, or vary it by environment | A [variable](/docs/runtime/configuration/variables) |
| Store a password, a token, or a key | A [secret](/docs/runtime/configuration/secrets) with a variable that refers to it |
| Change values in a file that the application writes itself | The [settings](/docs/runtime/configuration/patches#files-that-the-application-owns) of the workload |
| Set up the same kind of application many times | A [template](/docs/runtime/configuration/templates) |

The **workload** is the remaining kind. It says which image runs, with which command, ports, and limits.

## Credentials in ordinary configuration

Published revisions never change, so a password that reaches one stays readable in the history. Runtime therefore looks
for credentials when you save a file, patch, variable, workload, or template, and asks what should happen to each one:

- **Store as a secret** encrypts the value and leaves a reference in its place. You need permission to create secrets
  there.
- **Keep readable** saves the value as ordinary configuration. By default only workspace administrators may decide this,
  and the decision is recorded in the audit log.

The dashboard asks when you save. On the command line the request fails with a list of what was found, and you repeat it
with `--credentials extract` or `--credentials allow`, or decide about one finding with `--credential <id>=extract`. An
assistant that is connected through MCP can store values as secrets, but cannot choose to keep them readable.

A value that is part of a longer text sometimes cannot be replaced by a reference. Remove it from the content, or keep it
readable. Runtime examines a draft again when you publish it, because the rules for its place may have changed since.

Uploaded assets are examined too. Since an asset is delivered exactly as you uploaded it, its credentials can only be
allowed. Until then the version cannot be published. `runtime asset findings` lists what was found, and
`runtime asset allow` allows it.

Detection recognises common names, formats, and addresses. It cannot find every credential, so content without findings
may still contain one.

## Reading order

1. [Files and layers](/docs/runtime/configuration/files-and-layers): adding files, sharing them, limiting who receives
   them, and protecting them.
2. [Patches](/docs/runtime/configuration/patches): changing single values, and noticing when the original has changed.
   The [patch reference](/docs/runtime/configuration/patch-reference) lists every operation and format.
3. [Variables](/docs/runtime/configuration/variables) and [secrets](/docs/runtime/configuration/secrets), including how
   to replace a credential.
4. [Assets](/docs/runtime/configuration/assets) for large files.
5. [Templates](/docs/runtime/configuration/templates), and
   [importing an Egg](/docs/runtime/configuration/importing-eggs) from Pterodactyl or Pelican.
6. [Drafts and review](/docs/runtime/configuration/drafts-and-review), and
   [finding out where a value comes from](/docs/runtime/configuration/previews-and-provenance).

## Complete examples

- [A scheduled job](/docs/runtime/configuration/examples/scheduled-job) that removes old files every night
- [A game server](/docs/runtime/configuration/examples/game-server) with a world that survives deployments

[Git mirroring](/docs/runtime/configuration/git-integration) keeps a copy of published configuration in a private
repository, from which a workspace can be rebuilt.

One related capability is planned and does not work yet:
[external secret stores](/docs/runtime/configuration/external-secret-stores).
