# Key Rotation

The master key encrypts stored secrets and derives the key that signs the audit log. This guide covers replacing it
while servers run, and replacing the value of one secret.

## Annotated Contents

- [Master keys](#master-keys) - **Mandatory:** Key states, what each server must hold, and when a key may be removed.
- [Changing the master key](#changing-the-master-key) - **Mandatory:** Operator steps and what blocks each one.
- [Lost master keys](#lost-master-keys) - **Mandatory:** What abandoning a key destroys.
- [Adding protected data](#adding-protected-data) - **Mandatory:** Rules for anything new that the key encrypts or signs.
- [Rotating a secret](#rotating-a-secret) - **Mandatory:** Finding affected applications and creating their releases.

## Master keys

The master key file holds one base64 key of 32 bytes on each line. A server can read with every key in it. The database
names the one that writes, so all servers change at the same moment. A key is known by the ID of the audit signing key
derived from it, which reveals nothing about the key.

| State | Meaning |
| --- | --- |
| `available` | A server holds it, and nothing has used it |
| `active` | New data is encrypted and signed with it |
| `retiring` | Another key replaced it, and stored data still needs it |
| `retired` | Nothing in this database needs it. It cannot become active again |
| `abandoned` | An administrator gave it up because nobody holds it |

Every write takes a shared lock on the active key's row for its transaction. A change of key waits for those writes, so
no transaction uses a key that has already been replaced. A server that lacks the active key refuses to encrypt or sign
with `master_key_unavailable`, and its audit records wait for a server that holds it.

After a change, each server moves stored data in batches that commit separately. Every item names its key, so an
interrupted run continues where it stopped, and servers can share the work. For a secret, only the data key is wrapped
again. For an audit log, the newest state is checked before it is signed again, because a signature vouches for it.
The old key retires when no item names it and no item lacks a key ID.

Both keys sign a statement about the other. A server that holds only the new key can therefore verify old checkpoints,
and someone who trusted the old public key can follow an export to the new one.

## Changing the master key

1. Generate a key with `openssl rand -base64 32`, and add it as a second line of the file on every server. Servers read
   the file again within 10 seconds. If the file is mounted into a container by itself, write to it in place, because an
   editor that replaces the file leaves the container with the old one.
2. Run `runtime master-key list`. The new key must be `available`, and its server count must match the number of
   servers.
3. Run `runtime master-key activate <key-id> --reason <reason>`. It fails with `master_key_missing` while a running
   server lacks the key. A server that started in the last seconds may not be counted yet, so do not start one with only
   the old key during the change.
4. Wait until `runtime master-key list` shows the old key as `retired`. The usage counts show what is left.
5. Remove the old key from every file.

Credentials that Loop has staged for a publication move to the new key as well and count as secret versions.

Keep the old key for as long as you keep any database backup made before it retired. Restoring such a backup needs it.
Backups that Runtime makes of itself contain the keys of their time, as [control-recovery.md](control-recovery.md)
explains.

## Lost master keys

If nobody holds the active key, `--abandon` activates another one. Secrets, credentials, sign-in secrets, and webhook
signing secrets that only the lost key could decrypt stay unreadable, and need new values. This includes the passwords
of image registries. Discovered text becomes unreadable as well, and returns with the next search of its instance. Each
audit log that it signed continues in a new segment with the cause `key`. Runtime refuses this while any running server
holds the old key.

## Adding protected data

Everything that a master key protects must be registered with the key ring as a holding, which counts items by key and
renews them. A value that is not registered is lost when its key is removed. Encrypted values store the ID of their key
beside them, and bind their table, workspace, owner, and version as associated data. The credentials of storage profiles
stay in files on the server and are therefore not a holding, whereas those of a workspace's import profiles are one.
Policy bundles are signed anew each time an agent reads one, so they need no holding either.

## Rotating a secret

This section covers the secrets that applications use. `event-webhooks.md` covers the signing secret of a webhook.

A release names exact secret versions, so a new version reaches an application only through a new release.

`GET /secrets/{secretId}/usage` lists the applications whose running release, or newest one if none runs, uses the
secret:

| State | Meaning |
| --- | --- |
| `current` | It has the newest version |
| `released` | A newer release has it and waits to be deployed |
| `outdated` | It needs a release |
| `pinned` | Its configuration names an older version, which only a publication can change |

`POST /secrets/{secretId}/releases` creates a release for each `outdated` application, from the configuration revision
that it already runs. The release therefore changes nothing but secret versions, including those of other secrets that
the configuration follows. Each application has its own transaction, and one that cannot be released is reported without
stopping the others. Repeating the request creates no second release.

It never deploys. Somebody deploys each release as usual, with its permissions, policies, and approvals. The caller
needs `release.create` wherever an application is released, and sees only applications whose releases they may read.
