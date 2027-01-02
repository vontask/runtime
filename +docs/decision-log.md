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

**A committed baseline finds breaking changes.** Comparing with a tag would need Git history that a shallow clone
lacks, and downloading the last contract would make the check depend on the network. The cost is a generated file of
some hundred kilobytes that has to be replaced after each release. A breaking change is acknowledged instead of forbidden, because
pre-release software has to be able to correct its interfaces, while nobody should break clients without noticing.

**A public Go SDK, and a command for TypeScript.** The generated TypeScript types take half a megabyte, which one command
produces from the contract that each server returns. A package would add nothing but a version that can disagree with the
server.

**PostgreSQL as the queue.** Claims use `FOR UPDATE SKIP LOCKED`. A broker would add a second source of truth for
operation state.

**Configuration bytes in PostgreSQL, large assets elsewhere.** Entries are limited to 1 MiB and stored by digest, which
keeps publication transactional. Larger content belongs in asset storage. An entry refers to an asset by ID and exact
version, so uploading a new version changes no application until someone publishes it.

**Uploads through the control plane by default, and straight to storage where it can be verified.** Receiving an upload
lets the server calculate its digest as the bytes arrive. The cost is the server's bandwidth, so clients can also send
parts straight to a store that has proved it refuses a part with a wrong digest. The addresses that such a client holds
accept only content whose digest was fixed beforehand. This replaces an earlier decision that clients never hold an
address that can write.

**A directly uploaded asset is verified by the server before it can be published.** None of the services examined offers
a SHA-256 digest of a whole multipart object, so the server reads the object back once. Leaving that check to the first
agent would save the bandwidth, but a release could then refer to content that does not exist as declared, which
RC-AST-01 rules out. Drafts may refer to the asset meanwhile, because they can still change. The costs are one download
for each direct upload, and a wait before a large asset can be published. Agents verify every download as before.

**An asset's digest reveals nothing.** Accepting an upload without its bytes when the workspace already holds them would
save transfers, but anyone who can upload could then test which files the workspace has.

**One subsystem for every large file, over HTTPS.** Separate implementations for assets, files, backups, and moves would
each need resumption, verification, limits, and cleanup. SFTP between Runtime's components would add a second protocol
with its own credentials, and would not verify content by itself. It remains an interface for people and their tools.

**SFTP is a gateway onto the existing file sessions.** The control plane terminates SSH with Runtime identities and
routes every operation through the same permission checks, managed-file rules, atomic upload path, and audit records as
the browser API. Agents still accept no connections. The gateway is disabled by default and holds no grants of its own.
A write is staged until the client closes the handle, so a dropped connection never leaves a partial file.

**Transfers do not use the session channel.** A stream has a credit of 256 KiB, so its speed falls as the round-trip
time grows, and it ends with the connection. A larger credit would let one file occupy the memory and connection that
consoles share. Transfers use requests of their own, which survive restarts because the receiver knows its parts.

**A relay instead of temporary copies on the server.** Storing a file on the server before passing it on would need disk
space for the largest file and write every byte twice. The relay connects both requests and holds one small buffer. The
cost is that sender and receiver must be connected at the same time, unless a storage profile stands between them.

**Agents recognise each other by certificates that the control plane names.** A signed token would be a credential that
can be stolen and used until it expires, and would need a signing key on every agent. A private certificate authority
would add its own renewal and revocation. Naming the peer's fingerprint in a claim uses the connection that is trusted
already, and ends when the claim is not renewed. Direct connections stay optional, because agents must work without
accepting any.

**Storage profiles are files on the server, not records in the database.** Credentials in the database would depend on
the master key and be lost with it, and an endpoint that changes them could point the server at any address. The cost is
that all servers need the same file. Storage that a customer provides for what Runtime stores itself needs another
solution and belongs to milestone 16.

**Import profiles of a workspace are records, and only readable.** The reasons above do not apply to them. Losing the
credentials with the master key loses no data, since the storage belongs to another system, and the rules for outbound
addresses apply to every connection. Keeping them in the operator's file would require the operator for each customer's
panel. The reference contains the ID because names change, and its prefix cannot occur in an operator's name.

**Credentials belong to a purpose, not to a profile.** One key for a shared bucket would let a fault in the cleanup of
temporary files delete backups. The cost is a few more lines for an operator who does not mind using one key.

**Behaviour of a store is tested, not derived from its vendor.** A list of vendors would be wrong after their next
release and would exclude services that nobody has tested. The self-test asks each profile what it can do.

**Versity Gateway and Garage for tests.** They are maintained and share no code. MinIO was the obvious second choice,
but its repository is archived. SeaweedFS would also be suitable, and can be added if a user reports a difference.

**A tree is compared by size, identity, and times, and hashed where that is not enough.** Hashing everything after the
application has stopped would lengthen every interruption by the time it takes to read all data. Every file is still
verified by its digest when it is copied. The remaining risk is a filesystem that reports a change wrongly, for which
`full` hashes everything again.

**The source of a move stays stopped when contact is lost.** Letting it start again by itself would shorten an outage,
but the control plane may already have given the instance to the other machine.

**Data at the source of a move is kept until somebody deletes it.** Neither accepting a move nor the passing of time
proves that an application's data is complete at its destination. The cost is disk space on the former machine, so the
data is listed with its size and its instance. A workspace that prefers automatic deletion sets a period, which counts
only from acceptance.

**Imported backups belong to the panel until somebody hands them over.** Copying them first would double the storage and
delay a migration. Applying Runtime's retention at once could delete the only backups of a system that is still in use.
The cost is that the panel can still delete them.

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

**Long file changes are jobs of their own, handed over through the session channel.** A proxy such as Cloudflare cuts a
silent request after about two minutes. An operation would survive that, but it has the instance to itself from
beginning to end, so a copy of many gigabytes would delay every deployment, and a transfer describes content that moves
between two ends. A file job reuses the admission, path rules, staging, evidence, and audit records of file sessions.
Only its record is new, on both sides. The server follows jobs with one question a second for each connected agent that
has any, and the agent needs its consent to put a result in place. Revoking access therefore ends a job as it ends a
session.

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

**Datastores are recorded without knowing their engine.** Support for a fixed list of engines, or a service that every
installation must run beside its databases, would tie Runtime to one infrastructure. The registry therefore stores an
endpoint and named outputs, which any service can supply. What differs between engines belongs to drivers, and an
installation without a suitable one enters credentials by hand. The cost is that Runtime cannot create or rotate
anything there.

**A database administrator's password stays with an agent.** A control plane that held it could change every database,
and the database would have to be reachable from it. An agent already makes only outgoing connections and accepts a
fixed set of operations.

**One kind of group, with one home for everything in it.** Groups that inherit configuration and separate sets for
operations would overlap, and every administrator would have to learn which one to use. One group whose parents all
supply configuration would need an order between parents that nobody could predict, and dynamic members would change
settings without a publication. A single home keeps resolution, publication, and permissions over configuration exact,
while inclusion lets a group hold anything. The cost is one rule to learn, which the interface repeats where it matters.

**Inclusion forms a graph, not a tree.** With one parent for each group, a group needed in two places would have to be
copied, and the copies would drift apart. The costs are a check for circles, and counts that do not add up from children
to parent, because each instance counts once.

**A move is a revision.** Moving a scope changes what applications receive. Without a revision, building a release from
an old one would give another result after a move, and nobody would have validated the new settings. The cost is that a
move needs permission to publish.

**Each grant on a group decides how it treats included members.** Approval for every new instance would make people
approve the same thing each time something is provisioned, until nobody reads the request. Automatic inheritance alone
would open existing instances to whoever can edit a label. Automatic grants therefore include every new instance, while
an edit that widens access to an existing one needs the right to grant it. Workflows include new members at once,
because a server missing from its nightly restart or backup is the more likely mistake.

**A capability is designed for the fleet first.** Adding bulk actions later leads to many requests from the browser,
partial results that nobody records, and overviews that disagree with details. The cost is more design before the first
version of each capability.

**Operational policies of several groups add up instead of competing.** In a graph no group is nearer to an instance
than another, so any order would be arbitrary and hard to explain. A setting with a single value therefore follows the
home.

**Rendered trees record the positions of substitutions, not their values.** Each record holds a reference's position in
the template, the position of its value in the rendered file, and whether it is secret. Loop compares the live file with
the rendered one and takes every unchanged part from the template. Searching for values would corrupt short ones and miss
transformed ones. A search still runs afterwards as a second barrier that can only withhold content.

**Loop suspends after five missing files that are also half of all.** An absolute limit alone stops large applications
for ordinary changes, and a share alone stops small ones. Both can be configured, and losses add up over an hour.

**Loop has no publisher among instances.** Instances that made the same change agree, and different content is a conflict
for a person. Choosing the first or lowest instance would silently discard the others' edits.

**Live application never overrules a deployment.** It acts only on configuration that is newer than the last deployment
request. Without this rule it would undo every rollback within seconds and repeat every failure.

**Loop writes for the edited environment unless policy says otherwise.** The machine shows only what that environment
received, so the change says nothing about the others.

**Frequent changes slow Loop down, and only oscillation suppresses a path.** The reference implementation once held back
whatever changed often. That punished people who were editing a file, so it later allowed only reviewed key paths. Loop
keeps that lesson, publishes the latest content less often, and suggests which keys to review.

**A conflict between live and published content has no automatic winner.** The reference implementation lets the live file
win. Runtime has several instances and reviewers for one source, so the losing side would often be another person's
reviewed change.

**Loop amends patches and never forks a file.** The reference implementation splits a shared file into complete `.dev` and
`.prod` copies when environments differ, after which shared changes no longer reach either. Loop records the changed keys
as operations in the ordinary patch of the edited place. It removes an operation when a live edit restores the inherited
value, but only for keys that the edit touched, since an unrelated repeated value may be deliberate.

**Loop adopts new files only in a named environment or instance.** Adoption is convenient where people work on the machine
and dangerous elsewhere, and a workspace-wide rule would not show the difference.

**Credentials are detected by one shared package, in favour of caution.** Loop, discovery, drafts, imports, and uploads
would otherwise disagree about what is secret. A false positive costs a review and can be corrected by policy. A missed
credential stays in an immutable revision.

**Connection settings are configuration, and database files are state.** Discovery first left out everything around
databases. That also excluded the settings that people most need to manage. The credential within them becomes a secret,
and the rest is adopted like any other file.

**Exposing a secret needs a confirmation that the server issued for that selection.** A flag in the request could become
a habit or a default in a script. A token bound to the entries, secret versions, and caller cannot.

**Change hooks belong to the workload and do nothing until they are enabled.** They are reviewed, inherited, and rolled
back with the configuration that they reload, and they reuse the limits of lifecycle hooks. `validate` stays a test, since
a reload that is skipped must not skip a check. A failed reload leaves the files in place, because most applications keep
running on what they had loaded, and returning files for one plugin would undo the changes of all others.

**A restore asks for permission again at the swap, and never afterwards.** Preparing an archive can take hours, so the
rights of its author may have ended. The agent asks within the lease, where a lost connection already means that nothing
may begin. Once data has been swapped, finishing or rolling back is safer than stopping for a withdrawn permission.

**Undoing a restore keeps the files of the current release.** The alternative was to refuse an undo after any deployment,
which would end most undo windows early. Procedures are the exception, because they may convert data in a way that files
alone do not show.

**A separate updater replaces each component.** A program that replaces itself cannot undo a version that does not start.
The updater is a small program of its own that outlives the component, starts either version, and decides from one
journal which of them is complete. The cost is a second program on each machine, which a person has to update.

**The control plane names a version and nothing else.** An address, image, or digest in the request would let whoever
controls the server run any program on every machine. The updater knows one repository and verifies each release itself,
so a compromised server can only choose a genuine, newer release. The cost is that each machine downloads its release
from that repository, or is given the files by its operator.

**Releases are verified by their GitHub attestation, not by a key of our own.** A signing key would have to be stored,
rotated, and distributed, while the attestation already names the repository, workflow, tag, and commit. Sigstore's
libraries verify it in Go. One attested manifest holds the digests of all artifacts, so there is one thing to verify. The
cost is the size of those libraries, and trust in Sigstore and GitHub.

**A failed migration returns to a copy of the database on the same server.** A dump would need PostgreSQL's tools beside
every server and minutes in which nothing else runs. Reversing migrations would promise a downgrade that nobody tests. A
new server therefore starts in a trial in which it writes nothing, and the copy is used only until the trial ends, so
returning to it loses no data. The costs are disk space for a second database and the right to create it.

**Agents follow the control plane.** Updating agents first would require every server to speak protocols that did not
exist when it was built. A server instead accepts a range of older protocols, and a release that would exclude an agent
is refused before anything is replaced.

**A Git mirror goes one way.** Reading commits back would create a second source of configuration, whose authors Runtime
could neither identify nor check. A mirror therefore only receives, and a recovery from it ends in an ordinary draft. The
cost is that people who prefer to edit in Git still have to use the API for it.

**One commit for each revision, built from the database.** A commit for each synchronisation would be cheaper after an
outage and would lose who changed what. Each commit holds the complete tree, so any one of them is enough for a
recovery. Names have no history in Runtime, so old commits that are written later show the names of today.

**A mirror never forces a push.** Overwriting would always bring the copy up to date, but could destroy the only record
of revisions that a restored database has lost. A person either continues on top of what is there or chooses an empty
branch. The cost is that the mirror stands still until somebody decides.

**Credentials that somebody allowed stay out of the mirror unless it says otherwise.** The decision to keep a value
readable was made for people with permissions in Runtime, and a repository has readers of its own. Withholding the whole
entry makes the gap visible, whereas a file with one value removed would look complete. The cost is that such an entry
cannot be recovered from the mirror.

**Git as a library in the server, not as a program.** The server image holds one static binary without a shell or a
package manager. The `git` program would add an SSH client and a TLS stack, each with its own security updates, would
take credentials from files or the environment, and would resolve and dial addresses outside Runtime's checks. `go-git`
is maintained, written in Go, and works over transports that Runtime supplies. It is slower with large histories, which
matters little here, because Runtime reads only the last commit of a branch and writes new ones from the database.

**Plugin backends are WebAssembly inside the server.** Native child processes would share the server's user, network,
environment and master key file and need a build for each platform, while containers need an engine the server does not
have. One `.wasm` runs on every platform with no authority beyond host calls, and the server remains one static binary
on a read-only root file system. The cost is an ABI boundary and explicit limits for memory, time, calls and storage.

**Dashboard parts run in sandboxed frames.** Grafana loads plugins into its own page. Runtime controls production
machines, so a part has an opaque origin, no session or cookie access, and reaches the dashboard only through validated
messages and one server endpoint. The cost is less styling freedom and a bridge that every part must use.

**Plugins act as their own principals, intersected with the person.** A plugin calling the API on somebody's behalf
could otherwise become a confused deputy. The effective permission is the intersection of the plugin's approved
permissions and the caller's own, and the audit record names both. Installation administration and secret-disclosing
permissions cannot be requested.

**Package archives live in PostgreSQL.** A writable directory would break the read-only root file system and be
invisible to other servers. Chunked archives in the database travel with a backup and a restored update, at the cost of
database space and read amplification for large archives.

**Backups of the control plane are encrypted for a key that the server does not have.** Encrypting them with the master key
would need no further key to keep, but a backup has to contain the master key, and whoever took over the server could
read every backup of the past. The cost is that an operator who loses the private recovery key loses all backups. Only
the environment of the server names recipients and destinations, since an administrator of the dashboard could otherwise
send the master key to themselves.

**A copy of the database without `pg_dump`.** The server image has no PostgreSQL programs, whose version would also have
to match the database server. Runtime owns every migration, so it can recreate the schema and only has to copy rows. The
cost is a format of its own, which nothing but `runtime-server` restores.

**Every asset is read back in each backup.** Trusting the size and name of an object would save the transfer, and would
find a damaged one only during a recovery. The cost is reading the whole set once for each backup.

## Open questions

- How an operator's declaration that a machine is lost is confirmed, and what happens if that machine returns.
- How an operator recovers the journal of a revoked or lost agent, and how that evidence is labelled.
- Whether commits from a Git repository can become drafts, and how each maps to an author and a change.
