---
title: Files and layers
description: How to add files to an application, share them through groups, choose who receives them, and protect or remove them.
status: available
sidebar:
    order: 1
---

A file belongs to a place: the workspace, a group, or an application. Everything beneath that place receives it, unless
a more specific place says otherwise. [Inheritance](/docs/runtime/concepts/inheritance) explains the order in which the
places apply. This page shows how to use it.

The commands assume a group `shop` with the applications `shop/web` and `shop/worker`. Every command that publishes also
works in a draft, as [Drafts and review](/docs/runtime/configuration/drafts-and-review) describes.

## Adding a file

In the dashboard, open an application or group, choose **Configuration**, then **Add** and **File**. With the client,
`runtime apply` adds one file and publishes it in the same step:

```cli
runtime apply shop config/service.toml -f service.toml -m "Add the shared settings"
```

```text
APPLICATION  ENVIRONMENT ID                        ADDED  CHANGED  REMOVED  VARIABLES  WORKLOAD
shop/web     01a2ce78-9f3a-74c2-b151-a9d386f834f7  1      0        0        0          false
shop/worker  01a2ce78-9f3a-74c2-b151-a9d386f834f7  1      0        0        0          false
```

The list names every application whose result changes. Add `--dry-run` to see it without publishing.

The path is relative to the directory that the workload names as `mount`. With `mount: /app`, the file above appears in
the container as `/app/config/service.toml`. A file can hold up to 1 MiB of text or binary content. Larger files are
[assets](/docs/runtime/configuration/assets). Two flags change how a file is delivered:

| Flag | Effect |
| --- | --- |
| `--template` | Replaces [variables](/docs/runtime/configuration/variables) such as `${greeting}` in the content |
| `--executable` | Allows the file to be run, as a script needs |

Paths with `..`, a leading slash, or a backslash are refused, and so are two paths that differ only in upper and lower
case. Such files could not be written in the same way on every machine.

## Limiting a file to an environment

`--env` makes an entry apply to one environment. The general entry remains, and the specific one replaces it where it
applies:

```cli
runtime apply shop config/service.toml -f service-staging.toml --env staging -m "Use the test database in staging"
```

If only a few values differ, a [patch](/docs/runtime/configuration/patches) for that environment is the better choice,
because later changes to the shared file still reach it.

## Choosing who receives a file

An entry of a group or the workspace reaches everything beneath it. `--include` limits it to the places that you name,
and `--exclude` leaves some out. You can use one or the other, and each covers everything beneath the places it names:

```cli
runtime apply shop config/queue.toml -f queue.toml --include shop/worker -m "Give the worker its queue settings"
```

An application that is left out behaves as if the entry did not exist, so it still receives whatever a more general
place provides at the same path. In the dashboard, this choice is called **Reaches**.

If a list of names keeps growing, a group of its own usually says the same more clearly.

## Protecting a file

`--mandatory` prevents every more specific place from replacing, patching, or excluding an entry:

```cli
runtime apply . config/audit.toml -f audit.toml --mandatory -m "Send audit events to the security team"
```

The full stop stands for the whole workspace. Whoever tries to change the file further down cannot publish the draft,
and receives the reason:

```text
mandatory_override: The mandatory entry at "." cannot be overridden.
```

This needs the permission `config.enforce`. The place that holds the entry can still vary it by environment.

## Removing an inherited file

An exclusion removes a file for one application or group and leaves it in place for the others:

```cli
runtime apply shop/web config/queue.toml --kind exclusion -m "The web service has no queue"
```

To remove a file from the place that holds it, and therefore for everybody, delete the entry in a draft:

```cli
runtime draft delete "Remove the queue settings" shop config/queue.toml
```

Deleting an entry is also how you undo an override: the inherited file applies again. Earlier revisions keep the
content in every case, so a file can be recovered, and a credential that was published by mistake
[has to be replaced](/docs/runtime/configuration/secrets#if-a-credential-was-published-as-plain-text).

## What happens on the machine

A deployment writes the files of the release and removes files that the previous release had and the new one does not.
Files that the application has created itself stay. If somebody changes a managed file on the machine, the next
deployment replaces it with the published content.
