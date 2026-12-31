---
title: Integrations
description: Continuous integration, webhooks, object storage, panels, and the MCP server.
status: experimental
---

Runtime is meant to be driven by other software as much as by people. Every public operation has a command-line
equivalent with structured output and stable exit codes, and the same operations are available through the HTTP API. The
model context protocol (MCP) server exposes them to compatible assistants under the caller's own Runtime permissions.

## What you can do today

- **Automate with the CLI and API.** The CLI supports table, JSON, YAML, and name output, non-interactive authentication,
  and a documented set of exit codes. The API is described by an OpenAPI document, and the dashboard uses the same
  operations.
- **Receive events with webhooks.** Webhooks are signed and carry an event identity. Delivery is retried, delivery
  history is recorded, and a webhook secret can be rotated.
- **Follow events as a stream.** A resumable event stream lets an integration reconnect without missing the events it has
  not seen.
- **Store assets in object storage.** S3-compatible storage can hold assets and transfers, with named storage profiles
  separated by purpose. The server can verify a storage profile before it is used.
- **Work with panels.** Pterodactyl 2.x and Pelican 1.x installations are supported providers, so Runtime can manage
  servers that already exist there. Importing a whole panel installation is still planned.
- **Send audit records onward.** Audit delivery can reach HTTPS endpoints, a file, or standard output for a log
  collector.

## Planned capabilities

Email notices for chosen events are planned and do not work yet. Audit delivery to object storage and SIEM-specific
formats is also planned. Generated client libraries for languages other than Go and a published API compatibility policy
belong to the reference section and are planned as well.

## Documents in this section

The pages that follow cover continuous integration, webhooks and events, storage profiles, panel providers, the MCP
server, and the [planned email notices](/docs/runtime/integrations/email-notices).
