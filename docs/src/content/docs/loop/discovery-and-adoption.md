---
title: Discovery and adoption
description: Finding files on an instance that Runtime does not manage, and importing them after review.
status: experimental
sidebar:
    order: 40
---

An instance often holds files that no release contains, such as the configuration that a plugin created when it first
started. Discovery lists them, and you decide which of them become part of your configuration.

## Choosing where to search

Rules in a live change policy name the files to list by pattern, for example `plugins/**/*.yml`, and the files to leave out.
Rules of the workspace, its groups, the application, and the instance add up, and the last one that matches a file
decides. The agent searches when the policy or the release changes, once a day, and on request.

Each file is listed with its path, size, and kind. If a rule asks for content, text files of up to 64 KiB can be
previewed, with every detected credential hidden. Databases, logs, session data, and game worlds are listed without
their content.

## Importing files

Importing puts the chosen files into a draft for the application, a group, or the workspace. Runtime tells you how many
other applications would receive them. Nothing changes until you publish the draft, and the files on the machine are only
taken over by the next deployment.

- A file with a detected credential cannot be imported.
- For a binary, Runtime first asks the agent to upload it to asset storage. Import the file again once it is stored.
- A file that you dismiss stays dismissed on every instance of the application in that environment.

## Importing new files automatically

On a development server, people often install plugins and edit their configuration directly on the machine. A rule can
import such files without a person, so that the configuration keeps up with what was installed. The policy must be
limited to one environment or one instance, and you need the permission to publish configuration there.

In the dashboard, choose **Import automatically** for a rule of the live change policy. With the CLI, add `--discover-adopt`:

```cli
runtime policy create --kind loop --scope storefront/web --env development --mode proposal --discover 'extras/**' --discover-adopt
```

What happens to a new file depends on the mode of the policy. With `proposal`, it is added to a change request for
somebody to review. With `direct`, it is published in a revision. Under any other mode it is only listed. A binary is
uploaded to asset storage first.

Anyone who can write files on a matching instance can add them to the configuration of the application. Use a narrow
pattern, and prefer `proposal` wherever a mistake would reach people.

Runtime leaves a file for you to decide, and shows the reason in the list of files outside the configuration, when:

- it contains a credential, or is a database, a log, session data, or a game world
- its path was part of the configuration before and somebody removed it
- instances of the application have different content for it
- it seems to be another version of a file that the configuration holds under a different name
- one search found more than 50 new files on an instance, which usually means a new installation or a pattern that is too
  broad

The view **Held back** lists these files. Import one to take it over anyway, or dismiss it. Runtime never imports a
dismissed path automatically, on any instance of the application in that environment. If a reviewer rejects a proposed
file, the same content is not proposed again.
