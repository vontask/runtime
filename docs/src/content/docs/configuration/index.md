---
title: Configuration
description: How files, inheritance, patches, variables, secrets, assets, templates, and provenance describe an application.
status: experimental
---

Configuration is what you write down for an application: the files it needs, the settings inside them, the values that
differ between environments, and the templates that supply a starting point. Runtime keeps that description versioned,
combines it from the scopes that apply, and records where every resulting value came from.

You edit configuration in a **draft**. Publishing a draft creates an immutable **revision**, but only after Runtime has
shown which applications the change affects and has refused the publication if somebody else changed the same entry in
the meantime. Nothing reaches a running application until a release is built from a revision.

## What you can configure

- **Files** are stored with the application and copied into each instance of a release. Text and binary files are both
  supported.
- **Patches** describe a change to a structured file instead of replacing the whole file. Runtime supports JSON, YAML,
  TOML, and properties files, preserves comments and ordering as documented for each format, and can derive a patch from
  an edited document.
- **Selectors and exclusions** decide which files and values reach which applications. Mandatory entries cannot be
  excluded by a lower scope.
- **Variables** are layered values that a template, a workload setting, or a hook can refer to. Their values resolve in
  the same way as other configuration.
- **Secrets** are encrypted at rest, versioned immutably, and never returned by ordinary reads. Rotating a secret
  identifies the applications that use it and can create their releases.
- **Assets** are larger files such as plugins and archives. They are content-addressed, can live on the local filesystem
  or in S3-compatible storage, and are fetched by agents directly where possible.
- **Templates** describe a kind of application with typed variables and versioned definitions. Templates can be imported
  from Pterodactyl and Pelican Eggs, with a report of what could not be converted.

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

## Writing a patch

A patch is itself a document with a small schema. For example, changing one setting in a properties file is written as:

```runtime-config
operations:
  - op: set
    path: [max-players]
    value: "20"
```

## Documents in this section

The pages that follow cover files and their formats, inheritance and selectors, patches and every operation, variables,
secrets and rotation, assets and storage profiles, templates and Egg import, drafts and review, previews and
provenance, and worked examples for different kinds of software.

Two related capabilities are planned and do not work yet:
[external secret stores](/docs/runtime/configuration/external-secret-stores) and
[Git integration](/docs/runtime/configuration/git-integration).
