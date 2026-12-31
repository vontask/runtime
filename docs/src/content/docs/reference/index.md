---
title: Reference
description: Commands, API operations, schemas, compatibility, limits, and troubleshooting.
status: available
---

The reference describes what you can call and what it accepts. It is the place to look up a command or option, an API
operation and its request and response shapes, the fields of a configuration document, and the limits and error codes
that apply.

## Command-line and API reference

The [command-line reference](/docs/runtime/reference/cli) lists every command, its usage, its flags and their defaults,
and its subcommands. It is generated from the command definitions that the `runtime` program itself uses, so the
reference cannot describe a flag that the program does not accept.

The [API reference](/docs/runtime/reference/api) lists every operation of the HTTP API, grouped by tag, with its
parameters, request body, responses, and authorisation requirements. It is generated from `api/openapi.yaml`, the same
document that generates the server and client code.

Both are produced during each build of these pages and are never edited by hand. A missing explanation belongs in the
source definition, so that help output and the dashboard benefit from it too.

For example, reading the server version needs no credentials:

```api
GET /api/v1/version
```

A request that changes configuration uses the same conventions. For example, this command lists the workspaces you can
see as JSON:

```cli
runtime workspace list --output json
```

## What the reference contains

- **Commands and API operations**, generated as described above.
- **Configuration documents**, whose schemas come from the same definitions the server validates.
- **Permissions, events, metrics, limits, and error codes**, generated from their sources where a source exists.
- **Compatibility**, describing what Runtime promises between versions.
- **Troubleshooting**, organised by symptom.

Tables of permissions, events, metrics, limits, and error codes are being added as their sources are documented. The
compatibility rules are [planned](/docs/runtime/reference/compatibility).
