---
title: Drafts and review
description: How to collect several changes, check their effect, publish them together, and resolve a conflict with somebody else.
status: experimental
sidebar:
    order: 9
---

A draft collects changes until they belong together. Nothing in it affects an application, and publishing applies all of
it or nothing. `runtime apply` creates and publishes a draft in one step, which is convenient for a single change. Use a
draft if one change would be wrong without another, such as a new variable and the file that uses it.

## Collecting changes

```cli
runtime draft create "Move the queue"
```

```cli
runtime draft set file "Move the queue" shop config/queue.toml -f queue.toml
```

```cli
runtime draft set variable "Move the queue" shop queue.host --value queue.example.com
```

The other kinds are `patch`, `asset`, `exclusion`, and `workload`. `runtime draft delete` records the removal of a
published entry, and `runtime draft remove` takes a change out of the draft again. In the dashboard, **Save to draft**
collects your edits, and the bar at the bottom leads to the review.

## Reviewing the effect

A change to a group can reach applications that its author did not think of. Two commands show the effect, from the
overview to the detail:

```cli
runtime draft preview "Move the queue"
```

```cli
runtime draft diff "Move the queue" --app shop/worker --env production -o yaml
```

The preview lists every application and environment whose result would differ. The difference shows one of them, and with
`-o yaml` also the text before and after. Secrets appear only by name.

## Publishing

```cli
runtime draft publish "Move the queue" -m "Move the queue to its own host"
```

The message is what people see in the history, so say why the change was made. Runtime checks the result for every
affected application first. If something does not fit, such as a missing variable or a patch that no longer applies, it
publishes nothing and lists the problems.

Publishing deploys nothing. Each application receives the change with its next deployment.

A workspace can require approval. `runtime draft readiness` says whether the draft can be published or has to be approved
first.

## When somebody else was faster

If another person publishes a change to the same entry after you started your draft, yours is refused:

```text
Error: Something this draft depends on was published after the draft was started. The details list what changed.
```

`runtime draft preview` names the entry and the revision. Look at what was published, create a new draft, and add your
changes again. Changes to different entries do not conflict.

## Discarding a draft

```cli
runtime draft discard "Move the queue"
```

A discarded draft cannot be published any more. To take back something that is already published, publish the earlier
content again. [Revisions and releases](/docs/runtime/concepts/revisions-and-releases#going-back) explains how that
differs from a rollback.
