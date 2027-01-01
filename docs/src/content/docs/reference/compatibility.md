---
title: Compatibility
description: Which versions of the server, client, and agents work together, and how to write programs that survive an update.
status: experimental
sidebar:
    order: 30
---

Runtime is in development and has no stable release. The API can still change in ways that break existing programs. This
happens only when keeping the old form would cost more than adapting to the new one, and the release notes name each
such change with its reason.

## Versions that work together

The server, the agent, the client, and the Go library are built together and share one version. Ideally, update them
together. In between, you can expect the following:

| Combination | What works |
| --- | --- |
| An older client with a newer server | Everything, unless the release notes name a change that affects the command |
| A newer client with an older server | Commands that the server knows already. New ones fail |
| An agent with another version | Everything, as long as both use the same number of the agent protocol |

If the protocol of an agent does not fit, the server refuses it with `protocol_unsupported`. Its applications continue
to run, but cannot be changed until you have updated the older side.

## Writing a program that uses the API

Any version may add something: a new operation, a field in an answer, an event, or an error code. A program remains
compatible if it follows these rules:

- **Ignore fields that you do not know**, and do not send any that the server does not know. It refuses them, because it
  could not do what you intended.
- **Accept unknown values.** A deployment may one day have a state that does not exist today. Treat it neither as
  success nor as failure.
- **Do not replace missing values with zero.** A missing field means that there is no value, or that it is unknown.
- **Decide on `error.code`** and never on the message, whose wording can change. For an unknown code, use the HTTP
  status.
- **Follow `nextCursor`** until an answer has none. The size of a page can change.
- **Repeat only what is safe to repeat.** This applies to everything that only reads, and to requests with an
  `Idempotency-Key` if the key and content remain the same. In all other cases, read the current state first.

Every server supplies the description of its own API without a sign-in. Generate code from there and not from the newest
source, which may contain things that your server does not have yet:

```api
GET /api/v1/openapi.yaml
```

## Libraries

For Go, `github.com/vontask/runtime/sdk` takes care of signing in, error codes, pages, and the safe repetition of
requests. For TypeScript, generate the types from your server:

```sh
npx openapi-typescript https://runtime.example.com/api/v1/openapi.yaml --default-non-nullable=false -o runtime.ts
```

Any other generator for OpenAPI 3.0 can read the same document.

## Stored data

The server updates its database when it starts with a new version. There is no way back to the earlier version other
than restoring a backup, so [create one](/docs/runtime/getting-started/backup-and-upgrade) before every update.
