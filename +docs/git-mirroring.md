# Git Mirroring

A workspace can copy its published configuration to a private Git repository. The copy lives outside the installation, so
a workspace can be rebuilt from it after the database and its backups are lost. PostgreSQL stays the only source of
configuration: a commit that somebody else adds to the repository never changes anything in Runtime.

A mirror supplements the backups of the database and does not replace them. It holds no secret values, no assets, no
people, and no running state, as [What is copied](#what-is-copied) lists.

## Annotated Contents

- [Mirror and repository](#mirror-and-repository) - **Mandatory:** Addresses, credentials, host keys, and permitted networks.
- [What is copied](#what-is-copied) - **Mandatory:** Content, references, and everything that stays out of the repository.
- [Withheld credentials](#withheld-credentials) - **Mandatory:** Detection before content leaves, and content somebody allowed.
- [Commits](#commits) - **Mandatory:** One commit for each revision, and changes that publish none.
- [Repository layout](#repository-layout) - **Mandatory:** The versioned format, its files, and encoded names.
- [Copying](#copying) - **Mandatory:** Leases, batches, retries, and the independence of publication.
- [Divergence](#divergence) - **Mandatory:** What happens when the branch does not end as expected. Never a forced push.
- [Status](#status) - **Mandatory:** States, lag, and failure codes.
- [Recovery](#recovery) - **Mandatory:** Rebuilding a workspace, what has to be supplied, and the draft at the end.
- [Permissions and records](#permissions-and-records) - **Mandatory:** Who may do what, policies, audit, events, and metrics.

## Mirror and repository

A workspace has at most one mirror, which names one repository and one branch. Nothing else may write to that branch.
Workspaces never share a branch, because its first commit binds it to one of them.

| Address | Credential | Verification of the host |
| --- | --- | --- |
| `https://host/path` | A `token` with a user name | TLS certificate |
| `ssh://user@host:port/path` or `user@host:path` | An `ssh_key` | One of the stored host keys |

- **Generated keys.** When an SSH credential comes without a private key, Runtime generates an Ed25519 key and returns
  only its public half. Add it to the repository as a deploy key that may write. This is the preferred credential,
  because it opens one repository and its private half never leaves the installation.
- **Host keys.** An SSH host is accepted only with a key that was stored with the mirror. `POST /mirror/host-keys` asks a
  host for its keys so that a person can compare their fingerprints with those the host publishes. Runtime never
  trusts a key because it saw it first. A different key fails with `host_key_mismatch`.
- **Addresses.** The rules are those of [audit destinations](audit-log.md#endpoints-and-storage-addresses), including
  `RUNTIME_DELIVERY_NETWORKS`. They apply to the address that is dialled, for HTTPS and SSH alike. Redirects are not
  followed and no proxy is used. An HTTPS address has no user, query, or fragment.
- **Storage.** The credential is encrypted under the master key as a holding of the [key ring](key-rotation.md). It is
  never returned, logged, or part of an error. Whatever a host answers is reduced to a code, since its text can quote a
  credential or an address.
- **Another address.** Runtime discards a stored token when the address changes, because it would otherwise reach a host
  for which it was never meant. Without a new token in the same request, the mirror waits as `credential_required` and
  connects to nobody. An SSH key stays when both addresses use SSH, because it only signs and never leaves Runtime.
  Another host needs its own host keys.

Git runs inside the server process. There is no `git` program, no child process, and no working copy on disk, so a
credential cannot appear in an argument, an environment variable, or a file.

## What is copied

| Content | In the repository |
| --- | --- |
| Groups and applications with their homes, names, slugs, and IDs | Yes |
| Environments | Yes |
| Files, patches, exclusions, variables, and workloads, with selectors and mandatory flags | Yes, unless [withheld](#withheld-credentials) |
| Templates and their versions | Yes, unless withheld |
| Revisions with number, message, author, time, and moves | Yes, as commits |
| Secrets | ID, name, place, and version. Never a value or anything derived from one |
| Assets | ID, name, place, version, digest, and size. Never the content |
| Bindings of datastores | ID, name of the datastore, place, and names of the outputs. Never an endpoint or value |
| Drafts, proposals, and policies | No |
| Members, roles, grants, and tokens | No |
| Targets, instances, releases, deployments, backups, workflows, and schedules | No |
| What a group includes, and its rules | No, because inclusion never affects configuration |
| Files that agents found, rendered files, and the credentials of Runtime itself | No |

Everyone who can read the repository can read this configuration, whatever their permissions in Runtime are. Access to
the repository should therefore be as narrow as `config.read` for the whole workspace.

A group or an instance has no mirror of its own. What an application receives depends on every scope above it, so part of
a workspace could not be rebuilt alone.

## Withheld credentials

Before content enters a commit, the [shared detector](sensitive-values.md#detection) examines it with the detection
policies that apply at that time. This covers files, patches, literal variables, workloads, templates, and the message
of a revision. It also covers old revisions, which can hold a credential from before its variable became a secret.

A `likely` or `certain` finding withholds the whole entry. The repository then lists the entry with its place, kind, and
path, and with the reason `credential`, but without the content, its size, or its digest. A short value could be guessed
from a digest. Removing only the credential would leave a file that looks complete and is not.

Somebody may have [allowed](sensitive-values.md#content-that-people-enter) such content in Runtime. That decision was
made for the people who read configuration there, so the mirror withholds the content as `allowed_credential`.
`includeAllowed` extends the decision to the repository and needs `secret.declassify`. Turning it off again affects later
commits only. Content that a detection rule calls `ordinary` is not a finding and is always copied.

`GET /mirror/withheld` lists what the newest commit leaves out. A recovery cannot restore this content, so the workspace
needs another copy of it or should turn the values into secrets. Detection has [known gaps](sensitive-values.md#limits),
which is one more reason to keep the repository private.

## Commits

Each revision becomes one commit, in the order of publication, on one branch without merges. The tree of a commit is the
complete configuration at that revision and not only what it changed. Any commit can therefore be recovered by itself,
and `git log` on a directory shows the history of a scope.

- **Author and time** are those of the revision. The address of the author is made from their ID and ends in
  `@users.runtime.invalid`, so no email address leaves Runtime. The committer is always `Vontask Runtime`.
- **The message** is that of the revision, followed by trailers for programs:

  ```text
  Lower the view distance in production

  Runtime-Workspace: 0192f1c4-7d1e-7b53-9f0e-2f6f1f0f3a10
  Runtime-Revision: 42
  Runtime-Commit: revision
  ```

- **Changes without a revision,** such as a new name, an environment, or a secret version, have no number. They follow
  within 15 minutes as a commit with `Runtime-Commit: state`, which repeats the latest revision number.
- **Names in older commits.** Runtime keeps the history of homes and not of names, as
  [Scopes](domain-model.md#scopes) explains. When history is copied for the first time, each commit therefore has the
  homes of its revision with the names and slugs of today. It leaves out scopes and environments that were created later.

## Repository layout

`mirror.json` names the `format`, a number that changes when an older reader could misinterpret the files. A reader
refuses a format that it does not know with `format_unsupported`, and ignores members that it does not know. All JSON is
UTF-8 with sorted members and two spaces of indentation, so that equal configuration always gives equal bytes.

```text
mirror.json                     format, workspace, and the revision with its author, time, and move
README.md                       an explanation for people who find the repository
.gitattributes                  keeps Git from converting line endings
environments.json               every environment
secrets.json                    references to secrets
assets.json                     references to assets
datastores.json                 references to datastore bindings
templates/<slug>/template.json  a template
templates/<slug>/<version>.json one version of it
scopes/                         the root of the workspace
  scope.json                    ID, kind, name, slug, and whether it is archived
  general/                      entries without an environment
    entries.json                every entry with its ID, kind, path, flags, selectors, and revision
    variables.json              literal variables and references to secrets
    workload.json
    files/<path>                files as they are
    patches/<path>.json
  environments/<slug>/          entries limited to one environment, arranged like general/
  children/<slug>/              groups and applications that live here, arranged like scopes/
```

- `entries.json` is authoritative. It names the file that holds the content of each entry, or the reason why the content
  is withheld.
- Selectors, templates, and secrets are referred to by ID, as in Runtime. The names beside an ID are for people.
- **Encoded names.** Git refuses some names and gives others a meaning. In a path segment that begins with `.git` in any
  case, or that Git could take for one on another filesystem, the first character is written as `%` and two hexadecimal
  digits. A `%` is always written as `%25`. Everything else is unchanged.
- **Collisions.** Some filesystems treat two paths as one, for example if they differ only in case. The content of the
  second is then stored as `content/<id>` beside the entries, and `entries.json` names it.
- **Order.** Members keep the order that they have in Runtime inside patches, workloads, and templates, because it can
  matter there.
- Deleted scopes appear in no commit, and neither does anything beneath them. An archived scope is copied with its
  entries and marked.

## Copying

Publication does not know about mirrors. It writes nothing for them, waits for nothing, and succeeds while a repository
is unreachable. A worker in every server looks for mirrors whose workspace has newer revisions, or whose last check is 15
minutes old, and claims one under a lease.

1. Read the end of the branch and compare it with the expected commit. Anything else is a [divergence](#divergence).
2. Build the missing commits from the database, in batches of at most 100 revisions or 64 MiB. Runtime downloads the
   last commit of the branch and never the history before it.
3. Store the hash that the branch will have, then push. The push names the commit it replaces, and the host refuses it if
   another one is there. A server that has lost its lease can therefore not overwrite anything.
4. Record the revision and commit as confirmed.

If a response is lost after step 3, the next attempt finds the stored hash at the end of the branch and records it
without pushing again.

A failed attempt is repeated after a delay that grows from 30 seconds to one hour, for as long as the mirror is enabled.
Nothing is lost meanwhile, because the revisions stay in the database. `POST /mirror/sync` ends the delay. One slow
repository occupies one of the four mirrors that a server copies at the same time.

Deleting the branch or the repository loses nothing either. When the branch does not exist, Runtime writes the whole
history again, whether or not it had been there before.

## Divergence

**Runtime never forces a push.** If the branch ends with a commit that Runtime neither confirmed nor was about to push,
the mirror becomes `diverged` and waits for a person. Publication continues, and the lag grows visibly. Runtime looks at
the branch again every 15 minutes and after `POST /mirror/sync`, and continues by itself once the branch ends with the
expected commit again.

| Code | Meaning | Can be accepted |
| --- | --- | --- |
| `foreign_commits` | Somebody added commits on top of the mirror | Yes |
| `history_rewritten` | The expected commit is not among the last 1,000 of the branch | Yes |
| `revision_ahead` | The repository has revisions that the database lacks, as after restoring a backup of it | Yes |
| `other_workspace` | The branch mirrors another workspace | Only after a [recovery](#recovery) from it |
| `foreign_repository` | The branch holds something that is no mirror | No |

There are two ways on:

- **Accept it.** `POST /mirror/accept` names the commit that the person has seen. The next commit has it as its parent
  and restores the content of Runtime. Foreign commits remain in the history, where they can still be read. If the branch
  has moved since, the request fails with `mirror_moved`.
- **Choose another branch** or repository. Runtime writes the whole history there and leaves the old branch alone.

With `revision_ahead`, look at the repository first. It may hold revisions that were lost with the database, and their
numbers will be used again.

## Status

`GET /mirror` returns the latest published and the latest mirrored revision, how many are missing, since when, the
commit, the latest failure, and the time of the next attempt.

| State | Meaning |
| --- | --- |
| `disabled` | Nothing is copied |
| `pending` | Revisions wait to be copied |
| `current` | The repository has every revision |
| `failing` | The latest attempt failed, and another follows |
| `diverged` | A person has to decide |
| `credential_required` | The mirror was redirected and waits for the credential of its new address |

| Code | Cause |
| --- | --- |
| `address_forbidden`, `unreachable`, `timed_out`, `tls_failed`, `redirected` | The connection |
| `host_key_mismatch` | The SSH host identified itself with another key |
| `access_denied` | The host refused the credential, or the credential may not write |
| `repository_missing` | The host knows no such repository, or hides it from this credential |
| `push_refused` | The host refused the commits, for example because of a protected branch or a limit on size |
| `protocol_failed` | The answer of the host could not be understood |
| `credential_required` | The mirror has no credential for its address |
| `credential_unreadable` | The stored credential cannot be decrypted |
| `commit_missing` | The repository does not have the commit, or the host does not hand it out |
| `repository_too_large` | The repository is larger than Runtime downloads |
| `internal_error` | Something unexpected happened, and the log of the server has more about it |

`POST /mirror/test` checks the connection, the host key, the sign-in, and the permissions to read and write without
pushing anything. A rule that protects the branch shows only when Runtime pushes.

## Recovery

A recovery rebuilds the configuration of one commit in an empty workspace, usually in a new installation. Create the
workspace, then a disabled mirror with the address of the repository, and start the recovery there. By default it takes
the end of the branch, and `commit` selects an earlier state. The workspace must have no revision, group, application,
or template. Environments may exist and are matched by slug.

1. **Plan.** With `dryRun`, which is the default, Runtime reads and checks the whole commit and lists one item for each
   object. It changes nothing except for storing the plan. `execute` later carries out the same commit, even if the
   branch has moved.
2. **Structure.** Runtime creates environments, groups, applications, and templates as the person who asked for it.
   Everything receives a new ID, and references are translated.
3. **Supply.** The recovery is `waiting` until the secrets and assets with the status `missing` exist. Each item names
   the scope, environment, and name. A secret is recognised by its name at that place. An asset is recognised by its
   SHA-256 digest in the scope that held it, so that one upload serves everything which used it, and the exact file has
   to be uploaded again. An asset whose scope is not recovered is expected where the entry is.
4. **Draft.** `resume` translates the entries and writes them to an ordinary draft. Runtime never publishes it. Its
   review, validation, policies, and publication are those of every other draft, and the result is one new revision.

`resume` with `skipMissing` leaves out every entry that needs something missing. The draft may then not be valid until
somebody completes it. A failed recovery continues with `resume` too, and finds what it has already created. Cancelling
leaves that in place.

| In the repository | After recovery |
| --- | --- |
| Reference to a secret | A reference to the secret with that name. A fixed version becomes the newest version of the new secret, because version numbers begin again |
| Withheld literal variable | A reference to a secret named after the variable, which has to be supplied |
| Withheld file, patch, workload, or template | Left out and listed as `content`, to be added to the draft by hand |
| Content that was allowed and included | Allowed again if the person holds `secret.declassify`, and otherwise left out as `content` |
| Archived group or application | Left out and listed as skipped |
| Binding of a datastore | Listed as `datastore`. Register the datastore and bind it again |
| Earlier revisions | Not replayed. They stay readable in the repository |

Files from the repository are untrusted. Runtime checks paths, sizes, and formats as it does for a request, and compares
each file with the digest in `entries.json`. A commit that somebody edited by hand fails with `mirror_invalid`, which
names the file. The digests detect mistakes and not an attacker, who could change them as well. The review of the draft is
the safeguard against that.

After the recovery the same branch can be continued: enable the mirror and accept the divergence. The next commit names
the new workspace, whose revision numbers begin again.

## Permissions and records

| Action | Needs, for the whole workspace |
| --- | --- |
| Read the mirror, its state, and what it withholds | `config.read` |
| Create, change, or accept | `workspace.manage`, `config.read`, and a recent sign-in |
| Delete | `workspace.manage` and a recent sign-in |
| Turn on `includeAllowed` | `secret.declassify` as well |
| Scan a host, test, or try again | `workspace.manage` |
| Recover | `workspace.manage`, `environment.manage`, `scope.manage`, `config.write`, and `secret.use`. `config.enforce` for mandatory entries, and a recent sign-in unless it is a dry run |

The worker of a recovery checks the permissions of its author again, as for [panel imports](panel-imports.md).

An `administration` policy governs enabling, disabling, redirecting, and deleting a mirror, its host keys, and
`includeAllowed`. Create it disabled, then propose to enable it with `mirror.update`.

A proposal never holds a credential. One that redirects a mirror covers the address, the branch, and the host keys.
Applying it discards a stored token as described under [another address](#mirror-and-repository), and the mirror becomes
`credential_required`. Sending the credential for the approved address then needs the ordinary permission and a recent
sign-in, but no second proposal. The same applies to replacing a credential for an unchanged address.

- **Audit.** Each change is recorded as `mirror.created`, `mirror.updated`, `mirror.deleted`, `mirror.sync_requested`,
  or `mirror.divergence_accepted`, each conversation that a person starts as `mirror.host_scanned` or `mirror.tested`,
  and each step of a recovery as `mirror_recovery.created`, `.executed`, `.resumed`, `.cancelled`, `.completed`, or
  `.failed`. A record names the host, the branch, and the commit. By `system`, the third failure in a row is recorded
  as `mirror.failed`, and a divergence as `mirror.diverged`. The first success after either is recorded once as
  `mirror.recovered`, also when a change to the mirror or an accepted divergence led to it. Ordinary pushes
  are not recorded, because each revision already is.
- **Events.** The same names are announced, and `mirror.advanced` after a push. A webhook for `mirror.failed` and
  `mirror.diverged` is enough to learn that the copy has stopped.
- **Metrics.** `runtime_mirrors` counts mirrors by `state`. `runtime_mirror_revisions_pending` and
  `runtime_mirror_lag_seconds` give the number of missing revisions and the age of the oldest one, over all enabled mirrors.
  None of them names a workspace.
