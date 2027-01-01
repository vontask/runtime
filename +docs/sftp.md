# SFTP

SFTP lets people use ordinary SSH file clients and scripts with a Runtime account. It is an interface for people and
their tools only. Runtime's servers, agents, and transfers never use it, and nothing else in Runtime requires it to be
enabled. The gateway lives in the control plane and routes every operation through the same file sessions, permissions,
managed-file rules, ownership checks, and audit records as the browser file API. Agents still accept no inbound
connections.

## Annotated Contents

- [Enabling](#enabling) - **Mandatory:** Listener, host key, limits, and failure behaviour.
- [Sign-in](#sign-in) - **Mandatory:** Accounts, passwords, personal SSH keys, second factors, and revocation.
- [Namespace](#namespace) - **Mandatory:** Workspaces, instances, live files, and volumes.
- [Operations](#operations) - **Mandatory:** What is supported, what is refused, and how writes are placed.
- [Permissions and rules](#permissions-and-rules) - **Mandatory:** Each check, repeated when it matters.
- [Auditing](#auditing) - **Mandatory:** Sign-ins, reads, writes, and refusals.
- [Limits](#limits) - **Mandatory:** Connections, handshakes, channels, and open files.
- [Several servers](#several-servers) - **Mandatory:** Replicas and the session channel.

## Enabling

SFTP is disabled unless the operator sets `RUNTIME_SFTP_LISTEN` to a TCP address such as `127.0.0.1:2022`. Enabling it
requires `RUNTIME_SFTP_HOST_KEY_FILE`, an unencrypted OpenSSH private key. The server refuses to start when the key file
is missing, is a link or other non-regular file, is readable by another account on Unix, uses DSA or RSA below 2048
bits, uses an ECDSA curve below P-256, is a certificate, or is encrypted. Ed25519, ECDSA P-256 or stronger, and RSA with
at least 2048 bits are accepted. A listener address must include a numeric port between 0 and 65535.

The host key is read once at start. Changing it requires a restart. The server does not offer password change, shells,
port forwarding, or agent forwarding; only the SFTP subsystem is accepted on an SSH session channel.

Core features work identically while SFTP is disabled. A server without `RUNTIME_SFTP_LISTEN` opens no SFTP socket.

## Sign-in

The SSH username is the account's full email address, in the same form as sign-in. Two methods are accepted:

- **Password.** The account's Runtime password, checked with the same Argon2id verification and the same per-account
  and per-source budgets as sign-in over HTTP. An account with a confirmed second factor cannot use password
  authentication for SFTP; the correct password is refused with `second_factor_required` and the person uses an SSH
  key. Passwords and other credentials never appear in URLs.
- **Personal SSH key.** One key enrolled on the account through `/me/ssh-keys`. The key proves possession with the SSH
  protocol's signature; the gateway looks up the key by the account's email and SHA-256 fingerprint. `last_used_at` is
  recorded at most once every five minutes.

`GET /me/ssh-keys` lists the signed-in user's keys. `POST /me/ssh-keys` adds one and `DELETE /me/ssh-keys/{sshKeyId}`
removes one. Managing keys requires a signed-in user session, never an API token, and adding or removing a key
requires a sign-in less than 15 minutes old, as changing any other sign-in method does. Both changes are audited as
`ssh_key.created` and `ssh_key.deleted`. An account may hold 20 keys. A key has a name, an optional future expiry, and
one OpenSSH public key line of at most 8 KiB. Options, certificates, DSA keys, Ed25519-sk variants, RSA below 2048
bits, and ECDSA below P-256 are refused. The stored form is canonical and omits options; the comment is kept up to 100
printable characters. The same public key may be enrolled once per account, and different accounts may each enrol it
independently.

A key's expiry is enforced at sign-in and on every later operation. Deleting a key, changing the password, or confirming
a second factor on an account signed in by password makes the affected credential invalid at once. An open SSH
connection is not trusted for the rest of its life: every operation repeats authentication and the permission check, and
a session already in progress is rechecked every five seconds as `instance-sessions.md` describes. Revoking a key,
expiring it, removing a grant, losing workspace membership, or moving or removing the instance therefore ends what that
credential may do, including while a connection stays open. A disconnected session is never resumed.

The dashboard's account security page and `runtime account ssh-keys`, `add-ssh-key`, and `remove-ssh-key` manage
personal keys through the same API.

## Namespace

Every SFTP path is absolute and rooted in a virtual filesystem:

```text
/
  workspaces/
    <workspace-slug>/
      instances/
        <instance-uuid>/
          live/<path>
          volumes/<volume-name>/<path>
```

`/`, `/workspaces`, `/workspaces/<slug>`, `/workspaces/<slug>/instances`,
`/workspaces/<slug>/instances/<instance-uuid>`, and its `volumes` directory are virtual directories. They are
read-only and appear only when the person has `file.read` where that would let them list the same thing through the
API. `/workspaces` lists only workspaces in which the caller has `file.read` at some scope, and the `instances`
directory lists instances the caller can read through direct, group, or instance grants. `volumes` lists the volumes
declared by the instance's desired release.

`live/` is the instance's live directory; `volumes/<name>/` is the directory of one of its volumes. Paths below either
are relative to it and use forward slashes, as in `instance-sessions.md`. Paths containing `.` or `..` are refused, and
the agent resolves the remaining path one component at a time without following links. A link that appears in a listing
can be neither read nor followed, and creating links is refused. A move between the live directory and a volume, or
between two instances, is refused; each is a different filesystem tree.

A volume path also requires the agent's `volumes.files` capability, as a browser request for a volume does. Nothing in
a volume belongs to the active release, so managed-file rules do not apply there.

## Operations

Supported operations are:

| SFTP operation | Effect |
| --- | --- |
| list, stat | List a virtual directory or a file or folder in the live directory or a volume |
| read | Stream a file's content; rendered files need `secret.reveal` |
| write | Replace a whole file through an atomic upload |
| mkdir | Create a folder |
| rename, posix-rename | Move or rename within the same live directory or the same volume |
| remove | Delete a file, never a folder |
| rmdir | Delete an empty folder |

A write is staged in a private temporary file on the server while the SFTP handle is open. Closing the handle
uploads the staged content through the ordinary file-session write path, which stages it again on the agent and places
it atomically with the operation lock, ownership checks, governance checks, and `expected`/digest handling of that
path. The SFTP write is never a partial in-place edit: replacing an existing file replaces its whole content, and the
request is refused with `path_managed` if the active release owns it. A connection that drops or a transfer that ends
with an error discards the temporary file and leaves the instance untouched. `O_EXCL` keeps the ordinary refusal when
the target exists. Append mode and read-write handles are refused.

Unsupported operations are refused clearly rather than ignored: `setstat` (chmod, chown, touch, truncate), symlinks,
hard links, readlink, `statvfs`, read-write handles, and append mode. A reader that seeks backwards in a file starts a
new read session. Reads are one pass, so a file that changes while read can end with `file_changed`, as over the API.

## Permissions and rules

The gateway uses the caller's Runtime identity and holds no grants of its own. Every operation checks:

- **Authentication.** The password hash or personal key that opened the SSH connection is still present and valid,
  the account still exists, and a key has not expired.
- **Permission.** `file.read` is needed for listing, stat, and reading; `file.write` is needed for writing, mkdir,
  rename, remove, and rmdir. These permissions come from the same grants at the application, environment, instance,
  or group as the browser API, including instance-limited grants and pending included access. No permission implies
  another.
- **Protected paths.** Template and administrator protections described in `instance-sessions.md#protected-paths`
  apply to SFTP through the same file sessions and translations. A protected path is refused with permission denied
  and the Runtime error code, listings omit protected entries for delegated callers, and an administrator with
  `policy.manage` at the application and environment is exempt.
- **Rendered and managed files.** Reading a rendered file requires `secret.reveal` in addition to `file.read`, just as
  downloading it does. SFTP never sets the `managed` flag, so a file owned by the active release cannot be written,
  moved, deleted, or used as a target through SFTP. Those changes remain the work of a release or of an explicit
  managed edit with `config.write` and governance. Policies, approval requirements, and drift handling therefore stay
  in force.
- **Placement and volume.** The instance must exist and be placed on an agent; a volume must be declared and its agent
  must support `volumes.files`. The session layer repeats this check on the agent and closes a stream when the instance
  moves, is removed, or loses its placement.
- **Instance state.** An operation that the agent refuses, such as a change during a move or an instance that is not
  deployed, returns that refusal through SFTP as a failure with the Runtime error code in the message.

## Auditing

Sign-in attempts are recorded at the installation level: `sftp.authenticated` names the account, method, and address,
and `sftp.authentication_failed` names the attempted method and the reason code (`credentials_rejected`,
`second_factor_required`, `rate_limited`, `unauthenticated`). Passwords, private keys, and file content are never
recorded. Runtime records up to 100 refused attempts from one source in 15 minutes; later ones are still refused, but
leave no record, because anyone who reaches the port could otherwise fill the audit log.

Every read is recorded as `file.downloaded` before content is returned, and every change as `file.change_requested`
before the agent receives it and as `file.uploaded`, `file.folder_created`, `file.moved`, or `file.deleted` afterwards.
Each record carries the person, workspace, instance, a session ID, the path, and `"transport":"sftp"`. Volume records
name the volume. An operation whose audit record cannot be written fails with `audit_unavailable` and has no effect.

## Limits

The gateway applies bounded defaults to each server process:

| Bound | Default |
| --- | --- |
| Connections in total | 64 |
| Connections for one account | 8 |
| Handshakes in progress at once | 16 |
| Handshake time | 20 seconds |
| Open channels on one SSH connection | 8 |
| Open files and directory listings on one SSH connection | 32 |

Only the SFTP subsystem is accepted. A connection or channel beyond a limit is refused before it can reach files or an
agent, and an idle handshake is closed when its time expires. Runtime enforces the same per-person session limit and
agent limits as for browser sessions; an operation beyond them fails with `session_limit`. The limits above are
process-wide for the server that owns the SSH connection and are not configurable through environment variables in
this version.

## Several servers

SFTP runs on every server that enables it. An operation goes through the same session channel and replica forwarding as
a browser file session, so an agent connected to another server is reached through that server when
`RUNTIME_REPLICA_URL` is set, and otherwise fails with `channel_elsewhere`. The server that accepted the SFTP
connection checks permissions and writes the audit records. An installation with one server needs no replica address.
