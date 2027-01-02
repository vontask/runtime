# Account Access

An account belongs to the installation. Workspace membership and permissions are separate, and `domain-model.md` defines
them.

## Annotated Contents

- [Sessions](#sessions) - **Mandatory:** Lifetimes, recent sign-in, and what ends a session.
- [SSH keys](#ssh-keys) - **Mandatory:** Personal keys for SFTP, expiry, and revocation.
- [Identity providers](#identity-providers) - **Mandatory:** OpenID Connect sign-in, linking, and new accounts.
- [Groups](#groups) - **Mandatory:** How a provider's groups give and remove access.
- [Second factors](#second-factors) - **Mandatory:** Challenges, passkeys, recovery codes, and replay.
- [Passwords](#passwords) - **Mandatory:** Stored hashes, imported ones, and what timing can reveal.
- [Account recovery](#account-recovery) - **Mandatory:** Reset codes, and signing in when a provider is down.
- [Caller addresses](#caller-addresses) - **Mandatory:** Trusted proxies and token networks.
- [Request limits](#request-limits) - **Mandatory:** Budgets, and why they cannot lock an owner out.

## Sessions

A session lasts 7 days after a password sign-in and 12 hours after a provider sign-in. Cookies are `HttpOnly`, and
`Secure` when the public URL uses HTTPS. A request that changes something must come from the public URL's origin.

Changing sign-in methods, issuing a reset code, and changing an identity provider all need a session that began less
than 15 minutes ago, and none of them accepts an API token. A stolen token, or a session taken later than that, cannot
be turned into lasting access to the account.

A password change or a new second factor ends the account's other sessions.

## SSH keys

A signed-in person can enrol up to 20 personal SSH public keys for SFTP. Adding or removing one needs a session less
than 15 minutes old and never accepts an API token, because a key is a way to sign in. Keys are validated when added:
one OpenSSH public key line without options or certificates, at least Ed25519, ECDSA P-256, or RSA with 2048 bits.
An optional expiry must be in the future. Each key states its algorithm, SHA-256 fingerprint, comment, creation time,
last use, and expiry, and the private key never leaves the person's machine.

A key works only for the account that owns it, which SFTP identifies by the full email address as the SSH username.
Deleting a key, passing its expiry, or changing the password stops the credential on the next operation, including on
connections that are already open. An account with a second factor signs in to SFTP only with an SSH key; its password
does not replace the second factor. [sftp.md](sftp.md) defines SFTP access and records.

## Identity providers

Only an installation administrator can add a provider, because it decides who a person is for every workspace. The
server reads the provider's discovery document and uses the authorisation code flow with PKCE, a state, and a nonce.
A sign-in can be completed once, within 10 minutes, in the browser that began it. When an ID token names a signing key
that the server has not seen, it fetches the provider's keys again, so rotation there needs no change here. The client
secret is encrypted with the master key and never returned.

Accounts are matched by provider and subject. An email address never links an identity to an existing account, even
when the provider says it is verified, because that would let any configured provider claim any account. People who
already have an account link the provider from inside it, while signed in.

If the provider's `provision` setting is on, somebody without an account gets one at their first sign-in, provided that
the provider has verified their address and no account already uses it. The new account belongs to no workspace until a
member adds it or a group mapping applies. With the setting off, only people who have linked the provider can use it.

Disabling a provider ends every session that began with it. When someone signs out and the provider publishes a
sign-out address, the dashboard continues there. Runtime receives no notice when a provider closes an account or ends a
session, so access can last until the 12-hour session expires. Remove the member to end it immediately.

## Groups

A group mapping in a workspace gives one group of one provider a role at a scope. The person who creates it must hold
everything the role allows there, as for a grant.

At every sign-in through the provider, the server compares the reported groups with the mappings, adding missing grants
and removing those of groups the person has left. If the provider reports no groups at all, which can also mean that it
needs another scope or a different `groupsClaim`, every grant that came from it is removed. Grants made directly or
through another provider are unaffected. A membership that exists only because of a mapping ends with its last grant.

A mapped grant can be removed only through its mapping, because the next sign-in would otherwise restore it. Since a
change at the provider can take it away, it does not count as the administrator that every workspace must keep.

Unlinking an identity removes the access its groups gave, and deleting a mapping removes the grants it made.

## Second factors

Once an account has an authenticator app or passkey, a password or provider sign-in returns a challenge instead of a
session. The challenge ends after 5 minutes or 5 wrong answers, whichever comes first, and the person starts again.

An authenticator code is accepted once, after which neither it nor an earlier code works. A passkey is bound to the host
in the public URL, so existing passkeys stop working if that host changes. They are unavailable when the public URL is
an IP address, which browsers do not accept for passkeys.

Adding the first factor returns 10 recovery codes that are never shown again. Each replaces a second factor for one
sign-in, and generating a new set invalidates the old one. Changes to factors and recovery codes are audited.

## Passwords

Runtime stores the argon2id hash of a password. Somebody with access to the server can give an account the bcrypt hash of
a password that the person already uses elsewhere, for example in a Pterodactyl panel:

```sh
runtime-server import-password [--replace-password] <email> < hash
```

The command reads the hash from standard input, and neither its output, an error, nor the audit log repeats it. It accepts
the variants `$2a$`, `$2b$`, and `$2y$` with a cost from 10 to 12. At 12 an attempt takes four times as long as at 10, and
a higher cost would let a few attempts occupy the server.

An import ends every session of the account, and like a reset it is recorded for the installation and for every workspace
the account belongs to. Second factors, SSH keys, linked identities, and API tokens stay as they are. An account with a
password from its administrator can receive an import. One whose password the person has changed, recovered, or already
converted is refused with `password_set` unless `--replace-password` is given. The audit log is what distinguishes the two,
so an account is refused as well when records from the time since its creation have been pruned.

**Conversion.** The first correct password, at sign-in, over SFTP, or as the current password of a change, replaces the
imported hash with an argon2id one and is recorded as `password.converted`. This happens before a second factor is asked
for, because the password has been proven by then. The replacement applies only while the stored hash is still the one that
was checked. Otherwise the password is checked against the newer hash, so a conversion never undoes a change, and several
first sign-ins at once all succeed.

**Long passwords.** Bcrypt reads 72 bytes and ignores the rest. Runtime refuses a longer password for an imported hash,
because it could not tell whether the rest is right and would store it unverified. The same applies to a password that
contains a zero byte. Somebody whose password is longer needs a reset code.

**Timing.** An address without an account, or an account without a password, costs the same computation as a wrong
password. The two kinds of hash take different times, so while any account has an imported hash, every attempt computes
one of each kind, the second with the highest cost that is still stored. Attempts return to one computation when the last
hash has been converted. What remains visible:

- A correct password takes a little longer than a wrong one, because it opens a session. Its answer says so anyway.
- If the imported hashes have different costs, an account whose cost is lower than the highest answers sooner.
- Anybody can notice that some account has an imported hash, but not which one.
- Differences of a database query or of the load on the server remain, and the limits on attempts bound how often they can
  be measured.

## Account recovery

Runtime sends no email, so a forgotten password is replaced with a reset code that somebody passes on. The code works
once within an hour, at `/-/reset` or with `runtime account recover`. An installation administrator can issue it, as can
anyone who can run this on the server:

```sh
runtime-server reset-account [--clear-second-factors] <email>
```

Second factors stay in place unless the issuer explicitly clears them. Issuing a code changes nothing about the account
until it is used, at which point every session ends. Both steps are audited for the installation and for every workspace
the account belongs to.

A reset is meant for a forgotten password, and it leaves linked identities and API tokens as they were. When an account
may have been taken over, the owner should also unlink any identity they do not recognise and revoke the tokens created
from the account, since either would still give access after the password has changed.

Password sign-in keeps working while a provider is unavailable. If nobody has a password, the command above gives one to
an account that only ever signed in through the provider.

## Caller addresses

By default the server ignores `X-Forwarded-For`, which any caller can send, and uses the address of the connection.
Behind a reverse proxy that is the proxy's own address: the request limits below then apply to all callers together, and
the audit log names the proxy instead of the caller.

Set `RUNTIME_TRUSTED_PROXIES` to the proxy's address ranges, separated by commas. The server then reads the header from
the right and uses the first address outside those ranges, because everything before it is the caller's own claim. The
server does not start with a range that covers every address.

A token can be limited to the networks it is used from. From any other address the caller gets the same answer as for an
invalid token, which avoids telling a thief about the limit, while the workspace's audit log records the real reason. A
token created with a limited one cannot have wider networks or a later expiry.

## Request limits

Budgets are counted in the database and apply across all servers. A refusal is `rate_limited` with `Retry-After`. An
IPv6 `/64` counts as one source.

| Budget | Limit |
| --- | --- |
| Password attempts on one account from one source (HTTP and SFTP share this) | 10 in 15 minutes |
| Password attempts from one source, or on one account from unknown browsers | 100 in 15 minutes |
| Authenticator codes for one account from unknown browsers | 20 in an hour |
| Reset codes tried from one source | 20 in 15 minutes |
| Provider sign-ins started from one source | 60 in 15 minutes |
| Each expensive operation, for one user or token | 120 in a minute |

A browser that has signed in to the account before has its own budgets. Someone who exhausts the shared ones can delay
the owner on a new device, but not on one they already use. Passkeys and recovery codes cannot be guessed, so they keep
working when the authenticator budget is used up.

An operation is expensive when `api/openapi.yaml` marks it with `x-rate-limit: expensive`.
