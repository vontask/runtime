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
keeps publication transactional. Larger content belongs in asset storage. An entry refers to an asset by ID and exact
version, so uploading a new version changes no application until someone publishes it.

**Uploads through the control plane, downloads direct.** Many agents fetch each asset, but someone uploads it once.
Receiving uploads lets the server verify the digest as the bytes arrive and keeps addresses that can write away from
clients. The cost is the server's bandwidth for each upload.

**An asset's digest reveals nothing.** Accepting an upload without its bytes when the workspace already holds them would
save transfers, but anyone who can upload could then test which files the workspace has.

**No positional list patches.** An index silently changes meaning when a shared list gains an item.

**Approvals bind to reviewed outcomes.** Binding to a revision number would discard approvals after every unrelated
publication. Binding only to the draft would miss an ancestor change that alters what reviewers saw.

**Audit sealing after commit.** Extending a hash chain inside each change would serialise a workspace's operations
and invite deadlocks. The cost is a short unsealed interval. Writers queue their records instead of the sealer following
transaction IDs, because one long transaction would hold back every chain and a restored database restarts those IDs.

**A broken audit log continues in a new segment.** Repairing or signing damaged records again would make tampering
look authentic. Leaving the log unsealed forever would protect nothing that follows. A signed account of the break keeps
both the damage and the later records provable.

**The database names the active master key.** Choosing it in each server's configuration would let servers write with
different keys during a rollout, and an old server could keep writing with a key that was about to be removed.

**Rotating a secret creates releases and never deploys them.** Deploying by itself would bypass the policies and timing
that an environment has for every other change.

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

**One session channel for each agent, separate from operations.** Consoles over the claim loop would delay work, and one
connection for each session would multiply reconnection and limits. A single multiplexed WebSocket keeps both apart, so
losing it costs a console and never a deployment. Sessions therefore cannot carry anything that must be durable.

**Browsers read consoles as server-sent events.** A WebSocket would need a ticket in its URL or a protocol header for
clients with tokens, and its own reconnection. Output flows one way, so an ordinary response with the usual cookie or
header is enough, and `Last-Event-ID` continues it. The cost is a separate request for each command, which also gives
each command its own permission check and audit record.

**A live edit of a managed file cannot be approved.** An approval names a digest of reviewed content, and a live file
has no revision to bind it to. Where a policy asks for approval, the edit is refused and the change goes through a
draft.

**Placement generations fence machines.** An attempt number protects one operation, not an instance that has moved. A
generation in every operation, lease, report, and local record lets an old agent refuse by itself. While that agent is
unreachable only an operator may declare it lost, because no timeout proves that its application has stopped.

**The agent supplies per-instance values and ports.** Choosing ports on the server would need a view of everything else
on the machine. Because the release holds only references, its digest stays the same for all replicas. The cost is that
a preview cannot show the final value.

**An unknown outcome is reported, not repeated.** After a record is damaged, repeating would restore progress in most
cases and take a healthy application down in the rest. A person can tell them apart, and the agent cannot.

**Volumes are directories of the agent, not volumes of the engine.** Engine volumes would hide their size and location
behind the engine and disappear with a cleanup command that somebody runs on the machine. Directories can be measured,
listed after the instance is gone, and backed up like any other files. The cost is that the agent must create them with
permissions that suit every user a container may run as.

**Disk limits are counted, not enforced by the filesystem.** Quotas of ext4 and XFS stop a write at the limit, but need
a mount option that most machines lack, and would leave the others without a limit. Counting works everywhere and acts
up to a minute late.

**Registry access belongs to the workspace.** Credentials in each machine's own configuration would never cross the
network, but would have to be replaced on every machine and could not be restricted to a workspace. They travel with the
operation that needs them, as secrets of a release do.

**A template is pinned by configuration, not copied into it.** Copying its content into entries would hide the template
behind the first edit, and an upgrade could no longer tell a deliberate change from an old default. A pin keeps the
resolver as the only path to a release. The cost is that a template version can never be deleted.

**An installation starts empty and is promoted whole.** Installing over live files, as the panels do, needs no
additional space and keeps what a script leaves alone, but an interruption leaves a mixture that nobody can name. The
cost is space for a second copy, and scripts that expect to find earlier files.

**Taking over a volume exchanges two volumes.** Overwriting or refusing were the alternatives. An exchange never deletes
data, and the same request reverses it.

**The agent applies crash policies.** The engine can count restarts but neither forgets old ones nor explains them, and
it would start an application that an operation has just stopped on purpose. A crash policy therefore turns the engine's
own restarts off. The cost is that a crashed application waits for the agent if the agent is not running.

**The agent creates its own credential.** A credential issued by the server is lost with the response, and issuing
another for the same token would let a thief use it. A digest chosen before the request makes repetition safe.

**A network for each instance.** A shared network without communication between containers would need no extra address
ranges, but one setting would then separate every instance, and private networks between chosen instances would have no
place. The agent assigns the ranges, because Docker's address pools allow too few networks and need a change to each
machine's Docker configuration.

**Custom roles are sets of permissions, without exceptions.** A rule that denies would make the answer depend on the
order of grants, and somebody reading a list of grants could no longer tell what they allow.

**An email address never links accounts.** Accepting a verified one would trust every provider with every account. The
cost is one extra step for people who already have a password.

**A provider sign-in still asks for the second factor.** Runtime cannot check how a provider authenticated somebody, and
skipping the factor would let the weakest provider decide how well an account is protected.

**Password sign-in cannot be switched off.** An installation that accepted only provider sign-ins would be unreachable
during an outage of the provider. The cost is that a password remains something to protect.

## Open questions

- How an operator's declaration that a machine is lost is confirmed, and what happens if that machine returns.
- How an operator recovers the journal of a revoked or lost agent, and how that evidence is labelled.
- How a rendered tree records substitution positions so Loop can restore `${name}` without searching for secret values.
- Which thresholds suspend Loop publication after a large disappearance of managed files.
- How Loop chooses a publisher when several instances of one application edit the same file.
- How a self-update is supervised so a failed agent update restores the previous binary.
- Which Git integration modes are supported first and how each maps commits to drafts.
