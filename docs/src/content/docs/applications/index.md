---
title: Applications
description: Running instances, their limits, networking, consoles, and files.
status: experimental
---

An application describes software. An instance is one running copy of it on a machine. This section is about the
instance: what it is allowed to use, how it is reached, and how you look inside it while it runs.

## What you can do today

- **Run and inspect instances.** Each instance has a desired state and an observed state. The dashboard, the CLI, and
  the API show both, along with the operations that are changing one into the other.
- **Limit what an instance uses.** For native instances, CPU, memory, disk, and process limits are enforced separately
  from the reservations that placement uses. Ports are allocated automatically and made available to the application,
  and persistent volumes can outlive a replacement instance.
- **Handle crashes.** A crash policy sets a restart limit, and each crash is recorded with recent output.
- **Use the console.** A live console streams output, accepts commands, and keeps a searchable history within its
  retention settings. Console and file access follow the caller's permissions and policies.
- **Browse and edit files.** The file manager shows which paths Runtime manages, allows edits, uploads, downloads,
  compression, and extraction, and records changes made directly on a running instance. Uploads and downloads resume
  after an interruption and are verified over the relay.

File changes made directly on a running instance can be tolerated or restored by a
[Loop policy](/docs/runtime/loop/policies), but cannot be returned to the published configuration yet. Native
instances still count disk use rather than enforcing exact filesystem quotas, and isolation suited to tenants who do not
trust each other is not complete.

## Planned capabilities

Private networking between instances, live and historical resource use, copying files between instances, changing file
modes, searching for files, SFTP access with Runtime identities, and personal SSH keys for file access are listed in the
roadmap and do not work yet. The planned pages in this section are
[Private networks](/docs/runtime/applications/private-networks) and
[SFTP and SSH keys](/docs/runtime/applications/sftp-and-ssh-keys).

## Documents in this section

The pages that follow cover workloads and templates in practice, resource limits, ports and networking, persistent
volumes and retained data, the console, and the file manager.
