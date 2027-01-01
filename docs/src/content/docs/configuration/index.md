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
