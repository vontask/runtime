# Instance Sessions

People read an application's console, send commands to it, and work with its live files through sessions. A session is
one person's access to one instance, of one kind, for a limited time. It is not an operation: nothing is retried after a
failure, and losing one never affects a deployment. The channel that carries sessions to an agent is defined in
`agent-protocol.md`.

## Annotated Contents

- [Access](#access) - **Mandatory:** Permissions, what ends a session, and limits.
- [Console](#console) - **Mandatory:** Recording, retention, streaming, and commands.
- [Files](#files) - **Mandatory:** Paths, protected content, changes, and archives.
- [File jobs](#file-jobs) - **Mandatory:** Long changes to files, which outlive the request that began them.
- [Managed files](#managed-files) - **Mandatory:** What a change to a file of the active release requires.
- [Auditing](#auditing) - **Mandatory:** What is recorded, and when.
- [Proxies](#proxies) - **Mandatory:** Which requests a proxy can cut.
- [Browser clients](#browser-clients) - **Mandatory:** Authentication, the event stream, transfers, and errors.
- [SFTP](#sftp) - **Mandatory:** Remote file clients use the same sessions and rules.
- [Several servers](#several-servers) - **Mandatory:** The setting that lets servers reach each other.

## Access

| Permission | Allows |
| --- | --- |
| `console.read` | Follow, read, and search output |
| `console.write` | Send commands |
| `file.read` | List and search folders, and read or download files |
| `file.write` | Change files that the active release does not own, including copying, fetching, and changing their mode |
| `file.write` and `config.write` | Change files that it does own |
| `secret.reveal`, as well as `file.read` | Read a file that Runtime wrote variables into, or search its content |
| `secret.reveal`, as well as `file.write` | Copy a file that Runtime wrote variables into, or change its mode |

Permissions apply at the application and environment of the instance. None of them implies another, so a custom role can
delegate the console or the files alone. The built-in `operator` role has all four console and file permissions.

[Protected paths](#protected-paths) restrict these permissions further. Whoever has `secret.reveal` where a rule is
defined is free of that rule. Opening a rendered file needs the permission at the instance as well.

The server repeats authentication, the permission check, and the check of the instance's placement every five seconds
while a session lasts, and within about half a second of an event in the workspace. A session therefore ends soon after
a sign-out, the revocation or expiry of a token, the loss of a grant or membership, or the instance's removal or move. A
console stream lasts at most 12 hours, a transfer, archive, copy, or deletion 6 hours, and any other request one
minute.

One person can have 16 sessions through each server. An agent serves 64 at once and 16 for each instance. Each server
also bounds the memory of all its sessions together, as `agent-protocol.md` describes. Beyond any of these limits, a
request fails with `session_limit`.

## Console

The agent records the output of every application on its machine, whether or not anybody is watching, so the reason for a
crash can be read afterwards. For each instance it keeps the newest 8 MiB and nothing older than 7 days. Removing the
instance's files removes its output. None of it is stored by the control plane. Output needs a provider with the
`output` capability, and commands need `console`. Of the providers, only `docker` has the first today.

- **Positions.** Every line has a position, which grows by an arbitrary amount from one line to the next. A client that
  reconnects names the position it reached and continues without gaps or repeats, for as long as that output is kept.
  `lost` says that output directly before these lines may be missing. A client also receives it where the agent could
  not continue a container's log. History then ends at that point, and the next request continues with what came before.
- **Floods.** The agent records 1 MiB for each second and up to 4 MiB in one burst. It counts the lines beyond that
  and stores the count in their place as `dropped`. If the count cannot be written, recording starts again from the last
  stored line, so the same lines are read and counted once more. A line longer than 8 KiB is stored in parts.
- **Accounting.** Every message that the provider passes on is recorded or counted, including one whose time cannot be
  read. Each stored line carries how far recording had come: the newest time seen so far and the number of lines from
  the first one with that time on. Docker stamps standard output and standard error separately, so lines can share a
  time or be out of order, and a time alone would not tell which of them were handled. After an interruption the
  provider repeats its log from that time, and the agent skips exactly the lines that it had handled.
- **First contact.** When nothing is stored for an instance, the agent records the last 5,000 lines of the container's
  log and counts the ones before them as `dropped`.
- **Ends.** The agent notes that a container was heard to its end only after its stream has ended and its process is no
  longer running. An engine can also end the stream because it cannot read its own log. The agent then follows again.
  If a stream continues with other output than the last line that was handled, and the end had not been noted, `lost`
  marks the place. This happens when a container was replaced before its output was read completely.
- **Rotation.** Docker keeps at most 200 MB of output for a container and deletes the older half when it is full. If the
  agent was not reading meanwhile, the line it had reached is gone and `lost` marks the place. If Docker rotates twice
  while the agent is connected but behind, it skips a file without telling its client, and nothing reports the loss.
  Docker also gives up on copying the remaining output of a container that exits after a few seconds. The agent never
  sees those lines either.
- **Secrets.** The agent filters known release values before recording output from a provider. History, search, and
  live streams read that same recording. Each stream tracks partial matches across chunks. A trailing fragment may
  be masked even when the next chunk proves it was ordinary text. Without the release's masks, recording waits.
  Older unfiltered logs stay outside the history served by the agent. They may still exist on the machine.
  An application can transform or transmit any value it receives. Grant console access with that limit in mind.

A command is one line of at most 4,096 bytes, written to the application's standard input. If the response is lost, the
application may or may not have received the command, so nothing repeats it automatically.

## Files

[Protected paths](#protected-paths) apply to every operation below, on both of its ends and to everything beneath a
folder.

For a rendered file the listing supplies `[redacted]` as its preview when the caller lacks access. Reading the bytes
requires `secret.reveal` on the application and at every secret origin in the observed and desired releases. A live
edit can mix values from several sources, so this may hide a file even when it used only one of those secrets.

A path is relative to the instance's live directory and uses forward slashes. The agent resolves it one component at a
time from an open handle of that directory, and never follows a link. An application that replaces a folder with a link
while a request is running therefore gains nothing. Links, pipes, sockets, and devices appear in listings, but cannot be
read. A hard link to a file that holds secrets is protected like the file itself.

A listing holds at most 5,000 entries. It marks each entry as `managed` when the active release owns it, `rendered` when
Runtime wrote variables into it, and `drifted` when it differed from the release at the last comparison. A folder is
managed or rendered if anything inside it is.

- **Volumes.** The `volume` parameter of every file request selects one of the instance's volumes instead of the live
  directory, and paths are then relative to it. The live directory and a volume are separate places: nothing can be
  moved between them, and a listing of the live directory does not show what a volume holds. No release owns anything
  in a volume, so `managed` has no meaning there. Audit records name the volume. The agent needs the `volumes.files`
  capability.
- **Text.** Reading and writing text is limited to 1 MiB of UTF-8. Writing accepts the digest of the version that was
  read as `expected`, and fails with `file_changed` if somebody else has changed the file since.
- **Copying.** A file or folder can be copied within the same place, the live directory or one volume. Nothing is copied
  between them. Links are never followed: a link or special file at the source or inside a copied folder is refused
  with `path_linked` or `path_special`, and a temporary copy that already began is deleted. A folder cannot be copied
  into itself or one of its descendants (`path_invalid`). The copy is written under a temporary name beside the target
  and renamed into place only when it is complete, so a failure, a refusal, or a cancellation leaves no partial
  destination and keeps what the target held before. Replacing an existing regular file with a copy of a regular file
  needs `replace`; without it, or for any other collision, the request fails with `file_exists`. A file or folder whose
  path may hold a secret needs `secret.reveal`, because the copy would leave that protection behind
  (`secret_protected`). Copying a file that a release owns, or into a path it owns, is a managed change and follows
  the rules below. The copy is bounded by the operator's archive limits: at most `RUNTIME_ARCHIVE_ENTRIES` entries and
  `RUNTIME_ARCHIVE_BYTES` bytes (50,000 and 16 GiB by default), and by the free space of the disk. Exceeding them fails
  with `file_too_large` or `insufficient_space`. If a source file changes or is replaced while it is being copied, the
  request fails with `file_changed` and nothing is left at the target.
- **Mode.** The permission bits of one file or folder can be set to a value between `000` and `777`, applying the
  owner, group, and other bits on systems that have them; on Windows only the read-only bit is meaningful. Special bits,
  links, special files, and changing the live directory or a volume root itself are refused. Ownership is not changed:
  new files and folders belong to the folder that contains them, as they do for every other change. Changing the mode
  of a file or folder that a release owns is a managed change and follows the rules below. A file whose path may hold
  a secret needs `secret.reveal`, because its mode is part of its protection. A refusal or a failed change leaves the
  previous mode.
- **Search.** A search walks a folder and returns entries that match every filter that it was given: the name, a line of
  a regular file's content, the kind (`file` or `folder`), size bounds, modification time bounds, and whether the entry
  is managed, rendered, or drifted. [Searching files](#searching-files) defines expressions, limits, and results.
- **Transfers.** `file-transfers.md` defines uploads and downloads that resume, are always verified, and follow limits
  set by the operator. The dashboard and the CLI use them. They keep the rules of this guide for paths, permissions,
  managed files, and placement.
- **Remote fetch.** An HTTP or HTTPS address can be downloaded directly into a file or folder of the live directory or a
  volume. The agent connects to the source, so the content never passes through the control plane. Only `http` and
  `https` are accepted; `file`, `data`, `ftp`, and other schemes, and addresses with a user or password, are refused.
  Environment proxies are ignored. Loopback, private, link-local, carrier-grade NAT, multicast, unspecified,
  documentation, and other reserved addresses are refused, as are IPv4-mapped and zoned IPv6 addresses, both as
  literals and after name resolution. Every redirect, of which at most five are followed, is checked again, and the
  client dials only the addresses it validated so a changed DNS answer cannot reach another address. The destination
  may be a file path, an existing folder, or a folder with a trailing slash; a folder takes the last segment of the
  address path, decoded, as the file name, and an empty path selects the root of the live directory or volume. The
  address must name a usable file when a folder is selected. Only a 2xx answer is accepted. Content is staged under a
  temporary name beside the destination with the free-space headroom and the operator's upload size limit,
  `RUNTIME_TRANSFER_LIMIT_BYTES`, and its SHA-256 digest and size are computed as it arrives; when the request names a
  `digest`, different content fails with `file_changed`. The staged file is renamed into place only when complete,
  under the same replacement, managed-change, permission, hold, moving, and deployment-lock rules as an upload. A
  failure, refusal, or cancellation deletes the temporary file and leaves the previous destination. A file that
  happens to be an archive is stored as it arrives and is never extracted; use the archive operation to unpack it.
  Dialling allows 10 seconds, a response header 30 seconds, each read or write 60 seconds of inactivity, and the
  request shares the 6-hour session limit. Concurrent fetches count against the session limits.
- **Content in one request.** `GET` and `PUT /files/content` remain for agents without the capability `transfers`, and
  for small files. An upload follows the operator's limit as well. Its content is written under a temporary name and
  takes its real one only once all of it has arrived and matches the digest, if one was given. An interrupted request
  has no effect and cannot be resumed. The agent notes each temporary name first, so it can delete what a crash leaves
  behind. A request that makes no progress for a minute is stopped.
- **Archives.** `.zip`, `.tar.gz`, and `.tgz` archives can be created and unpacked. The operator limits the entries of
  an archive and the size of its unpacked content, with the [settings](file-transfers.md#limits)
  `RUNTIME_ARCHIVE_ENTRIES` and `RUNTIME_ARCHIVE_BYTES`. The defaults are 50,000 entries and 16 GiB. The free space of
  the disk is a further limit, whatever sizes the headers of the archive claim. It is unpacked into a temporary folder
  first. If it contains a link, a special file, or a path outside the target folder, it is refused as a whole and none
  of it is unpacked.
- **Deployments.** Each change takes the instance as an operation does, but only while the prepared files are put in
  place. If something else holds the instance for more than five seconds, the change fails with `instance_busy`. A
  change and a promotion therefore never overlap, and ownership is checked again at that moment.

## Protected paths

A protected path holds data that people with `file.read` or `file.write` may still not see or change. Two sources add
rules. All of them apply together, so a path is refused if any rule that binds the caller covers it.

- **Template rules** come from the template version that the published configuration of the instance's application
  pins. A template lists explicit `protected` patterns, as `application-templates.md` describes. The `settings` paths
  and the declared volumes of its workload are protected as well, because they hold the data that it operates on.
  Changing the pin in a draft changes these rules only once the draft is published.
- **Protected policies** belong to the workspace root, a group, or an application, and can be limited to an environment
  or to one instance. They cover what lives beneath their scope, and the instances that its groups include for as long
  as they include them. `change-governance.md` defines how they are changed. Editing a template or a draft never
  affects them.

Whoever has `secret.reveal` at the place where a rule is defined is free of it. For a template rule that is the
application and environment of the instance. Somebody who administers one application is therefore free of its rules, but
not of those of the workspace or a group above it.

A rule applies to the live directory (an empty volume), to one volume by name, or to both the live directory and every
volume (`*`), which is the default of a policy. Its path is relative and uses forward slashes. `.` protects the whole
place. In one path segment, `*` matches any run of characters,
including a leading dot, and `?` matches one character. `**`, character classes, braces, escapes, absolute paths, `..`,
empty segments, backslashes, control characters, trailing dots or spaces, and the reserved `.runtime` name are refused.
A rule protects its path and everything beneath it. Matching folds letter case, Unicode normalization form, and
backslash separators, so a case or Unicode alias, or a Windows separator, cannot reach protected data by another
spelling. On Windows, the agent also refuses short names such as `SECRET~1` and alternate data streams while rules
apply, because either can name a protected file.

Every file operation enforces protection: listing and stat, text reads, downloads, uploads and writes, folder creation,
moves, deletions, copies, mode changes, compression, extraction, and search, including the same operations through
file transfers and SFTP. A request that names a protected path, or a folder that contains one where the operation would
read or replace its contents, fails with `path_protected` (403). The error names the path and the source of the rule in
its message and details; it never contains file content or a secret value.

- **Listings** of a folder omit entries that are protected from the caller. Whoever is free of the rule sees them with
  `protected` set.
- **Search** omits protected entries and counts them as skipped. A search rooted at a protected path is refused.
- **Copy, move, delete, compression and extraction** refuse a protected source, target, or folder containing protected
  data as a whole, leaving no partial archive, copy, or extraction behind. Extraction also refuses an archive whose
  members would land on a protected path.
- **Managed files** still follow `managed` and governance rules. Protection is an additional restriction, not a
  replacement: `managed` does not open a protected file, and whoever is free of the rule still follows the rules for
  managed files.
- **Rendered files.** Being free of a rule does not open a rendered file by itself. That needs `secret.reveal` at every
  secret origin, as [Files](#files) describes, and is refused with `secret_protected` instead.
- **Loop and discovery** apply the same rules to the content that they have collected, and so do requests to upload a
  live file as an asset.

The server resolves the rules for every request and checks them before it asks the agent. The agent checks them again with
the rules carried in the session, and checks every path that it finds locally. An agent that does not advertise
`files.protected` cannot do that, so a request to it fails with `unsupported` if any rule binds the caller. The agent
never follows symbolic links or creates them. While rules apply, it also refuses files with several hard links, because
another name of the same file may be protected. The console is
not a file API: a console command is executed by the application process, which can already read its own files.
`console.write` therefore remains a privileged permission, and protection cannot limit what an application does to its
own data. Deployments, promotions, installations, upgrades, backups, restores, relocation, and system reconciliation
operate as Runtime rather than through a person's file session and are not blocked; a backup can therefore contain
protected data, and `backup.read` or `backup.restore` grants access to it.

`GET /instances/{instanceId}/protected-paths` lists the rules that cover an instance, what defines each of them, and
whether the caller is free of it. The CLI shows the same with `runtime instance protected-paths`, and the dashboard on
the instance's **Files** page. A change takes effect for new requests immediately. Consoles are not affected, but a file
session or transfer in progress ends with `path_protected` when the rules that bind its author change.

A clone receives the protected policies that are limited to the instance it is copied from, as policies of its own.

## Searching files

`name` and `content` are literal text and ignore letter case. `nameRegex` and `contentRegex` read them as regular
expressions in the syntax of Go's `regexp` package, whose running time grows linearly with the text. `caseSensitive`
applies to both. An expression for content sees one line at a time, without its line ending. An expression can have at
most 1,000 bytes, and one with very large repetitions is refused before it is compiled. The refusal names the problem
and the part of the expression that has it. The server and the agent both check expressions, with the same code.

Each limit has a default and a maximum, which the operator of the installation can change. The agent has a ceiling of
its own, which no server can raise.

| Limit | Settings of the server | Default | Maximum | Ceiling |
| --- | --- | --- | --- | --- |
| `entries`, files and folders examined | `RUNTIME_SEARCH_ENTRIES` | 5,000 | 50,000 | 200,000 |
| `fileBytes`, content read of each file | `RUNTIME_SEARCH_FILE_BYTES` | 1 MiB | 8 MiB | 16 MiB |
| `totalBytes`, content read altogether | `RUNTIME_SEARCH_TOTAL_BYTES` | 32 MiB | 256 MiB | 1 GiB |
| `limit`, matches returned (`results` in answers) | `RUNTIME_SEARCH_RESULTS` | 50 | 200 | 1,000 |
| `fileMatches`, lines returned of each file | `RUNTIME_SEARCH_FILE_MATCHES` | 3 | 20 | 50 |
| `seconds` | `RUNTIME_SEARCH_SECONDS` | 10 | 30 | 60 |

The maximum is set by the same name with `_MAXIMUM`. Sizes are numbers of bytes. If only one of the two is set, the
other follows it where they would contradict each other. If both are set, a default above its maximum prevents the server from
starting.

- **A request above a maximum is refused** with `invalid_request`, as other values outside their range are. The agent
  instead lowers whatever exceeds its ceiling, because the person cannot correct what a server sent. `limits` in the
  result holds the values that applied.
- **`limitedBy` names every limit that kept the result from being complete**, and `truncated` is set exactly when it is
  not empty. Besides the limits above, it can contain `response`, if the matches did not fit into one answer, and
  `unknown`, if an older agent did not say which limit it was. A search that found exactly as many matches as it may
  return is complete. `fileMatches` does not appear there, because the file was found. Its match has `moreLines` instead.
- **`scanned`, `scannedBytes`, and `partialFiles`** say how many entries were examined, how much content was read, and
  how many files were searched only in part.
- **`skipped` and `skips`** count what was left out, as `protected`, `secret`, `link`, `special`, and `unreadable`.
  Names are not given. Entries that vanish during the search are not counted.

The agent never follows links and never reads links or special files. Without `secret.reveal`, it does not open a file
that may hold a secret when it searches content, nor another name or a renamed copy of such a file. Neither the result
nor its counts therefore depend on what the file contains. Filters on the name and on metadata still see the listing
details of the file, with `rendered` set.

Cancelling the request or ending the session stops the agent, also in the middle of a long line, and returns nothing.

An agent offers all of this with the capability `file_search`. Without it, the server refuses expressions, letter case,
and every limit except for up to 200 results with `agent_unsupported`. Other searches continue to work with the limits
that such an agent always applies, which are the defaults in the table. Lower limits of the operator do not reach it.

`GET /me/file-search` returns the options that a person saved, with the defaults and maxima of the installation, and
`PUT` replaces them. They belong to the person in every workspace, and API tokens have none. The server does not apply
them to a search. The dashboard reads them and sends them with each search, so a request always says what it asks for.
If a saved limit exceeds a maximum that was lowered later, the answer has the maximum instead and names the limit in
`lowered`.

## File jobs

Deleting, copying, compressing, extracting, and fetching take as long as the data requires. Each of them can therefore
run as a **file job**, a record of the control plane that the agent carries out by itself. `POST /files/jobs` on an
instance checks the request like any other change, stores the job, and answers `202`. From then on the job depends on
neither the request, the person's sign-in, the server that accepted it, nor the connection to the agent. Moving,
creating a folder, and changing a mode stay ordinary requests, because each is a single step on one filesystem and
nothing can be moved between a volume and the live directory.

The older requests `/files/delete`, `/files/copy`, `/files/compress`, `/files/extract`, and `/files/fetch` still work
within one request and are deprecated. The dashboard and the CLI use jobs.

**Starting.** An `Idempotency-Key` returns the job that the key has already started. An instance can have 20 unfinished
jobs (`file_job_limit`). The agent works on two of one instance at once and four altogether, in the order in which they
arrived. A job is refused with `agent_unreachable` while the agent is away, because nobody could say when it would
start, and with `agent_unsupported` if the agent lacks the capability `file_jobs`.

**States.** A job is `queued`, `running`, and then `succeeded`, `failed`, or `cancelled`. While it runs, its `phase` and
progress say what the agent does:

| Phase | Meaning | If the job is cancelled or fails now |
| --- | --- | --- |
| `preparing` | The result is written under a temporary name, or a deletion is checked | The temporary result is deleted, and nothing has changed |
| `placing` | The instance is held for a moment while the result gets its name, or the named items lose theirs | A copy, archive, or fetched file is either complete in its place or absent. Items that were taken away are put back |
| `erasing` | The content of deleted items is erased from the disk | What has not been erased is put back, and the job is `partial` |
| `restoring` | A stopped deletion puts items back | It continues |

An extraction puts its files in place one after another. If that fails midway, the files written so far stay and the job
is `partial`. A cancelled extraction can also leave a target folder that it has created. An item that cannot return to
its name, because something else has taken it meanwhile, gets the suffix `.restored-1`, and the `message` names it.

**Progress.** `items` and `bytes` count what the phase has processed. The agent counts the work first and reports
`totalItems` and `totalBytes` if that takes no more than three seconds and 200,000 items. The server that holds the
agent's channel asks for news of all its jobs once a second, in one request, and writes the progress of a job every two
seconds at most. `connected` is false if the agent has not reported for 30 seconds.

**Access.** Starting needs the permissions of the same change in a single request. Whoever has `file.read` at the
instance sees its jobs, as does the person or token that started one, and cancelling needs `file.write`. The paths and
the message of a job that involves a protected path are shown only to its author. The author's access, holds,
governance, and protected paths are checked again every five seconds. If any of them no longer allows the change, the
job is cancelled with the code of that refusal. The agent puts nothing in place unless such a check succeeded within
the last 30 seconds, so a job waits while the control plane is unreachable. Erasing is the exception, because the
deletion has already taken effect.

**Interruptions.** The agent records a job before it accepts it, and each step before it takes it.

| Interruption | Outcome |
| --- | --- |
| The server stops | Another server, or the same one later, asks the agent how the job went |
| The connection is lost | The job goes on up to the point where it needs consent, and a cancellation is delivered when the agent returns |
| The agent stops while preparing | The next start deletes the remains and begins again |
| The agent stops while placing | A copy, archive, or fetched file is recognised as complete or is made again. Items taken away by a deletion are put back, and the deletion begins again. An extraction fails with `outcome_unknown` and `partial`, and is never repeated |
| The agent stops while erasing | Erasing continues |
| The agent has lost its record | The job fails with `not_started` if the agent had never accepted it, and otherwise with `outcome_unknown` |
| The agent never returns or is revoked | The job fails with `outcome_unknown` |
| The instance is removed or moves to another machine | The job fails with `session_ended` |

A job that has not finished after 24 hours ends with `file_job_expired`.

**Coordination.** Only `placing` and `restoring` hold the instance, as [Files](#files) describes for every change, and a
job waits for its turn instead of failing with `instance_busy`. A new job is refused while the instance moves or
receives an import, and a running one fails when it would have to put something in place then. Items that have to be put
back wait for the move or import to end.

**History.** `GET /file-jobs` lists jobs, newest first, and filters by application or group (`scopeId`), by group with
its included members (`groupId`), environment, agent, instance, action, and state. Records are deleted 30 days after the
job ended. The audit log keeps its entries independently. There is no request that starts a job on several instances,
because paths differ between them.

The address of a fetch can contain a token. Only its scheme and host are stored as `source`. The agent needs the whole
address to begin again after a restart, so it keeps it in the job's record, which only the agent's account can read, and
deletes it when the job ends.

## Managed files

A change to a file of the active release reaches the application without a draft, a release, or a deployment. It must
not become a way around the rules that apply to those, so:

- A request fails with `path_managed` unless it sets `managed`, which clients should do only after telling the person
  what it means.
- The person needs `config.write` as well as `file.write`.
- The request fails with `approval_required` if the deployment policy, or a publication policy that covers the path,
  asks for an approval. Copying, moving, deleting, or unpacking can affect files that the request does not name, so
  every publication policy counts for them, whatever its path pattern. An approval cannot be given for a live change.
  The way forward is to publish the change and deploy it.
- The file is reported as drifted at once. The next deployment backs it up and replaces it, as `deployment-integrity.md`
  describes.

In a workspace without policies, `managed` and the two permissions are all that is needed.

## Auditing

Records are written before the effect they describe, and the request fails with `audit_unavailable` if that is not
possible. Each one names the person, the instance, and the session or transfer.

| Action | Recorded |
| --- | --- |
| `console.opened`, `console.closed` | Around a stream. The second has the reason |
| `console.history_read` | Before output is returned, with whether it was a search. The search text is not recorded |
| `console.command_sent` | Before the agent receives the command. The text is never recorded, because it may hold a secret |
| `file.read`, `file.downloaded` | Before content is returned, with the path, size, and whether it was rendered |
| `file.searched` | Before results of a search are returned, with the root path, whether content was searched, the filters used, whether they were expressions, the limits, those that were reached, and the number of matches. The search text is not recorded |
| `file.cancel_requested` | When somebody cancels a file job |
| `file.change_requested` | Before the agent receives a change, with its paths and the policies that allowed it. For an upload as a transfer, when it begins. For a fetch, the source is recorded only as its scheme and host, never its path or query |
| `file.written`, `file.uploaded`, `file.folder_created`, `file.moved`, `file.deleted`, `file.compressed`, `file.extracted`, `file.copied`, `file.fetched`, `file.mode_changed` | After the change |

Records about a [file job](#file-jobs) have its ID as `sessionId` and `background` set. The record of its end names the
person who started it, and has `partial` set if some of an unsuccessful change remains.

A change whose connection was lost leaves the request without a result. The agent journals every change it makes as
`instance.file_changed` with the same session, so the outcome reaches the log once it reconnects. Listings are recorded
only when they are refused.

## Proxies

A proxy can cut a request on which the server sends nothing for some time.

| Request | Behaviour |
| --- | --- |
| Console stream, usage stream | A comment every 15 seconds without other output |
| Workspace events | A comment every 5 seconds without other output |
| Text, folder, move, and mode changes | Answer within 1 minute |
| Search | Bounded by `RUNTIME_SEARCH_SECONDS_MAXIMUM`, at most 60 seconds |
| File jobs | Answer within 15 seconds. Clients poll for the result |
| The deprecated requests to delete, copy, compress, extract, and fetch, and the one-request upload of older agents | Silent until finished, for up to 6 hours |
| Storage check | Silent for up to 4 minutes |
| Storage acceptance | Silent for up to 30 minutes |
| Backups, restores, and transfers | Asynchronous operations that clients poll |
| Audit and access exports | Streamed |

A cut closes the session, which cancels the machine's work. Use a connection without the proxy for work that takes
longer than it waits, and check the folder before repeating a change. A folder download needs none of this, because it
is a transfer.

## Browser clients

Everything goes through the public API below `/api/v1/workspaces/{workspaceId}/instances/{instanceId}`. A browser never
connects to an agent.

**Authentication.** Requests carry the session cookie, or an API token in the `Authorization` header. **No credential
ever appears in a URL,** where proxies and browser histories would keep it. `EventSource` sends the cookie to the same
origin, so the dashboard needs no ticket or token exchange. It cannot send an `Authorization` header, so a client with a
token reads the stream with `fetch`. Requests that change something need the `Origin` header, which browsers add.

**Following output.** `GET /console/stream` answers with server-sent events:

| Event | Data | Meaning |
| --- | --- | --- |
| `output` | `ConsoleOutput` | Lines, oldest first. The event's `id` is the position to continue from |
| `end` | `SessionEnd` | The reason the stream ends, as a `code` and a `message`. Nothing follows |

A comment arrives every 15 seconds while there is no output. A client should reconnect if it receives nothing for about
45 seconds.

- The stream starts with the last `tail` lines, 200 unless the request says otherwise.
- `EventSource` reconnects by itself after a connection is lost and sends the last `id` as `Last-Event-ID`, which takes
  precedence over `tail`. The same happens after an `end` event, so close the source when one arrives and decide from
  its code. After `session_lost`, `server_stopping`, `agent_unreachable`, or `session_ended` from the 12-hour limit,
  open it again with an increasing delay. After `forbidden`, `unauthenticated`, or `not_found`, do not.
- `EventSource` hides the response of a request that is refused before it begins. To show the reason, request
  `GET /console/history?limit=1`, which needs the same permission.
- Page back with `GET /console/history?before=<position of the first line>` while `earlier` is true.
- Treat `text` as hostile. It may contain markup and terminal sequences. Insert it as text, never as HTML, and let a
  terminal emulator interpret only colours. Links that it suggests are not trustworthy.

**Sending a command.** `POST /console/commands` answers `204` once the application's input has accepted the line. Its
effect, if any, appears in the stream.

**Files.** The other endpoints are ordinary requests that answer with JSON. A remote fetch is `POST /files/fetch` with
an address and destination, and reports the result as a change. Begin an upload or a download with
`POST /files/transfers`. For a download, wait until the transfer has a `partSize`, and then link to its content on the
same origin. It is always an attachment, so a file is never displayed on Runtime's origin. If an agent is too old, the
request fails with `transfer_unsupported`. Then link to `GET /files/content?path=…` instead, and upload with a `PUT` to
the same address, with the file as its body and `application/octet-stream` as its type. Add `digest` where the client
can calculate one.

**Errors that clients should handle:**

| Code | Status | Meaning |
| --- | --- | --- |
| `agent_unreachable` | 503 | The agent has no session channel at the moment. It opens one again by itself |
| `channel_elsewhere` | 503 | Another server holds the channel and has no address. See [several servers](#several-servers) |
| `session_lost` | 503 | The connection failed. A change may have been made, so check before repeating it |
| `instance_busy` | 409 | A deployment or another change holds the instance. Trying again later may succeed |
| `instance_moving` | 409 | A relocation has quiesced the instance for its final incremental pass, or the files of a new clone are still being copied. Try again after the migration finishes or is cancelled |
| `instance_unplaced`, `not_deployed`, `instance_stopped` | 409 | There is nothing to connect to yet, or the application is not running |
| `unsupported` | 409 | The instance's provider cannot do this |
| `path_managed` | 409 | Explain what `managed` means, then ask |
| `approval_required` | 403 | A policy forbids changing this file directly |
| `file_exists`, `file_changed` | 409 | Ask before replacing the file, or check what changed before repeating a copy or search |
| `mode_invalid` | 422 | The requested mode is not between `000` and `777` |
| `path_protected` | 403 | A template or a protected policy covers this path |
| `secret_protected` | 403 | The file may contain secrets, and the person may not reveal them |
| `url_invalid`, `url_scheme`, `url_credentials` | 422 | The address is malformed, is not HTTP or HTTPS, or contains a user or password |
| `address_forbidden` | 422 | The address is private, local, reserved, or mapped |
| `redirect_limit` | 422 | The source redirects more than five times |
| `fetch_failed` | 502 | The source refused the request, answered with an error, or could not be reached |
| `fetch_timeout` | 504 | The source did not answer, or stopped sending, within its time limit |
| `session_limit` | 429 | Too many sessions are open |

## SFTP

People and their ordinary SSH file clients may work with live files and volumes over SFTP, using Runtime identities,
personal SSH keys, and the same permissions, managed-file rules, and audit records as the browser. SFTP is disabled by
default and is never used inside Runtime. [sftp.md](sftp.md) defines its listener, sign-in, path namespace, supported
operations, rechecks, limits, and records.

## Several servers

An agent's channel is held by one server, and a request can arrive at any of them. Give each server
`RUNTIME_REPLICA_URL`, the HTTP or HTTPS address at which the other servers can reach that particular server, and the
one that received the request forwards the session. Without it, sessions work only through the server that holds the
channel, and others answer `channel_elsewhere`. An installation with one server does not need it.

The server that received the request still checks the person's access and writes the audit records. The two servers
prove themselves with keys derived from the installation's master keys, and each proof is valid once and for 30 seconds.
The content between them is not encrypted by Runtime, so use an HTTPS address unless the network between them is
trusted. `/replica/v1/sessions` does not have to be reachable from anywhere else.
