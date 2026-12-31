# Instance Sessions

People read an application's console, send commands to it, and work with its live files through sessions. A session is
one person's access to one instance, of one kind, for a limited time. It is not an operation: nothing is retried after a
failure, and losing one never affects a deployment. The channel that carries sessions to an agent is defined in
`agent-protocol.md`.

## Annotated Contents

- [Access](#access) - **Mandatory:** Permissions, what ends a session, and limits.
- [Console](#console) - **Mandatory:** Recording, retention, streaming, and commands.
- [Files](#files) - **Mandatory:** Paths, protected content, changes, and archives.
- [Managed files](#managed-files) - **Mandatory:** What a change to a file of the active release requires.
- [Auditing](#auditing) - **Mandatory:** What is recorded, and when.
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

A caller who holds `policy.manage` at the instance's application and environment is exempt from the protected paths of
the instance as well. That permission is administrative: it does not come with `operator`, `developer`, `viewer`, or
the instance permissions that a group grants to what it includes. Being exempt from a protected path does not reveal a
file that may hold secrets; `secret.reveal` is still required for rendered files.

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
  `lost` says that some of it had already been deleted.
- **Floods.** The agent records 1 MiB for each second and up to 4 MiB in one burst. It counts the lines beyond that
  and stores the count in their place as `dropped`. A line longer than 8 KiB is stored in parts.
- **Rotation.** Docker keeps at most 200 MB of output for a container and deletes the older half when it is full. If an
  application writes that much faster than the agent can read it, lines disappear before the agent sees them, and
  nothing counts them.
- **Secrets.** An application can print anything, including its secrets, and Runtime does not try to hide them. Grant
  `console.read` only to people who may see what the application knows.

A command is one line of at most 4,096 bytes, written to the application's standard input. If the response is lost, the
application may or may not have received the command, so nothing repeats it automatically.

## Files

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
- **Search.** A search walks a folder and returns entries that match at least one filter: a substring of the name, a
  substring of a line of a regular file's content, the kind (`file` or `folder`), size bounds, modification time
  bounds, and whether the entry is managed, rendered, or drifted. Text filters ignore letter case. Content search
  examines at most the first 1 MiB of each file and returns up to three matching lines per file; a larger file is
  searched only in that prefix. The search is bounded to 5,000 entries visited, 200 results (50 by default), 32 MiB of
  content read in total, and 10 seconds. When one of these bounds stops it before the whole folder was examined, it
  returns what it found with `truncated`, and `scanned` and `skipped` say how much was examined and left out. Entries
  that vanish while it runs are ignored. It never follows links and never reads links or special files. Without
  `secret.reveal`, a file that may hold a secret is not searched for content and cannot match a content filter; name
  and metadata filters still see its listing details, with `rendered` set. Cancelling the request or ending the session
  stops the search on the agent and returns no results.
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

A protected path is data that delegated users cannot read or change even though they hold `file.read` or `file.write`.
Two sources add rules, and all of them apply together. The most restrictive outcome always wins: if any rule covers a
path, delegated callers are refused.

- **Template rules.** They come from the template version that the instance's application pins in its effective
  configuration at the time of the request. A template may list explicit `protected` patterns in its definition; see
  `application-templates.md`. Its workload `settings` paths and its declared volumes are protected as well, because
  those are the data paths it operates on. A template rule applies while the pin is effective. Changing the pin in a
  draft changes template protection only when the draft is published; it never changes administrator rules.
- **Administrator rules.** These belong to the workspace root, a group, an application, or one instance. A scope rule
  reaches what lives beneath it and instances included in its groups. They are stored apart from configuration and
  templates, so editing a template version or a configuration draft cannot remove or weaken one. They apply to every
  instance and volume beneath or included in their target as well as to live files until they are deleted.

A rule names the live directory (volume empty), every place (`*`), or one volume by name. Its path is relative and uses
forward slashes. An empty path or `.` protects the whole place. In one path segment, `*` matches any run of characters,
including a leading dot, and `?` matches one character. `**`, character classes, braces, escapes, absolute paths, `..`,
empty segments, backslashes, control characters, trailing dots or spaces, and the reserved `.runtime` name are refused.
A rule protects its path and everything beneath it. Matching folds letter case, Unicode normalization form, and
backslash separators, so a case or Unicode alias, or a Windows separator, cannot reach protected data by another
spelling.

Every file operation enforces protection: listing and stat, text reads, downloads, uploads and writes, folder creation,
moves, deletions, copies, mode changes, compression, extraction, and search, including the same operations through
file transfers and SFTP. A request that names a protected path, or a folder that contains one where the operation would
read or replace its contents, fails with `path_protected` (403). The error names the path and the source of the rule in
its message and details; it never contains file content or a secret value.

- **Listings** of a folder omit protected entries for a delegated caller and never descend into a protected folder.
  An exempt caller sees them with `protected` set.
- **Search** omits protected entries and counts them as skipped. A search rooted at a protected path is refused.
- **Copy, move, delete, compression and extraction** refuse a protected source, target, or folder containing protected
  data as a whole, leaving no partial archive, copy, or extraction behind. Extraction also refuses an archive whose
  members would land on a protected path.
- **Managed files** still follow `managed` and governance rules. Protection is an additional restriction, not a
  replacement: a delegated caller without exemption cannot change a protected managed file through `managed`, while an
  exempt administrator still follows the managed-file and policy rules.
- **Secrets.** Protection and `secret.reveal` both apply, so the stricter result is taken. A protected rendered file
  is refused for a delegated caller for either reason, and an exempt caller still needs `secret.reveal` to read it.

The server resolves the effective rules from effective configuration and administrator records and enforces them before
sending a file request to an agent. The agent repeats the check with the rules carried in the session, so an older or
bypassed server check cannot open the path. The agent never follows links and refuses to create them, so a symlink
cannot expose a protected path. A hard link that the application itself creates inside its directory is
indistinguishable from another file name by path checks; Runtime's file APIs never create hard links. The console is
not a file API: a console command is executed by the application process, which can already read its own files.
`console.write` therefore remains a privileged permission, and protection cannot limit what an application does to its
own data. Deployments, promotions, installations, upgrades, backups, restores, relocation, and system reconciliation
operate as Runtime rather than through a person's file session and are not blocked; a backup can therefore contain
protected data, and `backup.read` or `backup.restore` grants access to it.

Administrator rules are managed through `GET`, `POST`, and `DELETE /protected-paths`, the CLI's
`runtime protection list|create|delete|effective`, and the instance files screen in the dashboard. Creating or
deleting one needs `policy.manage` at its target, is recorded in the audit log as `protection.created` or
`protection.deleted` with an event of the same type, and can require approval through an `administration` policy as
described in `change-governance.md`. `GET /instances/{instanceId}/protected-paths` lists the template and
administrator rules that apply to an instance so the dashboard can show them. A change takes effect for new requests
immediately; a transfer already in progress is rechecked and ends with `path_protected` when its author is no longer
allowed.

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
| `file.searched` | Before results of a search are returned, with the root path, whether content was searched, the filters used, the limit, and the number of matches. The search text is not recorded |
| `file.change_requested` | Before the agent receives a change, with its paths and the policies that allowed it. For an upload as a transfer, when it begins. For a fetch, the source is recorded only as its scheme and host, never its path or query |
| `file.written`, `file.uploaded`, `file.folder_created`, `file.moved`, `file.deleted`, `file.compressed`, `file.extracted`, `file.copied`, `file.fetched`, `file.mode_changed` | After the change |

A change whose connection was lost leaves the request without a result. The agent journals every change it makes as
`instance.file_changed` with the same session, so the outcome reaches the log once it reconnects. Listings are recorded
only when they are refused.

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
| `instance_moving` | 409 | A relocation has quiesced the instance for its final incremental pass. Try again after the move finishes or is cancelled |
| `instance_unplaced`, `not_deployed`, `instance_stopped` | 409 | There is nothing to connect to yet, or the application is not running |
| `unsupported` | 409 | The instance's provider cannot do this |
| `path_managed` | 409 | Explain what `managed` means, then ask |
| `approval_required` | 403 | A policy forbids changing this file directly |
| `file_exists`, `file_changed` | 409 | Ask before replacing the file, or check what changed before repeating a copy or search |
| `mode_invalid` | 422 | The requested mode is not between `000` and `777` |
| `path_protected` | 403 | A template or administrator rule protects this path |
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
