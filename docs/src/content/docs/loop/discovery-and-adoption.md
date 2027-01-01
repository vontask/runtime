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

Rules in a Loop policy name the files to list by pattern, for example `plugins/**/*.yml`, and the files to leave out.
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

Files are never adopted automatically yet.
