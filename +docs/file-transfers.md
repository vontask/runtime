# File Transfers

One subsystem moves every large file: assets, uploads and downloads of live files, copies between instances, the data of
an instance that changes machines, backups, and data imported from a panel or from DVC. This guide defines the record of
a transfer, how its bytes travel and are verified, and where files are stored. The
[roadmap](../ROADMAP.md#large-file-transfers) records which parts exist.

HTTPS is the only protocol between Runtime's own components. Agents use the connections and credentials that
`agent-protocol.md` defines, and none of them has to accept a connection. Every feature works on several machines
without object storage, which only takes load off the control plane.

## Annotated Contents

- [The record](#the-record) - **Mandatory:** States, claims, and what a restart leaves behind.
- [Parts](#parts) - **Mandatory:** Sizes, order, pipelining, and backpressure.
- [Integrity](#integrity) - **Mandatory:** What each digest proves, and how hashing resumes.
- [Routes](#routes) - **Mandatory:** The relay, storage, and direct connections between agents.
- [Files of an instance](#files-of-an-instance) - **Mandatory:** Staging, placement, and files that change while read.
- [Directory trees](#directory-trees) - **Mandatory:** Repeated passes, the final pass, and its verification.
- [Browser transfers](#browser-transfers) - **Mandatory:** Uploads through the server or straight to storage.
- [Storage profiles](#storage-profiles) - **Mandatory:** Configuration, separation by purpose, and existing settings.
- [Import profiles](#import-profiles) - **Mandatory:** Access of workspaces, references, and refused addresses.
- [Store compatibility](#store-compatibility) - **Reference:** What S3-compatible services were found to support.
- [Backups](#backups) - **Mandatory:** What backups require of transfers, and backups imported from a panel.
- [DVC imports](#dvc-imports) - **Mandatory:** Finding, verifying, and storing tracked files.
- [Proxies](#proxies) - **Mandatory:** Request limits, idle timeouts, and the agent address.
- [Limits](#limits) - **Mandatory:** Settings, priorities, and fairness.
- [Cleanup](#cleanup) - **Mandatory:** What is deleted, when, and on what evidence.
- [Access and auditing](#access-and-auditing) - **Mandatory:** Permissions, revocation, and records.
- [Losing contact](#losing-contact) - **Mandatory:** What each participant may do alone.
- [Interfaces](#interfaces) - **Mandatory:** The public API, the agent's requests, and errors.

## The record

A transfer moves one file or one directory tree from a source to a destination. Its record in PostgreSQL holds the
purpose, both ends, the route, the size, the part size, the expected and the calculated SHA-256 digest, the author, the
progress, the expiry, and the reason for its last failure. An end is a client, an agent with an instance and a path, or
an object in a storage profile.

A transfer is not an operation. It takes no lease on an instance, and several can run beside a deployment. An operation
that needs data, such as a restore, waits for its transfer to finish first, or reports the transfer's progress as its
own.

| State | Meaning |
| --- | --- |
| `waiting` | Nothing is moving. `reason` says why: `participant_away`, `no_slot`, `insufficient_space`, or `retrying` |
| `running` | Parts are moving |
| `paused` | A person paused it. Received parts are kept |
| `verifying` | Every byte has arrived, and the whole digest or tree is being checked |
| `placing` | The destination is putting the result in place |
| `succeeded`, `failed`, `cancelled`, `expired` | Final. `failed` has a code, and nothing was placed |

A transfer can go back from `running` to `waiting` as often as necessary, and from `verifying` to `running` when a part
has to be sent again. It leaves `placing` only as `succeeded` or `failed`, because a placement either finishes or is
undone. Cancelling it at that moment fails with `transfer_placing`.

**Claims.** Each agent that takes part claims its end and renews the claim, as it does with the lease of an operation. A
claim has an attempt number, and requests from an earlier attempt are refused with `transfer_lost`. A server that
handles a client's part or a completion holds a claim that lapses. An agent that has just started says so with its first
request for a claim, which ends the claims it held before, so it does not wait for them to lapse. No part of a transfer
depends on the memory of one process.

**Verification of an object.** Once an object that clients sent straight to storage is complete, it is a declared
version, and drafts can already refer to it. Cancelling, pausing, or sending to such a transfer fails with
`transfer_verifying`, and it no longer expires.

**Restarts.** The receiving end decides which parts exist. An agent keeps a journal of them beside its other records,
and reports a summary with each renewal. For a destination in storage, the database holds the number and entity tag of
every part that passed through a server, and the store is asked about those that did not. After a client, a server, or
an agent restarts, it asks the receiver what is missing and sends only that. Completing or placing twice returns the
first result.

**Downloads for a deployment** have no record of their own. An agent fetches the assets of a release as part of the
operation, which reports their progress. They use the same parts, verification, and limits.

## Parts

The server chooses one part size for the whole transfer: 16 MiB or the size that the operator prefers, or as many MiB
more as it takes to stay within 9,000 parts. A [proxy's request limit](#proxies) caps it. Every part except the last has exactly that size. Some stores require equal parts, and all of them allow at most
10,000. The largest file is therefore limited by the operator's settings and the store, never by the protocol.

A part is identified by its offset. Its request carries the digest of the part as `Content-Digest: sha-256=:…:`, and the
receiver refuses the part with `part_mismatch` if the content differs. Sending a part that has been received succeeds
without storing it again.

**Pipelining.** Four parts are in flight at once unless the operator chooses otherwise, so a new part starts without
waiting for the answer to the previous one. Bulk data uses connections of its own. A single HTTP/2 connection shares one
flow-control window among its requests, which would bring back the dependence on round-trip time that parts avoid.
Between agents, parts travel independently of each other. On the way into storage a server reads them one after the
other, because it calculates the digest of the whole file in order, so there pipelining saves the wait between parts but
does not add up the throughput of several connections.

**Backpressure.** A sender reads from its source only as fast as the receiver takes the data. Nobody holds a whole file
in memory, and a server holds at most one buffer of 256 KiB for each part it passes on. When its slots are taken, a
server answers `429` with `Retry-After`. A part that has waited a minute for its turn without any progress before it
gets the same answer. A connection that carries nothing for a minute is closed. No limit applies to the duration of a
part, because a slow line is not an error.

**Retries.** A failed part is sent again up to five times, with increasing random delays. After that the transfer waits
and tries again until it expires. An error that repetition cannot solve, such as `forbidden` or `source_changed`, ends
it.

## Integrity

Every file has a SHA-256 digest that the destination calculates from the bytes it received. A result is placed or
published only when that digest equals the one declared by the source. The digests of parts serve another purpose: they
find damage early and tell the receiver which part to request again. They cannot be combined into the digest of the
whole file.

**Resuming a calculation.** The receiver hashes the file in order, even when parts arrive out of order. Agents read what
they wrote back from the disk. A server cannot read a part back from storage cheaply, so it leaves the body of a part
unread until the parts before it have been hashed. After each part the receiver saves the state of the calculation with
its offset, and only after the hashed bytes have been flushed. A restart continues from there.

The saved state names its format. Without a state that it recognises, a receiver cannot continue. An agent requests the
parts of the file again, and a server starts the upload to storage again from the first part. The digest is therefore
never completed from anything but bytes that the receiver has read itself.

**Trust.** A digest is as good as whoever calculated it:

| Calculated by | Proves |
| --- | --- |
| The server, from bytes that passed through it | The whole content. The object is `confirmed` |
| An agent, for a file it reads or an archive it writes | The content that left the machine. The destination checks it again |
| The store, for each part of a direct upload | That each part is what the client declared, but not the digest of the whole |

An object uploaded directly to storage is `declared` until the server has read all of it. The rules under
[browser transfers](#browser-transfers) keep a false declaration out of every release.

## Routes

The server chooses the first route that is possible, and the transfer moves to the next one if it stops working. Parts
already received stay valid, because all routes use the same offsets.

1. **Direct,** when one agent can reach the other.
2. **Storage,** when the `transfers` purpose has an S3-compatible profile.
3. **Relay** through the control plane, which is always possible.

An operator can exclude either of the first two with `RUNTIME_TRANSFER_ROUTES`, a list of the permitted routes separated
by commas. `relay` alone excludes both. The value `direct` is accepted, but direct connections are not available yet.
The result is the same on every route, and the record names the one in use.

### Relay

The receiver requests a part from the server, and the server asks the sender for it. The sender's request is answered by
reading its body and writing the same bytes to the waiting receiver. The server checks the part's digest on the way and
breaks off the receiver's response if it is wrong. Neither the part nor the file is written to the server's disk.

A client that sends a file to an instance is the sender in the same exchange, and an agent the receiver. The agent
learns which parts are wanted from a request that the server holds open for that purpose. Transfer data never passes
through the session channel, whose streams have a credit of 256 KiB and end with the connection.

With several servers, both requests can arrive at different ones. The waiting receiver is recorded with its server, and
the other server forwards the body there, with the address and proof that `instance-sessions.md` defines. If a server
has no `RUNTIME_REPLICA_URL`, it answers `relay_elsewhere` and the sender tries again, which reaches the right server
sooner or later behind most load balancers but is not dependable.

### Storage

The sender receives an address that writes one part, and the receiver one that reads the finished object. An address
works for 15 minutes and is a credential, under the rules in `asset-storage.md`. Agents ask for new ones as needed. The
two agents do not have to be online at the same time. The object is deleted as soon as the receiver has finished.

A profile on a local filesystem is not a route between agents, because the relay does the same without using the disk.

### Direct connections

An agent accepts connections only if its administrator sets `RUNTIME_TRANSFER_LISTEN` and, if it differs,
`RUNTIME_TRANSFER_ADDRESS` for others to use. An agent without them can still take part, because it is enough if either
of the two listens. Whichever can reach the other connects, and reads or writes parts depending on which end it is.

**Protected paths.** A transfer of a file or folder is refused with `path_protected` if a rule that binds its author
covers a path it would read or replace, as `instance-sessions.md#protected-paths` defines. The rules are checked again
whenever the author is authorised again, and a transfer that began under other rules ends. Backups, relocation, clones,
and other system transfers are Runtime's own work and not limited by protected paths.

**Identity.** Each agent creates a key and a self-signed certificate for transfers in its protected data directory and
reports the certificate's SHA-256 fingerprint through its authenticated connection. Both agents present a certificate,
and each accepts only the fingerprint that the control plane has named for this transfer. Nothing is sent before that
check. No credential crosses the connection, and neither agent can use what it learns anywhere else.

**Authority.** The claim that the server gives to each end names the transfer, both agents, the instances with their
placement generations, the direction, the paths, the peer's fingerprint and address, and an expiry of 30 seconds on a
monotonic clock. Renewing the claim extends it. Each agent serves exactly what its own claim allows, whatever the peer
requests. When a transfer is cancelled, an agent is revoked, or a permission is lost, the server refuses the next
renewal. Both agents close the connection when their claim expires, so access ends within 30 seconds even if one of them
cannot be reached.

**Choice.** Before the first use of an address, the agent tries to connect to it for up to 5 seconds. A failure puts the
transfer on another route without failing it, and the address is tried again after 10 minutes. An address is used only
between agents of the same workspace. The agent refuses loopback and link-local addresses.

### From an agent to storage

A live file that the server wants [as an asset](asset-storage.md#live-files) is relayed into storage. The server names
the next parts that storage needs, checks the digest of each, and writes them in order while it calculates the digest of the
whole file. Once it has the last part, it finishes the object by itself, so the agent need not stay online for that. If
storage cannot finish the object, the server tries again every 30 seconds without holding up other transfers.

## Files of an instance

Apply the same inherited path and release checks as live file sessions at admission and when rechecking authority.
Check both ends of a copy and the whole selected subtree of an archive. A transfer ID or an open SFTP handle must
never preserve access after revocation. Every agent opening a path must enforce the restrictions it receives.

**Staging.** A file for an instance is received under a temporary name in the folder it is meant for, so that placing it
is a rename on one filesystem. The agent journals the name before it creates the file. It keeps the file through a
restart until the transfer ends, and hides it from listings. Free space is reserved for the whole file beforehand, with
the headroom that file sessions use, or the transfer waits with `insufficient_space`.

**Placement.** The last step is the one that `instance-sessions.md` defines for every file change. It takes the
instance's lock for that step only, checks ownership, policies, `expected`, and the placement generation again, and
renames the file. If the instance stays busy, the transfer waits and keeps what it received.

**Reading.** An application can change a file while it is being read. The agent notes the file's identity, size, and
times of change when the transfer begins and compares them after every part. If they differ, the transfer fails with
`source_changed`. For a file that is always changing, such as a log, the caller can set `snapshot`. The agent then
copies the file to its own directory first and sends the copy. The copy survives a restart of the agent and still counts
as rendered if the original did.

**Early refusals.** A path that can lead nowhere fails with `path_invalid` when the transfer begins. Before the first
part of an upload is stored, the agent checks the path, whether a release owns the file, the free space, and whether a
file that must not be replaced exists. All of this is checked again when the file is put in place.

**Between instances.** A copy needs permission to read at the source and to write at the destination. It never contains
a rendered file, because its variables belong to the source. Within one machine the agent copies the file itself.

**Archives.** Packing and unpacking on the machine follow `instance-sessions.md`, with the limits set by the operator. A
folder can be downloaded as an archive that is written while it is sent. The agent ends the compressed stream at regular
points and starts a new section, which `gzip` readers accept as one file. It keeps on disk only the sections that have
not been acknowledged and journals where each one began, so a restart continues at the last section.

- The size and digest are unknown until the end. Until then the transfer has no `size`, and the size of its parts
  follows from the most that the archive may hold.
- The agent packs only a little ahead of the client, so a slow client does not fill the disk of the machine.
- Links, special files, and rendered files that the author may not read are left out. If a single file is all there is
  to pack, the transfer fails instead.
- A file that grows while it is packed is included with the size it had when its turn came. If it becomes shorter, or
  a restart finds that the part already packed has changed, the transfer fails with `source_changed`. Stop the
  application for an archive whose files belong to one moment.
- Beside the sections the agent keeps a list with the path, size, mode, owner, time of change, and SHA-256 digest of every
  file. Backups send the same list with their archive.

## Directory trees

A tree is moved in passes, first while the application runs and then once more after it has stopped. In the present
implementation each pass is one verified stream carried by the transfer core; a future per-file survey exchange can
replace the manifest inside the same job without changing the record or the final verification.

1. **Manifest and content in one stream.** The source walks the tree and writes a manifest with every entry's path,
   kind, size, mode, owner, modification time, and SHA-256 digest for files, and link target for symbolic links. The manifest
   carries a list digest and the whole stream is one transfer with parts, offsets, retries, relay, and verification.
   The content follows in path order and the destination accepts each file only after calculating the same digest and
   flushing it.
2. **Reuse between passes.** In a later pass the source compares each file's path, kind, size, and digest with the
   previous verified manifest and marks equal entries `reuse`, leaving their content out of the stream while still
   listing them in the full final manifest. Changed, new, and missing files carry their content. The list digest does
   not include the transport reuse flag.
3. **Safe application.** A full pass is unpacked into an empty staging tree. An incremental pass applies to the
   verified staging tree from the earlier pass: entries absent from the new manifest are deleted only inside that
   staging root, changed files are written to a temporary file and renamed, reused files are read back and hashed,
   and metadata is restored. The destination then lists its own tree, hashes every file, and compares the result with
   the manifest before committing it to live instance paths.

If a file changes while it is hashed or read, the transfer fails with `source_changed`; before the stop the running
source is left alone, and after the stop the migration restores the source. A tree is received in a directory beside
its destination, on the same filesystem, and hidden staging never becomes live until the final verified commit.

### Final pass

The final pass begins only after the application has stopped and the source agent has made a durable note not to start
it again. It lists everything anew and hashes every file; the present implementation does not yet use filesystem
identity and times to skip hashing unchanged files, and does not have a `full` switch. The final manifest has a digest
for every file. The destination:

1. deletes whatever is not in the final list, only within the staging tree;
2. applies owners, modes, and times, and creates links and folders;
3. reads and hashes its own tree;
4. compares its own list and digests with the source's manifest.

Only equal lists complete the transfer. A missing or damaged reused file fails with `tree_invalid` instead of
completing a partial result. The digest of the list, the number of entries, and the total size go into the transfer,
migration record, and audit log. The lists themselves stay on the agents, because a tree can have millions of entries.
Hidden staging job directories abandoned without a final pass are removed by the agent after seven days.

### Contents

- Links are recreated without being followed, including those that point outside the tree. The report names them.
- Hard links become separate files. Sockets, pipes, and devices are left out. The report counts both.
- Long runs of zeros are written as holes, so that sparse files do not grow.
- Rendered files are named in the list as `rendered`, without content or digest. The destination renders them from the
  release.
- An entry that the destination's filesystem cannot represent stops the transfer in its first pass, for example two
  names that differ only by case.

`native-execution.md` defines how an instance changes machines around these passes.

## Browser transfers

The CLI and the dashboard use the same requests. A client declares the size at the beginning. It can declare the digest
then or when it completes the upload, but must do so before anything is published or placed. After a restart, the client
selects the file again and calculates its digest, and the server says which parts are missing.

**Through the server.** This always works. The server verifies each part and calculates the whole digest as described
above. The object is `confirmed` when it is published.

**Straight to storage.** This is used for assets whose profile allows it, and for files on their way to an instance if
the `transfers` purpose has such a profile.

1. The client asks for the addresses of the next parts and names the MD5 digest of each. The server checks the
   permission, asks the store which parts it already holds, and signs one address for each of the others, valid for 15
   minutes. A part that is held is only named, because some stores lose it when replacing it fails.
2. `Content-MD5` and `Content-Length` are signed headers of that address. The store therefore refuses any content other
   than the one declared. They are never moved into the query, where a store might ignore them.
3. To complete, the server asks the store again and requires every part with its exact size. It finishes the object
   itself with the entity tags from that list. The client reports nothing that the server relies on.

The server does not compare entity tags with the MD5 digests, because with some kinds of encryption an entity tag is
something else. The store enforces the digest of each part, and the verification below decides about the whole.

From the first address on, the transfer keeps the route `storage`, and its object is read back even if the server has
passed on some of its parts. A file that fits in one part gains nothing from that, so the CLI and the dashboard always
send it through the server, which confirms it at once.

The bucket must allow `PUT` from the origin of the dashboard with the header `Content-MD5`. The server does
not change the rules of a bucket. `runtime storage check` prints the rule that is needed. The dashboard's content
security policy permits connections to the endpoints of profiles that offer direct uploads, and to no other origin. If a
client cannot reach the store, it continues with the same upload through the server, which accepts whatever is missing.
Addresses, unlike the server's own endpoints, do not check who uses them, so they are never logged or shown.

**Declared assets.** After a direct upload, nobody trusted has calculated the digest of the whole file. The server
therefore reads the object back from storage and calculates it, as part of the state `verifying`:

- Verification begins by itself when the upload completes. It saves its progress like any
  [calculation](#integrity), so any server can continue it, and the transfer shows that progress as `verified`. Each
  server reads at most two objects at once and gives way to all other transfers after every 16 MiB.
- Meanwhile the asset version is `declared`. A draft can already refer to it, and the preview says that it is still
  being verified. Publishing the draft fails with `asset_unverified`, which names the versions concerned, whether it is
  published directly, through a proposal, or in an emergency. Nothing overrides that, so no revision or release ever
  refers to a declared version.
- If the digest matches, the version becomes `confirmed` and behaves like any other.
- If it does not, the version is `failed` with `digest_mismatch` for good, its object is deleted, and the audit log
  names its author. The same happens with `content_missing` if the store no longer has the object. Drafts that refer to the
  version show a violation until somebody replaces it.
- If storage cannot be reached, the version stays `declared` and verification is tried again.
- A declared object is never shared with another version, even if the digests are equal. A false declaration could
  otherwise damage somebody else's upload.

An agent still calculates the digest of every asset it downloads and refuses a wrong one before it stops anything. That
finds damage that happened in storage or on the way after the server's verification.

For a file on its way to an instance, none of this is necessary. That agent calculates the whole digest before it places
the file.

**Resuming an upload.** `POST /instances/{instanceId}/files/transfers` answers `200` with the caller's own unfinished
upload if the destination, size, digest, and options are the same, and `201` with a new transfer otherwise. The
dashboard therefore continues as soon as somebody chooses the same file again.

**Downloads.** A client reads `GET /transfers/{transferId}/content`, which accepts `Range` and has a strong `ETag`, so a
browser can resume an interrupted download by itself. The CLI fetches parts and verifies the whole file. A browser that
saves a file cannot do that, so the dashboard shows the digest for comparison. Files in storage are read directly from
the store.

- Nothing is kept on the server. It asks the agent for each part and passes it on as it arrives. The answer to a range
  within one part carries its `Content-Digest`.
- A client that verifies the content sends the digest with `POST /transfers/{transferId}/complete`, which ends the
  download or fails with `digest_mismatch`. Otherwise it ends by itself once everything has been sent and the client has
  asked for nothing for a minute.
- `transfer_waiting` means that the agent has not described the content yet, for example because it is still making a
  copy.
- While an archive grows, a request without a range receives it as it is written. A range needs an end, or it fails with
  `transfer_growing`. Sections that the client has received are deleted, and asking for them fails with
  `transfer_passed`. A browser that lost its connection to an archive may therefore have to start again, while the CLI
  continues.
- If the source fails after the response has begun, the server cuts the connection. A shorter file never looks complete.

## Storage profiles

A profile is a named place: a directory of the server or a bucket of any service with the S3 API. A purpose is a use:
`assets`, `transfers`, `backups`, or `imports`. The operator assigns one profile to each of the first three. Different
purposes can use the same profile and never have to. `RUNTIME_STORAGE_FILE` names a file with both:

```yaml
profiles:
  versioned:
    kind: s3
    endpoint: https://objects.example.net
    public_endpoint: https://downloads.example.net
    region: auto
    bucket: example-runtime
    prefix: production
    path_style: false
    direct_uploads: true
    credentials:
      assets: {access_key_id: example, secret_key_file: /run/secrets/assets}
  local:
    kind: local
    directory: /var/lib/runtime/storage
  previous-panel:
    kind: s3
    region: eu-west-1
    bucket: example-panel-backups
    credentials:
      imports: {access_key_id: example, secret_key_file: /run/secrets/panel-read}
purposes:
  assets: versioned
  transfers: local
  backups: local
```

The region defaults to `us-east-1`, and both `path_style` and `direct_uploads` to `false`. A server that finds a mistake
in the file refuses to start and names the profile and field without repeating what was written there.

A purpose without a profile fails with `storage_missing` where it needs one, or `asset_storage_missing` for assets, and
everything else keeps working. `transfers` is never required. Imports name a profile when they begin, which must be a
bucket, and can also use [profiles of their workspace](#import-profiles).

**Separation.** These rules hold even if purposes share a profile:

- Credentials belong to a purpose within a profile. A purpose for which the profile has none cannot use it. The code of
  one purpose cannot obtain the credentials of another.
- Every object is stored below `<prefix>/<purpose>/<workspace>/`. A cleanup or retention rule can delete only keys below
  its own purpose that the database has recorded for it. Beside the workspaces, `<prefix>/<purpose>/` holds only the
  `installation` marker and, while a self-test runs, its objects below `checks/`.
- `assets` keeps what is reachable, `backups` what its own retention keeps, and `transfers` nothing after a transfer
  ends. `imports` can only read, and does so directly below the prefix, because another system chose those keys.

**Location.** The database records the profile and the key of each object, and the location of each profile. Assigning
another profile to a purpose affects only new objects. If a profile's endpoint, bucket, or prefix changes, the server
refuses to use it with `storage_moved` until `runtime storage accept <profile>` has found every recorded object at the
new location with the right size. A name can otherwise point to an empty bucket without anybody noticing. All servers
need the same file. A server whose profiles differ from the recorded locations reports itself as not ready.

To move a profile:

1. Stop every server that uses the old location, because an object stored there after the copy would be lost. Unfinished
   uploads do not survive the move, and accepting a location does not look for them.
2. Copy the objects with their keys, and start a server with the new settings.
3. Run `runtime storage accept <profile>` against that server's own address. A load balancer sends it nothing while it
   is not ready, and a server with the old settings answers `storage_unmoved`.

If an object is missing or has another size, the command fails with `storage_incomplete`, reports how many are affected,
and changes nothing. It compares sizes and does not read the content.

On first use, the server stores a small object with the installation's ID below each writable prefix. It refuses a
prefix that belongs to another installation with `storage_foreign`, because it would otherwise treat that installation's
objects as abandoned. The location is recorded only after this has succeeded, so a mistake in the settings of a new
profile can be corrected without accepting anything.

**Credentials** of these profiles stay in files. They are never stored in the database, returned by an endpoint, or sent
to an agent, so the master key protects nothing new. A changed secret file is read again within 10 seconds. While the
file is missing or empty, the server continues with the previous secret and logs a warning. A new `access_key_id` is a
change to the configuration and takes effect when the server restarts.

**Checks.** At start and on request, the server tests what a profile must be able to do: list, write, read, and delete
objects, and finish, inspect, and abort a multipart upload. A failed test is repeated every five minutes and after its
secret changes. The result names the permission that the store appears to be missing, and never repeats the store's own
message, which can contain an address.

Two further tests can end as `unsupported`, which does not fail the check: whether the store refuses a part with a wrong
digest, and whether it can refuse to replace an existing object. Direct uploads are offered only if the profile sets
`direct_uploads: true` and the server has seen the store finish an upload, abort one, and refuse the wrong digest.

Behaviour is established by these tests and never derived from the name of a vendor. If a service needs an exception, it
is a setting of the profile that describes the behaviour. Credentials for `imports` are tested by listing and by reading
one byte, so they need no permission to write.

**Existing settings.** `RUNTIME_ASSET_DIRECTORY` or the `RUNTIME_ASSET_S3_*` settings define a profile named `assets`
for the `assets` purpose alone. Its existing keys stay as they are, without the segment for the purpose. The settings
can be combined with a file that assigns the other purposes. If the file assigns `assets` as well, the server does not
start. An operator who moves the definition into the file keeps the name `assets` and the location, and nothing has to
be copied. New objects then receive keys with the segment, and the older ones remain valid beside them.

### Permissions of a key

| Purpose | On objects below the prefix | On the bucket |
| --- | --- | --- |
| `assets`, `transfers`, `backups` | `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject`, `s3:AbortMultipartUpload`, `s3:ListMultipartUploadParts` | `s3:ListBucket` for the prefix, `s3:ListBucketMultipartUploads` |
| `imports` | `s3:GetObject` | `s3:ListBucket` for the prefix |

Creating, sending, and finishing a multipart upload are covered by `s3:PutObject`. Without `s3:ListBucket`, Amazon S3
answers `403` for a missing object, which cannot be told apart from a wrong permission. The `RUNTIME_ASSET_S3_*`
settings once required no such permission. A key without it continues to work with those settings, although its
self-test fails, and needs it once the profile is defined in the file. Objects encrypted with a KMS key also need
`kms:Decrypt`, and writing them `kms:GenerateDataKey`. In Cloudflare R2, the equivalents are tokens with "Object Read &
Write" or "Object Read only" for chosen buckets. Such a token covers the whole bucket, so purposes that must be
separated from each other by the store itself need separate buckets there.

## Import profiles

An import reads the storage of another system, so it must be clear which workspace that system belongs to. Each
workspace therefore manages import profiles of its own, and the operator decides which workspaces may use the profiles
of the storage file.

**Profiles of the operator.** Every workspace can import from a profile with credentials for `imports` unless the
profile lists the workspaces that may:

```yaml
profiles:
  previous-panel:
    kind: s3
    bucket: example-panel-backups
    workspaces: [0190a5c8-7f3e-7cc1-9d2b-3f1a5b6c7d8e]
    credentials:
      imports: {access_key_id: example, secret_key_file: /run/secrets/panel-read}
```

The list limits only imports. It contains IDs of workspaces, because a slug can change and be used again. The server
refuses to start if the list is empty, contains anything else, or belongs to a profile without credentials for
`imports`. For a workspace that is not listed, the profile is refused exactly as an undefined one. An installation that
several parties share should set the list on every such profile, because the key of an object or the digest of a file is
otherwise all that a member of any workspace needs to read it.

**Profiles of a workspace.** A profile consists of a name, endpoint, region, bucket, prefix, path style, and
credentials. It can only be listed and read, directly below its prefix, and no other purpose can use it. A workspace can
have 50. Managing and testing them requires `workspace.manage`, and every change a recent sign-in. Policies that govern
the workspace apply to changes as they do to [panel connections](panel-imports.md).

- **Credentials** are encrypted with the master key and [renewed with it](key-rotation.md#adding-protected-data). No
  response, log, event, or audit record contains them. They were given for one location, so a change to anything except
  the name requires both again. Otherwise whoever may change a profile could have requests signed for a server of
  their own.
- **Addresses** follow the rules of [audit destinations](audit-log.md#endpoints), including
  `RUNTIME_DELIVERY_NETWORKS`. A literal address is refused when the profile is saved, and every address that a name
  resolves to is checked when a connection is opened. Redirects are not followed. Unlike those destinations, a profile
  can use `http`, which a store in an allowed private network may need.
- **Answers** of the store are untrusted. Errors contain a code and a message of Runtime but never the text of the
  store, which could repeat an address or a credential. A store that stops sending for a minute is treated as
  unavailable, so that it cannot occupy a worker that other workspaces share.
- **Agents and browsers** never receive a signed address for these profiles, because they would follow it without these
  checks. The content passes through the server.

Inside a workspace, a profile is shared. Whoever may import there can read every object below its prefix whose digest or
key they know, so the prefix and the permissions of the key set the limit.

**References.** Imports and backups name an operator's profile by its name, and a profile of the workspace as
`workspace:<id>`. The name of an operator's profile cannot contain a colon, which makes a collision impossible. Records
store the reference, so a profile can be renamed at any time. The server resolves a reference within the workspace of
the import or backup each time it needs the storage, including retries, restores, and handovers. A profile of another
workspace is `not_found`, like one that never existed. On the command line, `workspace:<name>` is accepted as well.

**Deletion** is refused with `import_profile_in_use` while an unfinished import or an external backup refers to the
profile. Recording a reference and deleting its profile exclude each other, so neither can overtake the other. A backup
that was handed over keeps the reference as its origin and no longer needs the profile. Moving or deleting a profile
also removes what earlier imports learned about the objects behind its reference.

## Store compatibility

A dash means that the source consulted does not say. The self-test decides in every case. The automatic tests run it
against Versity Gateway 1.12.0 and Garage 2.6.0, and it was run by hand against Cloudflare R2 and Amazon S3 on
31 December 2026. All four pass every required test and refuse a part with a wrong digest. R2 and Amazon S3 also passed
with a read-only key.

| | Amazon S3 | Cloudflare R2 | Versity Gateway 1.12 | Garage 2.6 | SeaweedFS 4.60 |
| --- | --- | --- | --- | --- | --- |
| Parts of unequal size | Yes | No, except the last | - | - | - |
| Most parts, and largest | 10,000 of 5 GiB | 10,000 of about 5 GiB | - | - | - |
| Largest object | 48.8 TiB | About 5 TiB | - | - | - |
| `Content-MD5` of a part checked | Yes | Yes | Yes | Yes | - |
| SHA-256 of a part checked | Yes | No, answers `NotImplemented` | Yes | Yes | Yes |
| SHA-256 of a whole multipart object | No | No | No | No | - |
| Presigned requests | Up to 7 days | Up to 7 days | Yes | Yes | Yes |
| CORS rules for a bucket | Yes | Yes | Yes | Yes | Yes |
| Rule that aborts multipart uploads | Yes | Yes, 7 days by default | No | Yes | Yes |
| `If-None-Match` when finishing | Yes | Yes | Yes | No, ignored | Yes, for "all operations" |
| Region | The bucket's | `auto` or `us-east-1` | Configured | Configured | - |
| Keys limited to a prefix | Yes | Only temporary credentials | - | - | - |
| Licence | Service | Service | Apache-2.0 | AGPL-3.0 | Apache-2.0 |

These differences shape the contract:

- None of the stores with an entry above offers a SHA-256 digest of a whole multipart object. What a store returns for
  one is a digest of the digests of its parts, and is never compared with the digest of a file.
- Parts sent straight to a store are checked by `Content-MD5`, because R2 refuses the header for SHA-256. MD5 detects
  damage but not forgery, so the server verifies the SHA-256 digest of the whole object before it can be published.
- R2 lists an unfinished upload under another ID each time. All of them are valid, so uploads are found by their key.
- R2 loses the earlier content of a part if replacing it fails. The server therefore signs no new address for a part
  that the store already holds.
- A store can abort an old upload. When it reports one as unknown, the transfer begins again with a new one and sends
  every part.
- A rule that aborts uploads is recommended as a second line of defence. Runtime's own cleanup does not depend on one.
- Object keys are never reused, so the server does not depend on conditional requests. It makes one only to avoid
  replacing an installation marker, which it reads back in any case.
- Garage 2.6 leaves the file name out of its answer to a request for a range. A browser takes the name from the first,
  complete answer, so only a client that begins with a range notices.
- MinIO's repository is archived and no longer maintained. Its last releases are
  expected to work, but the automatic tests do not cover them.

## Backups

A backup is a `.tar.gz` archive of an instance's data, and a list like that of a [tree](#final-pass) with a digest for
each file. Both are objects of the `backups` purpose. The archive is written while it is sent, in sections as described
[above](#files-of-an-instance), so a machine needs no space for a complete copy, and an interrupted backup continues.
Its size is unknown at the start, so the part size follows from the size of the data and some reserve. If that is not
enough, the backup starts again with larger parts. Persistent volumes travel in the same archive and list, with their
paths, identities, exclusions, and restore handling defined by [backups.md](backups.md#content).

Rendered files are left out and named in the list. A restore renders them from a release. A file that changed while it
was read is marked in the list, and the backup is shown as taken from a running application.

A restore first downloads the archive, verifies its digest, and unpacks it beside the data within the limits for
archives. Only a complete and verified tree replaces the data, while the instance is stopped. The replaced data is kept
until the restore's undo window has ended. If the machine lacks the space to store the archive as well, it is unpacked while it
arrives, still without replacing anything before it has been verified.

### Backups of a panel

A backup made by Pterodactyl or Pelican can be imported without copying it. The import creates a record whose `owner` is
`external`, and which refers to the original archive. `panel-providers.md` describes where panels store them.

- **Import.** `POST /backups/imports` names the instance, the panel (`pterodactyl` or `pelican`), the backup and server
  UUIDs, the recorded name, size, checksum, completion time, lock, ignored files, and the import profile and key of the
  archive. The profile must have `imports` credentials and is only listed and read. The same panel backup imported
  again updates the same record and creates none twice. An archive the profile does not hold is imported as `missing`
  with `backup_missing`; it can be imported again once the archive is present. An archive in a storage class that has
  to be requested first fails with the store's error until the store can read it, and an existing `archived` record
  cannot be restored.
- **Verification.** Panels record SHA-1 with the prefix `sha1:`, or `sha256:` for old records. The first complete read
  verifies the recorded checksum and size, calculates the archive's SHA-256 digest, and derives a Runtime file list from
  the archive's regular files. `.pelicanconfig` is ignored. Links, special files, unsafe or repeated paths and damaged
  archives are refused with `archive_invalid`; a wrong checksum fails with `digest_mismatch`; a wrong size fails with
  `size_mismatch`. The read is bounded by the operator's archive entry and size limits (`archive_limit`). A backup with
  no recorded checksum can be imported, but restoring it requires `confirmUnverified: true`, otherwise it is refused
  with `backup_unverified`.
- **Restoring.** The restore reads the original archive directly from its import profile with the read-only
  credentials, so nothing is copied first and nothing is written to that profile. The archive's digest and size are
  verified before staging, and the Runtime file list is derived again from the archive and compared with the digest
  stored at import. The archive is then unpacked like Runtime's own. `.pelicanconfig` is neither unpacked nor shown,
  since it may contain secrets, and panels leave out empty folders, which the restore creates for the files they hold.
- **Handover.** `POST /backups/{backupId}/handover` copies a verified external backup into Runtime's `backups` profile,
  either the assigned one or the profile named in the request. It needs `backup.delete` and a profile with credentials
  for `backups`. Runtime writes a new archive object and a new manifest object, verifies both against the verified
  digests and sizes, and then changes the record to `owner: runtime` in one transaction. The original archive stays
  where it is and its profile is kept as `originalProfile`. A locked backup stays protected afterwards. If the source
  changes during the copy, the request fails with `backup_changed` and removes the partial copies.
- **Deletion.** Retention ignores external backups, and deleting an external record deletes only the record. The
  panel's original archive is never removed. After a handover, retention applies to the Runtime copy, and deleting it
  removes Runtime's archive and manifest objects while the panel's original archive stays where it is.
- **The panel** can still delete its archives, for example when a server exceeds its limit of backups. Importing it
  again then records it as `missing`. Only a handover into the `backups` profile protects against that.
- **Limits.** Importing by reference requires an S3-compatible `imports` profile; listing a panel's backups through
  its API and finding archives in a Wings machine's local backup directory are not implemented. Archives containing
  links, hard links, special files, or paths outside the archive cannot be verified and are refused.

## DVC imports

An import reads the pointers of a repository at one commit and fetches the files from the storage that DVC uses, through
a profile with credentials for `imports`. The CLI sends the pointers, and the server reads the storage. The content
never passes through the client.

| Pointer | Object below the remote's address |
| --- | --- |
| Output with `hash: md5`, written by DVC 3 | `files/md5/<first two characters>/<remaining characters>` |
| Output without `hash`, written by DVC 2 | `<first two characters>/<remaining characters>` |
| Digest that ends in `.dir` | The same path with `.dir`. A JSON array of objects with `md5` and `relpath` |

The import first finds every object and compares its size with the pointer, which is also all that a dry run does. Only
then does it read content and publish it. Each file becomes an ordinary transfer with the purpose `asset` and an object
at both ends, so it can be followed, paused, and cancelled like any other.

- The server calculates MD5 and SHA-256 in one read and compares MD5 and size with the pointer. Only then does it
  publish an asset version, whose object is `confirmed`.
- DVC 2 converted line endings before hashing a file that it took for text, but stored the original. If the digest of
  such an object differs, the server compares it again after converting CRLF to LF, and notes that in the report. The
  conversion works in pieces of 1 MiB, because DVC left a pair alone that two pieces share.
- The list of a directory is verified against its own digest first. Each member becomes an asset of its own. A path that
  is absolute or leaves the directory fails the import with `path_unsafe` before anything is published.
- Remotes with cloud versioning keep files under their own names and are reported as unsupported. The report also names
  outputs of another remote, outputs with `cache: false`, and pointers that cannot be read.
- A missing or different object blocks the file that needs it and appears in the report. It is never skipped silently.
  The other files are published, and the import ends as `incomplete`.
- Repeating an import reads only what is not yet stored, and publishes nothing twice. The server remembers which content
  each key held, and only asks the storage whether the object still exists with the same size.

**Names.** An asset takes the last part of its path as its name, and a member of a directory the name of the directory
followed by its path, with `-` between the parts. If a character has to be replaced, the name is too long, or two
members of a directory would share one, the name also gets a short digest of the path. Two files with different content
and the same name at one scope block each other with `name_conflict`. A name in the request resolves that.

**Pointers and paths are untrusted.** The CLI reads them with Git from the commit, never from the working tree, follows
no links, and reads at most 1 MiB of each. It never sends the address of a remote, which can contain a password. The
server checks every path and digest again, and derives each key from the digest alone. A list has at most 64 MiB, and an
import at most `RUNTIME_ARCHIVE_ENTRIES` files.

**Continuing.** A server holds a claim of 30 seconds on an import. The states of both digests are saved with each part,
so any server continues where the last one stopped. While the storage cannot be used, the import waits with a `reason`
and tries again after up to 90 seconds. It fails with `expired` when it has made no progress for
`RUNTIME_TRANSFER_EXPIRY` and no transfer of it is open. Its report is kept for 30 days. A workspace can have 20
unfinished imports.

| Code of a file | Meaning |
| --- | --- |
| `object_missing` | The storage does not have the object |
| `object_mismatch` | The object, or the list of a directory, has another size or digest than its pointer |
| `directory_invalid` | The list has the right digest but not the format of DVC |
| `path_unsafe`, `too_many_files` | The list was refused, which fails the whole import |
| `name_conflict` | Different content would become versions of one asset |
| `asset_too_large`, `empty_file` | An asset cannot have this size |
| `pointer_invalid`, `cloud_versioned`, `remote_other`, `output_uncached` | The CLI found a pointer that cannot be imported |
| `transfer_cancelled`, `transfer_expired` | Its transfer ended before the file was complete |

`dvc.lock` records the outputs of pipelines, which are not imported. The CLI says how many such files it found.

`migration-considerations.md` defines what becomes of the pointers themselves.

## Proxies

A proxy in front of the server can refuse large requests and cut requests that stay silent. Transfers satisfy both
without a direct connection.

- **Request size.** `RUNTIME_TRANSFER_REQUEST_BYTES` caps the part size, rounded down to whole MiB. A file that needs
  larger parts to stay within 9,000 of them is refused when the transfer begins, with `transfer_too_large` and the
  largest size that fits. An archive of unknown size is refused only by its real size. A transfer keeps the part size it
  was given, so a changed setting applies to new transfers.
- **Lost requests.** The dashboard and the CLI repeat a part or a completion after a dropped connection or a status of
  502, 503, 504, or 520 to 524, whatever the body. A 413 ends the attempt with an explanation.
- **Completion.** Storage finishes an object even if the caller leaves. A repeated completion waits for that work and
  returns the same result.
- **Downloads.** The server answers within about a minute: with the first bytes, or with `transfer_waiting`. Afterwards
  each part is passed on while it arrives. An archive whose next part takes the machine longer to produce than the proxy
  waits is cut. A smaller `RUNTIME_TRANSFER_PART_BYTES` shortens that gap.
- **Agents.** `RUNTIME_AGENT_URL` names the address that agents use where it differs from `RUNTIME_PUBLIC_URL`, such as
  a private one that bypasses the proxy. Enrolment responses carry it as `serverUrl`.

[Instance sessions](instance-sessions.md#proxies) lists the requests that can outlast a proxy.

## Limits

Every limit is a setting, and an empty one means no limit where the table gives none. A server sends its limits for
archives with each request. An agent applies the lower one if it has its own.

| Setting | Where | Default |
| --- | --- | --- |
| `RUNTIME_TRANSFER_LIMIT_BYTES` | Server | None. The largest file or tree, and the largest file that a remote fetch may store |
| `RUNTIME_ASSET_LIMIT_BYTES` | Server | 20 GiB. The largest asset |
| `RUNTIME_TRANSFER_ROUTES` | Server | `direct,storage,relay`. The relay is always allowed |
| `RUNTIME_TRANSFER_PARTS` | Server | 4 parts in flight for each transfer |
| `RUNTIME_TRANSFER_SLOTS` | Server | 32 parts passing through each server |
| `RUNTIME_TRANSFER_PART_BYTES` | Server | 16 MiB. The preferred part size, from 5 MiB to 5 GiB |
| `RUNTIME_TRANSFER_REQUEST_BYTES` | Server | None. The largest request body that a proxy in front accepts, at least 5 MiB |
| `RUNTIME_TRANSFER_RATE_BYTES` | Server and agent | None. Bytes for each second, both directions together |
| `RUNTIME_TRANSFER_EXPIRY` | Server | `24h` without progress, from `10m` to `720h` |
| `RUNTIME_TRANSFER_WORKSPACE` | Server | 100 unfinished transfers in a workspace |
| `RUNTIME_ARCHIVE_ENTRIES` | Server and agent | 50,000 |
| `RUNTIME_ARCHIVE_BYTES` | Server and agent | 16 GiB unpacked |
| `RUNTIME_TRANSFER_ACTIVE` | Agent | 4 transfers at once |
| `RUNTIME_SETTLE_TIMEOUT` | Server | `30m`. The deadline for a relocation's final incremental pass |

Free disk space limits every transfer in addition, whatever the settings say. The index of a ZIP archive is read within
a fixed amount of memory that grows with the limit of entries.

Waiting transfers are served in this order: assets of a deployment, the final pass of a move, transfers that a person
waits for, then backups, earlier passes, and imports. One slot of each server and agent is reserved for the first two.
Within a class, workspaces and then transfers take turns, so one large transfer does not hold up a small one.
Deployments, claims, reports, and sessions use other connections and never wait for a slot.

## Cleanup

Cleanup relies on records, never on what a listing seems to show. The database keeps a reference to every temporary
object and multipart upload from before it is created until the store has confirmed its deletion.

- A transfer expires after the configured time without progress. Pausing it does not extend that time beyond 7 days. A
  move or backup expires only together with the operation it belongs to.
- When a transfer ends without success, the server aborts the multipart upload and deletes temporary objects. If clients
  received addresses for it, the deletion is repeated until the last address has expired, because a part that was on its
  way can arrive after the first one. Agents
  delete staged files, sections, and journals at once if they are connected, and otherwise after the next contact.
- An agent asks after a restart which of its staged files are still wanted. It deletes unknown ones after 7 days, even
  without contact.
- Every day the server lists the multipart uploads below its own prefixes. It aborts those older than 7 days that it has
  no record of, which can remain after a database is restored from a backup.
- Unknown finished objects are counted and reported by `runtime storage check`, and never deleted automatically. A
  restored database may simply have forgotten them.

An agent that disappears while it puts a file in place leaves the outcome unknown. Such a transfer is not expired like
others. It ends as `failed` with `outcome_unknown` 7 days after its expiry, unless the agent has reported the result
before.

Finished records are kept for 30 days. What they led to remains in the audit log.

## Access and auditing

A transfer grants nothing. Its author needs the permission for what it does:

| Transfer | Permission |
| --- | --- |
| Upload of an asset | `config.write` at the asset's scope |
| A live file as an asset | `file.read` at the instance, `config.write` at the asset's scope. Without an author, a policy must ask for it |
| Upload to an instance | `file.write`, and the rules for managed files |
| Download from an instance | `file.read`, and `secret.reveal` for a rendered file |
| Copy between instances | `file.read` at the source, `file.write` at the destination |
| Moving an instance | `instance.control` and `file.write` |
| Creating or downloading a backup | `backup.create`, or `backup.read` |
| Restoring | `backup.restore` |
| Deleting a backup, or taking over an external one | `backup.delete` |
| Import from DVC, and seeing or cancelling it | `config.write` at every scope that receives an asset |
| Import of a panel's backups | `backup.create`, for the instances that receive them |
| Listing what can be imported from | `config.write` or `backup.create` anywhere in the workspace |
| Import profiles of the workspace | `workspace.manage` |
| Storage profiles, checks, and `storage accept` | Installation administrator |

The author, and anyone who holds the same permission, can see a transfer. Only they can pause or cancel it, and only the
author can send its content. Someone else receives `not_found`. File names count as content and are shown to nobody
else.

The permission is checked when the transfer begins, for each part that passes through a server, for each batch of
addresses, with every renewal by an agent, and again before the result is placed or published. An address that was
already signed works until it expires. A transfer whose author has lost the permission is cancelled with `forbidden`.
The exception is a move that has stopped its instance, because abandoning it would prolong the interruption.

The audit log records `transfer.started` before the first byte leaves its source, with both ends, the size, and the
route, and `transfer.completed`, `transfer.failed`, or `transfer.cancelled` afterwards, with the digest. An expired
transfer is recorded as failed. `transfer.paused` and `transfer.resumed` name whoever did so. The action that the
transfer serves has its own record, such as `file.uploaded` or `asset.published`. Parts, addresses, and renewals are not
recorded, but refusals are. Agents journal their side, so that a direct transfer is evidenced by both even if contact is
lost.

An import from DVC is checked in the same way every 10 seconds, and cancelled with `forbidden` when its author has lost
the permission at any of its scopes. It is recorded as `import.created`, and as `import.completed` or `import.cancelled`
with the number of files. Whoever may import can read every object of a profile whose digest they know, which is why
[import profiles](#import-profiles) are limited to workspaces.

Changes to import profiles are recorded as `import_profile.created`, `import_profile.updated`, and
`import_profile.deleted` with the location before and after, and tests as `import_profile.tested`.

[SFTP](sftp.md) is a separate interface for people and their tools. It signs in Runtime identities, follows the
permissions and rules of `instance-sessions.md`, and records each file. Runtime itself never uses it to move anything.

## Losing contact

- An agent without a valid claim sends and accepts nothing, begins no transfer, and closes direct connections. It keeps
  received parts and saved calculations, and continues after it reconnects.
- A placement that has begun is finished or undone, like a promotion. One that has not begun waits for a new claim,
  since the permission may have ended.
- A file placed shortly before contact was lost is reported through the journal. The repeated completion then returns
  that result.
- An instance stopped for the final pass of a move stays stopped, on both machines, until the control plane has decided
  which one may run it.
- If storage cannot be reached, transfers wait. The relay replaces it for parts that have not been stored yet, but an
  asset kept only in that store cannot be downloaded until it returns.

## Interfaces

Everything is below `/api/v1/workspaces/{workspaceId}`. The CLI and the dashboard show the same states, reasons, and
progress.

| Request | Purpose |
| --- | --- |
| `POST /uploads` | Begin an asset version. The other endpoints for uploads keep working, and the ID is also a transfer ID |
| `POST /instances/{instanceId}/files/transfers` | Begin an upload to an instance, or a download from it |
| `POST /instances/{instanceId}/files/copies` | Copy a file or folder to another instance |
| `GET /transfers`, `GET /transfers/{transferId}` | List and read, with `received`, `size`, `rate`, `route`, and `reason` |
| `GET /transfers/{transferId}/parts` | Which offsets have been received |
| `PUT /transfers/{transferId}/content?offset=N` | Send one part |
| `POST /transfers/{transferId}/addresses` | Receive addresses for the next parts in storage |
| `POST /transfers/{transferId}/complete` | Verify and publish or place |
| `GET /transfers/{transferId}/content` | Read the content of a download |
| `POST /transfers/{transferId}/pause`, `POST /transfers/{transferId}/resume` | Pause and continue |
| `DELETE /transfers/{transferId}` | Cancel |
| `POST /asset-imports` | Begin an import from DVC, or return the same one if it is unfinished |
| `GET /asset-imports`, `GET /asset-imports/{importId}` | List and read, with `files`, `published`, `blocked`, `size`, and `received` |
| `GET /asset-imports/{importId}/entries` | What became of each file |
| `DELETE /asset-imports/{importId}` | Cancel an import with its transfers. What it has published remains |

On the command line, `runtime asset import <repository>` reads the pointers and begins an import, and `runtime import`
lists, shows, and cancels imports. With `--wait` it exits with 7 unless every file was imported.

Import profiles belong to the workspace:

| Request | Purpose |
| --- | --- |
| `GET /import-sources` | List what the workspace can import from, with only the name and reference of each |
| `GET /import-profiles`, `GET /import-profiles/{importProfileId}` | List and read without credentials |
| `POST /import-profiles`, `PATCH /import-profiles/{importProfileId}` | Add and change |
| `POST /import-profiles/{importProfileId}/test` | List the storage, and read one byte of an object |
| `DELETE /import-profiles/{importProfileId}` | Delete a profile that nothing needs any more |

`runtime import-profile` covers them on the command line, and the settings of the workspace in the dashboard.

Storage profiles belong to the installation, so their requests are below `/api/v1`:

| Request | Purpose |
| --- | --- |
| `GET /storage` | List the profiles, their locations, and the purposes and objects of each, without credentials |
| `POST /storage/checks` | Run the self-test for one profile or all, count unknown objects, and return the CORS rule |
| `POST /storage/profiles/{profileName}/accept` | Accept a new location |

Each describes the server that answers. The last two are audited as `storage.checked` and `storage.accepted`. On the
command line they are `runtime storage list`, `check`, and `accept`, and `check` exits with 7 if a required test failed.

Changes of state are events of the workspace. Progress is not stored as events, because it changes constantly. It is
part of the record, which is updated at most every two seconds.

Agents add these requests to those in `agent-protocol.md`:

| Request | Purpose |
| --- | --- |
| `POST /agent/v1/transfers/claims` | Wait for one end of a transfer, separately from operations |
| `POST /agent/v1/transfers/{id}/renewals` | Extend the claim, report progress, and learn of a cancellation or another route |
| `POST /agent/v1/transfers/{id}/wanted` | Wait for the offsets that the receiver wants relayed |
| `GET /agent/v1/transfers/{id}/parts/{offset}` | Receive a relayed part |
| `PUT /agent/v1/transfers/{id}/parts/{offset}` | Send a relayed part |
| `POST /agent/v1/transfers/{id}/addresses` | Receive addresses in storage |
| `POST /agent/v1/transfers/{id}/results` | Report the result of this end |

Every request about a claimed transfer names its attempt, in the body or, for a part, as `?attempt=N`. When the wait for
a part ends without one, the answer is `204`, and for wanted offsets an empty list. The agent then asks again.

A renewal of the sending end can name a `bound`, the most that content of a still unknown size can become, and says with
`rendered` that the content may hold a secret, which the server compares with the author's permissions. The answer says
with `passed` before which offset nothing will be asked for again, and with `wanted` that somebody still waits. A sender
that has sent everything keeps its claim until then, because a client may have lost what it received.

An agent asks for the lowest missing offsets first, and for a few at a time. After a restart these can be parts that the
client had already sent. A client that is told `part_unwanted` therefore asks which parts are missing and offers the
lowest one that it is not sending yet. If it only repeated the same part, all of its requests could be taken up by later
parts while the agent waits for an earlier one.

The capabilities `transfers`, `transfers.trees`, and `transfers.direct` say what an agent can do. An agent without the
first keeps using file sessions, with their limits.

A code without a status appears only as the reason why a transfer failed.

| Code | Status | Meaning |
| --- | --- | --- |
| `part_mismatch` | 422 | The part differs from its digest. Send it again |
| `part_size` | 422 | Only the last part may be shorter than the transfer's part size, and none may be longer |
| `part_unwanted` | 409 | No receiver waits for this part at present. Ask which parts are wanted |
| `digest_mismatch` | 422 | The whole file differs from its digest. Nothing was placed |
| `content_missing` | - | The store lost the object before it was verified |
| `asset_unverified` | 409 | The server has not finished verifying an asset that the draft refers to |
| `source_changed` | 409 | The file changed while it was read. `snapshot` avoids this |
| `transfer_lost` | 409 | Another attempt holds this end |
| `transfer_busy` | 409 | Another request is completing the transfer or writing the same part |
| `transfer_incomplete` | 409 | Parts are missing. `details` names the offset to continue from |
| `transfer_unsupported` | 409 | An agent cannot take part in this transfer, or its ends do not allow the request |
| `instance_moved` | - | The instance was placed anew since the transfer began. Nothing was placed |
| `outcome_unknown` | - | It cannot be established whether the result was put in place |
| `transfer_paused`, `transfer_ended`, `transfer_verifying`, `transfer_placing` | 409 | The state does not allow the request |
| `transfer_limit` | 429 | Too many transfers, or no free slot. `Retry-After` says when to try again |
| `import_limit` | 429 | The workspace has too many unfinished imports |
| `import_profile_exists`, `import_profile_limit` | 409 | The name is taken, or the workspace has 50 import profiles |
| `import_profile_in_use` | 409 | `details` counts the `imports` and `backups` that need the profile |
| `address_forbidden` | 422 | The storage is at a private or reserved address that the operator does not allow |
| `import_ended` | 409 | The import has ended and cannot be cancelled |
| `transfer_too_large` | 413 | A limit of the operator, which `details` names |
| `transfer_waiting` | 503 | The source has not described or sent the content yet. Try again |
| `transfer_growing` | 416 | The archive is still being written, so a range needs an end |
| `transfer_passed` | 409 | This part of an archive has been received and is no longer kept |
| `range_invalid` | 416 | The content ends before the requested range |
| `path_invalid` | 422 | The path is not relative to the instance, or not in its simplest form |
| `relay_elsewhere` | 503 | Another server holds the receiver and has no address |
| `insufficient_space` | 507 | The destination's disk is too full |
| `storage_missing`, `storage_moved`, `storage_foreign`, `storage_unavailable` | 503 | The purpose has no usable profile |
| `storage_unmoved`, `storage_incomplete`, `storage_changed` | 409 | The new location of a profile was not accepted |
| `backup_archived`, `backup_missing` | 409 | An external archive cannot be read at present |
| `backup_unverified` | 409 | An external backup has no recorded checksum and the restore was not confirmed |
| `backup_unavailable` | 409 | A backup is not verified or lacks the metadata needed for the request |
| `backup_protected` | 409 | A protected backup cannot be deleted |
| `backup_not_external` | 409 | Only an external backup can be handed over |
| `backup_changed` | 409 | The external archive changed while it was being handed over |
| `size_mismatch` | 422 | The archive size differs from the panel's recorded size |
| `archive_invalid` | 422 | An archive is damaged or holds a path, link, or special file that cannot be verified |
| `archive_limit` | 413 | An archive exceeds the operator's archive entry or size limit |
