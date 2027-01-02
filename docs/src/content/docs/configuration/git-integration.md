---
title: Git mirroring
description: How to keep a copy of a workspace's published configuration in a private Git repository, and how to rebuild a workspace from it.
status: experimental
sidebar:
    order: 11
---

A workspace can copy its published configuration to a private Git repository, one commit for each revision. The copy
lives outside your installation, so you can rebuild the workspace even after the database and its backups are lost.

The mirror works in one direction. Runtime stays the only source of configuration, and a commit that somebody else adds
to the repository never changes anything in Runtime. The mirror also supplements your
[database backups](/docs/runtime/fleet/backups) and does not replace them.

## What the repository holds

The repository holds groups and applications, environments, files, patches, exclusions, variables, workloads,
templates, and the history of revisions. Secrets, assets, and database bindings appear only as references. It holds no
secret values, asset content, people, permissions, tokens, drafts, policies, or running state such as instances,
deployments, and backups.

Runtime examines content for credentials before it enters a commit. An entry in which it detects one is listed with its
place but without its content, and a recovery cannot restore it. Keep another copy of such content, or turn the values
into [secrets](/docs/runtime/configuration/secrets). Content that somebody allowed in Runtime is also left out, unless
you choose to include it, which needs `secret.declassify`. Detection cannot recognise every credential.

**Everyone who can read the repository can read your configuration,** whatever their permissions in Runtime. Keep it
private and give access to as few people as possible.

## Before you start

You need `workspace.manage` and `config.read` for the whole workspace, and a sign-in from the last 15 minutes to create
or change a mirror. Use a repository, or at least a branch, that nothing else writes to. Each workspace needs its own.

## Mirroring to GitHub

Create a **private** repository and leave it empty, without a README, licence, or ignore file. A branch that already
holds other files is not a mirror, and Runtime does not write over it.

### With a deploy key

A deploy key is the recommended credential, because it opens a single repository and its private half never leaves your
installation.

1. In Runtime, open **Settings**, then **Git mirror**, and choose **Set up a mirror**.
2. Enter the address, such as `git@github.com:studio/runtime-mirror.git`, and keep **Generate a deploy key** selected.
3. Choose **Scan host keys**. Compare every fingerprint with
   [those that GitHub publishes](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints),
   and confirm only if they match. Runtime never trusts a key merely because it saw it first.
4. Choose **Create disabled**, then copy the public key that the page shows.
5. On GitHub, open the repository's **Settings**, then **Deploy keys**, and add the key with **Allow write access**
   selected.
6. Back in Runtime, choose **Test**. It connects, signs in, and checks the permission to read and write without pushing
   anything.
7. Choose **Enable**.

### With a token

If you cannot use SSH, create a fine-grained personal access token that is limited to this one repository and grants
only **Contents: read and write**. Enter the HTTPS address, such as `https://github.com/studio/runtime-mirror.git`, and
the token. Runtime stores it encrypted and never shows it again. Note when the token expires, because the mirror fails
until you replace it.

Other Git hosts work in the same way: any HTTPS address with a token, or any SSH address with a key that may write.

The API creates a mirror too. `POST /mirror/host-keys` returns the keys of an SSH host for you to compare:

```api
POST /api/v1/workspaces/{workspaceId}/mirror
Content-Type: application/json

{
  "url": "https://github.com/studio/runtime-mirror.git",
  "branch": "main",
  "credential": {"kind": "token", "token": "github_pat_example"},
  "enabled": false
}
```

If a policy governs administration, enabling, disabling, redirecting, and deleting the mirror go through a
[change request](/docs/runtime/security/approvals). A change request never holds a credential. Once a new address has been approved
and applied, Runtime discards the earlier token, so that it cannot reach the new host, and the page asks for the next one.
Entering it needs no further approval.

## Checking that it works

The mirror is up to date when the page shows **Up to date** and the mirrored revision equals the published one. Each
revision is one commit with the message, author, and time of the revision, and no email address leaves Runtime.

| State | Meaning |
| --- | --- |
| Disabled | Nothing is copied |
| Copying | Revisions wait to be copied |
| Up to date | The repository has every revision |
| Failing | The latest attempt failed, and Runtime tries again with a growing delay |
| Diverged | Copying has stopped until you decide how to continue |
| Credential required | The address has changed, and copying continues once you enter a credential for it |

Publishing never waits for the mirror. While the repository is unreachable, revisions queue up and nothing is lost.
**Sync now** tries again at once. A webhook for `mirror.failed` and `mirror.diverged` tells you when copying stops.

A new address or branch copies the whole history again and leaves the earlier branch as it is. A token has to be entered
again for a new address, and another SSH host needs its own host keys.

## When the branch has diverged

Runtime never forces a push. If the branch ends with a commit that Runtime did not expect, for example because somebody
committed to it by hand, the page shows that commit and waits.

- **Accept and continue** adds the next commit on top of it and restores the configuration of Runtime. The other
  commits stay in the history. If the database was restored from a backup, look at the repository first, because it may
  hold revisions that the database lost.
- **Choose another branch or repository** writes the whole history there. This is the only way on when the branch holds
  something that is not a mirror of this workspace.

## Recovering a workspace

A recovery rebuilds the configuration of one commit in an empty workspace, usually in a new installation. The workspace
must have no revision, group, application, or template. You need `workspace.manage`, `environment.manage`,
`scope.manage`, `config.write`, and `secret.use` for the whole workspace, and `config.enforce` if the configuration has
mandatory entries.

1. Create the workspace, then set up a mirror with the address of the existing repository and leave it disabled. A new
   generated key has to be added to the repository as before.
2. Under **Recovery**, choose **Plan a recovery**. Leave the commit empty for the latest state, or enter a complete hash
   for an earlier one. The plan lists what would be created and changes nothing.
3. Review the plan and choose **Execute recovery**. Runtime creates environments, groups, applications, and templates,
   then waits if secrets or assets are missing.
4. Filter the items by **Missing**. Create each secret under exactly the listed name, at the listed scope and
   environment. Upload each asset again from the exact file with the listed SHA-256 digest.
5. Choose **Resume**. You can also resume without the missing items, which leaves out every entry that needs one.
6. Follow **Review the draft**, check it, and publish it as you would any other draft. Runtime never publishes it for
   you.

Then add by hand what the plan marks as withheld content, and register and bind databases again. Archived groups and
applications are not restored, and earlier revisions are not replayed, although they stay readable in the repository.

Treat the repository as untrusted input. Runtime verifies formats and digests, but anyone who could edit a commit could
also edit its digests, so the review of the draft is your safeguard.

To continue mirroring to the same branch, publish the draft, enable the mirror, and accept the divergence.

You can cancel an unfinished recovery at any time. What it has already created stays in the workspace.

## Removing a mirror

**Disable** pauses copying. **Delete** makes Runtime forget the repository, the credential, and the recoveries. The
repository keeps everything it holds, so remove the deploy key or revoke the token on the host.
