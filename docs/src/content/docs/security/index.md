---
title: Security
description: Sign-in, permissions, approvals, the audit log, and the agents that carry out work.
status: experimental
---

Runtime controls who may change what, keeps a record of every attempt, and carries out work through agents that hold
only the authority for the task in front of them. This section explains how those controls fit together and how to
operate them day to day.

## Sign-in and permissions

The first administrator is created during setup. Password sign-in uses revocable sessions, and accounts can add a second
factor, recover a lost password or factor, and sign in through an OpenID Connect provider. API tokens carry scoped
grants, are shown once, can be limited to chosen network addresses, and can be revoked. Authentication and expensive
requests are rate limited.

Permissions come from roles granted at any scope, optionally limited to one environment. Custom roles give separate
control over mandatory configuration. Authorisation for shared configuration weighs the impact of a change, workspace
isolation is enforced by queries and by database constraints, and grants on a group reach what it includes. Every public
endpoint is tested from another workspace, from an out-of-scope member, and from a revoked principal.

## Approvals and governance

Policies are inherited, versioned, and may set mandatory floors. A change to governed configuration can be proposed
with its diff, impact, reasons, and ticket reference. Reviewer requirements and separation of duties decide who may
approve it, an approval becomes invalid when the proposal changes, and deployment can require separate approval. External
approvals arrive through the API, events, and webhooks, and there is an audited emergency override.

## The audit log

Audit records are append-only, carry an outcome, a correlation ID, and honest attribution, and are written for denied
and failed actions as well. A governed change is refused when its audit record cannot be written. Records are sealed in
a hash chain with signed checkpoints that can be verified, filtered, and exported, and an auditor role can read them
without the right to change anything.

## Agents

An agent enrols once with a single-use token and always connects out to the server. Operations are durable, authorised
for one agent, instance, attempt, and release digest, and replay is refused. Reissued operations are proven free of
duplicate destructive effects, credentials are protected with each platform's own facilities, and retired instance data
and rendered secrets are erased on a defined schedule.

## Planned capabilities

The roadmap lists several related capabilities that do not work yet: an overview of all people, tokens, roles, and
grants with effective permissions; inspection from both directions and bulk changes to grants; signed policy bundles
that agents retain with freshness limits; and enforcement after a disconnection through expired leases and withdrawn
approvals. The planned pages are [Effective permissions](/docs/runtime/security/effective-permissions) and
[Offline enforcement](/docs/runtime/security/offline-enforcement).

## Documents in this section

The pages that follow cover sign-in and second factors, roles and permissions, policies and approvals, the audit log
and its export, agent trust and credentials, and disconnected operation.
