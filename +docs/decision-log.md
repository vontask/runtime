# Decision Log

Consequential choices, why they were made, and questions that still need a decision.

## Annotated Contents

- [Settled decisions](#settled-decisions) - **Mandatory:** Choices that later work must respect or explicitly replace.
- [Open questions](#open-questions) - **Reference:** Matters that must not be treated as settled.

## Settled decisions

**One workspace-wide revision sequence.** A change can span shared and application scopes, so per-scope histories could
not publish it atomically. Publication is serialised per workspace, which is acceptable because resolution happens
outside the lock.

**One scope tree for inheritance and permissions.** Separate trees would let someone affect applications
they cannot see. The cost is that ownership and configuration hierarchy cannot differ.

**Exact secret versions in releases.** A release that read the latest secret would not be reproducible or safe to roll
back. Rotation therefore needs a new release.

**Substitution on the agent.** Rendering in the control plane would put secret values into content-addressed storage and
make release digests reveal when a secret changed.

**Explicit template flag.** Many applications use `${...}` themselves. Substituting in every file, as the
reference implementation does, would corrupt or reject them.

**Long polling with leases.** A held request gives prompt delivery through ordinary proxies. Correctness rests on the
database lease, so a dropped connection carries no state. A WebSocket would still need the same leases.

**OpenAPI first.** Server interfaces, the Go client, and dashboard types are generated from `api/openapi.yaml`. The
dashboard has no private API.

**PostgreSQL as the queue.** Claims use `FOR UPDATE SKIP LOCKED`. A broker would add a second source of truth for
operation state.

**Configuration bytes in PostgreSQL, large assets elsewhere.** Entries are limited to 1 MiB and stored by digest, which
keeps publication transactional. Larger content belongs in asset storage.

**No positional list patches.** An index silently changes meaning when a shared list gains an item.

**Approvals bind to reviewed outcomes.** Binding to a revision number would discard approvals after every unrelated
publication. Binding only to the draft would miss an ancestor change that alters what reviewers saw.

**Audit sealing after commit.** Extending a hash chain inside each change would serialise a workspace's operations
and invite deadlocks. The cost is a short unsealed interval. Writers queue their records instead of the sealer following
transaction IDs, because one long transaction would hold back every chain and a restored database restarts those IDs.

**Governance is opt-in and never restricted by edition.** An installation without policies behaves as if the feature did
not exist.

**A lease authorises beginning, not only reporting.** Letting a disconnected agent start a promotion once a slow
download ends would apply a deployment that may have been cancelled since. The cost is a repeated attempt after an
outage.

**Applications outlive their evidence.** A full audit journal stops governed work, not the application. Stopping
applications would turn a logging fault into an outage. Organisations that prefer the outage can choose quarantine or
shutdown explicitly.

**Native operations extend the existing model.** A separate subsystem for game servers would duplicate identity,
permissions, and state. Consoles, files, schedules, and backups therefore attach to instances and use the same
operations, grants, policies, and audit log. External panels stay supported as providers.

## Open questions

- How an outbound session channel for consoles and files is authorised, relayed between servers, and limited.
- Which per-instance values Runtime supplies, such as allocated ports, and how they stay outside the release digest.
- How moving an instance between agents is fenced while the old machine is unreachable.
- How an operator recovers the journal of a revoked or lost agent, and how that evidence is labelled.
- How a rendered tree records substitution positions so Loop can restore `${name}` without searching for secret values.
- How a file entry refers to content in asset storage. Migrating applications with managed binaries depends on this.
- Which thresholds suspend Loop publication after a large disappearance of managed files.
- How Loop chooses a publisher when several instances of one application edit the same file.
- Whether mandatory entries need a separate permission from ordinary shared entries.
- How a self-update is supervised so a failed agent update restores the previous binary.
- Which Git integration modes are supported first and how each maps commits to drafts.
