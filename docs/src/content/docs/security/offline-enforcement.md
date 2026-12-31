---
title: Offline enforcement
description: Keeping signed policy bundles on agents and refusing new work after a disconnection.
status: planned
sidebar:
    order: 20
---

Applications keep running while the control plane is unavailable, and disconnected agents are reported distinctly.
Making agents retain signed policy bundles with freshness limits, so that expired leases and withdrawn approvals prevent
new work after a disconnection, is planned and does not work yet. So is optional escalation, quarantine, or shutdown
after prolonged noncompliance.

The planned behaviour is listed under
[milestone 8](https://github.com/vontask/runtime/blob/main/ROADMAP.md#8-change-governance-and-auditing) of the roadmap.
