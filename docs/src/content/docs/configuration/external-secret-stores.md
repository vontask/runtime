---
title: External secret stores
description: Keeping secret values in a separate secret manager and letting Runtime read them when needed.
status: planned
sidebar:
    order: 90
---

Runtime already stores encrypted secrets with immutable versions, audited reveal, and rotation. Reading secret values
from an external secret manager is planned and does not work yet.

An external store would let an application keep using a secret that already lives in a dedicated secrets service, without
copying its value into Runtime. The planned behaviour is recorded under
[milestone 5](https://github.com/vontask/runtime/blob/main/ROADMAP.md#5-patches-variables-and-secrets) of the roadmap.
