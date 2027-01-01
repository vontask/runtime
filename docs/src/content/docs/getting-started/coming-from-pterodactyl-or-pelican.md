---
title: Migrating from Pterodactyl or Pelican
description: Moving an existing Pterodactyl or Pelican installation and its data to Runtime.
status: planned
sidebar:
    order: 7
---

Runtime can already manage Docker and file-only applications, and it can work with existing Pterodactyl 2.x and Pelican
1.x installations as a provider. Migrating an installation itself, including nodes, templates, variables, backups,
permissions, and schedules, does not work yet.

The planned migration imports an installation a piece at a time, transfers files through Runtime's transfer subsystem,
and offers a dry run that lists every difference and everything with no equivalent. A controlled cutover would move one
instance at a time, with a tested way back to the panel.

One part works already: the files of a single server can be
[imported into an instance](/docs/runtime/fleet/importing-data) on the same machine, with a short interruption at the end.

There is no procedure for a whole installation yet. The planned scope is listed under
[Phase D of the native execution milestone](https://github.com/vontask/runtime/blob/main/ROADMAP.md#phase-d-migration-compatibility)
in the roadmap.
