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

Two related capabilities are planned and do not work yet:
[external secret stores](/docs/runtime/configuration/external-secret-stores) and
[Git integration](/docs/runtime/configuration/git-integration).
