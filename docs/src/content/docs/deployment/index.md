---
title: Deployment
description: How a release reaches the machines, what happens when something goes wrong, and which providers can run an application.
status: experimental
---

A deployment puts a release on the machines of one environment, and is built so that a mistake costs as little as
possible. Each agent prepares and verifies the complete release while the application is still running. Runtime then
replaces a few instances at a time, and waits until each of them works before the next one follows. If an instance does
not become ready, the previous release returns.

A deployment uses only published configuration. If your draft still contains changes to the application, the dashboard
says how many before you deploy, and links to the draft.

[Deploy a web service](/docs/runtime/getting-started/first-deployment) leads through a first deployment step by step.
The pages here explain the parts of it that you will want to adjust.

| I want to | Page |
| --- | --- |
| Understand the order of a rollout, scale, restart, or cancel | [Rollouts](/docs/runtime/deployment/rollouts) |
| Tell Runtime when my application works, and how to stop it | [Readiness and shutdown](/docs/runtime/deployment/readiness) |
| Take an instance out of a load balancer first, or run a test | [Hooks](/docs/runtime/deployment/hooks) |
| Install software or change a database as part of a release | [Installation and upgrades](/docs/runtime/deployment/procedures) |
| Go back to an earlier release, or understand a failure | [Rollback and recovery](/docs/runtime/deployment/rollback) |

## Providers

A provider is the part of the agent that runs the application. You choose one for each application and environment.

| Provider | Choose it when |
| --- | --- |
| [Docker](/docs/runtime/deployment/providers/docker) | Runtime should run the application. This is the usual choice |
| [Files](/docs/runtime/deployment/providers/files) | Something else runs the application already, and Runtime should only maintain its files |
| [Pterodactyl and Pelican](/docs/runtime/deployment/providers/panels) | You keep an existing panel, and Runtime should manage servers in it |

Providers for [Docker Compose](/docs/runtime/deployment/docker-compose) and
[Kubernetes](/docs/runtime/deployment/kubernetes) are planned.

## Who may deploy

Deploying requires `deployment.create`, which the role `operator` has. Publishing configuration requires a different
permission, so the two can be in different hands. A policy can
[require an approval](/docs/runtime/security/approvals#getting-a-deployment-approved) as well.
