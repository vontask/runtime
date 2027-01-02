---
title: Fleet monitoring
description: Combined health and use for a workspace or group, with comparison and alert policies.
status: planned
sidebar:
    order: 50
---

Runtime already exports Prometheus metrics for the Runtime server and agents, and reports CPU, memory, disk, and network
use per instance and machine where the provider can measure it. Monitoring for a workspace or group, which would combine
health and use, compare members, and apply alert policies, is planned and does not work yet. So are custom application
metrics and email notices for events a person chooses.

The planned behaviour is listed under
[milestone 12](https://github.com/vontask/runtime/blob/main/ROADMAP.md#12-telemetry-and-external-automation) of the
roadmap.
