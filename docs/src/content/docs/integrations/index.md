---
title: Integrations
description: How pipelines, monitoring, object storage, game panels, and AI assistants work together with Runtime.
status: experimental
---

The dashboard, the command line, and your own software all use the same HTTP API. A program with a token can therefore
do nearly everything that a person can do in the dashboard, and it is subject to the same permissions, policies, and
audit log. There is no separate interface for automation that could bypass an approval.

## Which page you need

| You want to | Read |
| --- | --- |
| Deploy from a pipeline after a build | [Continuous integration](/docs/runtime/integrations/continuous-integration) |
| Be told when something happens, for example that a deployment waits for approval | [Webhooks and events](/docs/runtime/integrations/webhooks) |
| Keep large files in S3-compatible storage | [Object storage](/docs/runtime/integrations/object-storage) |
| Take over files that DVC tracks in a Git repository | [Import from DVC](/docs/runtime/integrations/dvc) |
| Watch Runtime with Prometheus, or collect numbers from your applications | [Monitoring](/docs/runtime/integrations/monitoring) |
| Let an AI assistant work with Runtime | [MCP server](/docs/runtime/integrations/mcp) |

Some integrations are described with the subject they belong to:

- [Pterodactyl and Pelican](/docs/runtime/deployment/providers/panels) explains how Runtime deploys game servers through
  an existing panel.
- [Audit log](/docs/runtime/security/audit-log) covers sending records to Splunk, a SIEM, or storage that cannot be
  altered.
- [Identity providers](/docs/runtime/security/identity-providers) covers signing in with the accounts of your
  organisation.

## Giving a program access

Create a token for each system, with a role that contains only what the system does. If one of them is compromised, you
revoke a single token, and the audit log shows precisely what it was used for.
[Permissions](/docs/runtime/security/permissions#api-tokens) describes how to create and replace tokens.

[Email notices](/docs/runtime/integrations/email-notices) are planned and do not work yet.
