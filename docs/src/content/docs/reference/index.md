---
title: Reference
description: Commands, API operations, permissions, error codes, compatibility, and troubleshooting.
status: available
---

The reference is the place to look something up when you already know what you want to do. The other sections explain
how things work and why.

| Page | Content |
| --- | --- |
| [Troubleshooting](/docs/runtime/reference/troubleshooting) | The cause of a problem, found by its symptom |
| [Command-line client](/docs/runtime/reference/cli) | Every command with its options and defaults, and the exit codes |
| [API](/docs/runtime/reference/api) | Every operation of the HTTP API with its parameters, answers, and required permissions, and the fields of all documents |
| [Compatibility](/docs/runtime/reference/compatibility) | Which versions work together, and how to write programs that survive an update |
| [Permissions](/docs/runtime/reference/permissions) | Every permission, and which of the built-in roles include it |
| [Error codes](/docs/runtime/reference/error-codes) | Every code with which Runtime can refuse something |
| [Extension packages](/docs/runtime/reference/extension-packages) | The package archive, manifest, signing, scaffolding, and worked examples |
| [Extension SDKs](/docs/runtime/reference/extension-sdks) | Backend and dashboard SDKs, host calls, extension points, limits, and permissions |

The pages about commands, the API, permissions, and error codes are generated from the source of Runtime during each
build. They therefore always match the program.

## Conventions of the client

Every command has a structured output for scripts. The fields are those of the API:

```cli
runtime workspace list --output json
```

Applications and groups are named by their path, such as `storefront/web`, and environments by their short name.
Wherever a command expects `<deployment-id>` or a similar value, the corresponding `list` command shows it.

## Conventions of the API

All addresses begin with `/api/v1`. Send a token as `Authorization: Bearer <token>`. Only a few operations need none,
such as the one for the version of the server:

```api
GET /api/v1/version
```

An error always has the same form. `details` is present only if there is something to add:

```json
{
  "error": {
    "code": "forbidden",
    "message": "You need the operation.read permission here.",
    "requestId": "568355f2-19c0-484c-8030-43966fac0a50"
  }
}
```

Lists are divided into pages. If an answer contains `nextCursor`, pass its value as `cursor` to receive the next page.
