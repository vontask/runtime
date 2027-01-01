---
title: Identity providers
description: Signing in through an OpenID Connect provider, and giving roles to the groups it reports.
status: experimental
sidebar:
    order: 2
---

An organisation that manages its accounts in one place usually wants Runtime to use them. People then need no other
password, the provider can require a second factor, and somebody who leaves loses access with everything else. Runtime
supports providers that implement OpenID Connect.

Each provider decides for all workspaces who a person is. Only an administrator of the installation can add one.

## Adding a provider

1. In the provider's administration, register an application of the type "web" or "confidential". It gives you a client
   ID and a client secret.
2. In the dashboard, open **Settings**, then **Identity providers**, and add the provider. **Issuer** is the address
   under which the provider publishes its configuration, without `/.well-known/openid-configuration`.
3. Copy the redirect address that Runtime then shows, and enter it in the provider's application.
4. Sign out and use the new button on the sign-in page. Keep another administrator signed in until this has worked.

Runtime stores the client secret encrypted and never shows it again.

## Connecting people to their accounts

Somebody who already has an account signs in as before and links the provider under **Linked identities** in the account
settings. Runtime does not do this by comparing email addresses. Otherwise any provider that you add could claim every
existing account, including yours, by reporting its address.

With **Create accounts at first sign-in**, people without an account receive one, provided that the provider has
verified their address and no account uses it. Leave the option off if everybody at the provider could sign in, but only
some should have an account.

## Giving roles to groups

A mapping gives everybody in one group of the provider a role in a workspace. Add it under **Settings** and **Identity
providers**, or with the client. You can only map a role whose permissions you hold yourself.

```cli
runtime group-mapping create --provider "Company sign-in" --group web-team --role developer --scope storefront
```

Runtime compares the groups with the mappings at every sign-in through the provider. It adds roles for new groups, and
removes those of groups that the person has left. Three consequences follow:

- **Changes take effect at the next sign-in**, which is at most 12 hours away. The provider cannot tell Runtime that
  somebody has left. Remove the member from the workspace if it has to be immediate.
- **A provider that reports no groups removes every mapped role.** If people suddenly lose access, check whether the
  provider still sends the groups, and whether their name matches **Groups claim**. Some providers need an additional
  scope for it.
- **Mapped roles cannot be removed one by one**, because the next sign-in would restore them. Change the mapping or the
  group.

A workspace always keeps at least one administrator whose role was granted directly. Keep a password and a second factor
on that account, so that you can still sign in while the provider is unavailable.

## Disabling a provider

Disabling a provider ends all sessions that began with it at once. Accounts stay, and people with a password can
continue to use it. Everybody else needs a [reset code](/docs/runtime/security/sign-in#a-forgotten-password) to choose
one.
