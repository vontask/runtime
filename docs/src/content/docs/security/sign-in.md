---
title: Sign-in and accounts
description: Accounts, second factors, recovery codes, sessions, and how to restore access to somebody who has lost it.
status: experimental
sidebar:
    order: 1
---

An account belongs to the whole installation and identifies a person. It gives no access by itself. What somebody can
see or change depends on the workspaces that they belong to and the
[roles they hold there](/docs/runtime/security/permissions).

## Creating accounts

The first account is created when the server is [set up](/docs/runtime/getting-started/installation), and administers
the installation. Further people are added to a workspace by an administrator. In the dashboard, open **Settings** and
then **Members**. With the client:

```sh
runtime member add bo@example.com --create --name "Bo" < password.txt
```

`--create` makes an account with the password from standard input. Runtime sends no email, so you have to pass the
password on yourself and ask the person to change it. Without `--create`, only an existing account is added.

A new member belongs to the workspace but has no permission in it until you grant a role. People who already have
accounts at an identity provider can [sign in there](/docs/runtime/security/identity-providers) instead.

### Keeping a password from another panel

People who come from Pterodactyl or Pelican can keep the password they have there. Those panels store it as a bcrypt
hash in the column `password` of their table `users`. Whoever can run commands on the server gives the hash to an existing
account, and pipes it straight from the database so that it is never displayed or saved:

```sh
cd /opt/runtime
read-hash-from-panel | docker compose exec -T server runtime-server import-password bo@example.com
```

Replace `read-hash-from-panel` with the query for your panel's database. It has to print only the hash of this one person,
which must have a cost from 10 to 12. Laravel, on which both panels are built, uses 10 or 12 by default.

The person then signs in with the password from the panel, and the one the account had before no longer works. Runtime
replaces the hash with its own, stronger kind at the first sign-in. A later change in the panel has no effect here. The
import ends all sessions of the account.

Some things are not carried over:

- **Second factors** from the panel have to be [added again](#adding-a-second-factor).
- **Passwords longer than 72 bytes** are refused, because bcrypt ignores everything after that. The person needs
  [a reset code](#a-forgotten-password) instead.
- **A password that the person has already set or used in Runtime** stays in place, and the command reports
  `password_set`. Add `--replace-password` only if they want the one from the panel.

## Adding a second factor

A stolen or reused password is enough to open an account that has nothing else. With a second factor, signing in also
takes something that the person has: a passkey, which is stored on a device or security key, or an authenticator app,
which shows a new code every 30 seconds.

In the dashboard, open **Settings**, then **Account**, and choose **Add passkey** or **Add authenticator app**. A
passkey is the better choice where your devices support it, because it works only on the real address of your server and
so cannot be given away on an imitated page. An authenticator app can also be added with the client:

```cli
runtime account add-authenticator
```

The first factor comes with ten recovery codes, which are shown once. Each replaces the second factor for one sign-in.
Store them somewhere other than the device that holds the factor, since you need them precisely when that device is
gone. `runtime account recovery-codes` replaces all of them with new ones.

Two limits are worth knowing:

- Passkeys are tied to the host name in the server's public URL. If you move the server to another name, every passkey
  stops working, and people need a recovery code or authenticator app to sign in. Passkeys are not available if the
  public URL contains an IP address.
- Runtime cannot require a second factor from everybody yet. If you need that, require it at an identity provider and
  use its sign-in.

## Sessions

| | Lasts |
| --- | --- |
| A sign-in with a password | 7 days |
| A sign-in through an identity provider | 12 hours |
| The right to change passwords, factors, and linked identities | 15 minutes after signing in |

The last limit protects an account from somebody who finds an unlocked computer or steals a session. They can use the
session until it ends, but they cannot turn it into permanent access. Runtime asks you to sign in again when the 15
minutes are over. Such changes are also refused to API tokens in general.

Changing the password or adding a factor ends all other sessions of the account.

## Restoring access

### A lost second factor

Sign in with a recovery code, remove the lost factor, and add a new one. If the recovery codes are lost too, somebody
has to reset the account.

### A forgotten password

An administrator of the installation issues a code and gives it to the person over a channel on which they recognise
each other, such as a call:

```cli
runtime user reset bo@example.com
```

The person enters the code at `/-/reset` on your server, or runs `runtime account recover`, and chooses a new password.
The code works once and for an hour. Nothing about the account changes until then. Second factors stay in place, so that
a deceived administrator does not hand over the whole account. Add `--clear-second-factors` only when you are certain
who is asking and that the factors are lost.

### No administrator can sign in

Whoever can run commands on the server can issue the same code there:

```sh
cd /opt/runtime
docker compose exec server runtime-server reset-account ada@example.com
```

This also works while an identity provider is unavailable, and gives a password to an account that never had one.

### A stolen account

A reset replaces the password and ends all sessions, but it does not remove other ways in. Afterwards, also:

1. Look at **Linked identities** in the account settings and unlink what the owner does not recognise.
2. Revoke the [API tokens](/docs/runtime/security/permissions#api-tokens) that the account created.
3. Read what the account did in the [audit log](/docs/runtime/security/audit-log).

## Limits on attempts

Runtime counts failed sign-ins for each account and each network address, and answers with `rate_limited` once there are
too many. Ten passwords for one account from one address are accepted in 15 minutes. A browser that has signed in to the
account before is counted separately, so an attacker who uses up the limit cannot lock the owner out of a device that
they already use.

If the server is behind a reverse proxy, name the proxy's addresses in `RUNTIME_TRUSTED_PROXIES`:

```properties
RUNTIME_TRUSTED_PROXIES=10.20.0.0/24
```

Without this setting the server sees every request as coming from the proxy. All callers then share one limit, and the
audit log shows the proxy's address instead of theirs. Name only the proxy, because Runtime believes what a trusted
address says about the caller.
