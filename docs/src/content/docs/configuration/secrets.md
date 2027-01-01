---
title: Secrets
description: How to store a credential, give it to an application, and replace it without leaving an application on the old one.
status: experimental
sidebar:
    order: 5
---

A secret holds a credential apart from the rest of the configuration. Its value is encrypted in the database, ordinary
reads never return it, and every request to reveal it is recorded in the audit log. Configuration only names the
secret, so people can read, compare, and review it without seeing the value.

## Storing a secret

A secret belongs to a place, like a file, and can be used there and beneath it. Create it on the nearest group that its
users share, and limit it to an environment if the other environments have credentials of their own:

```sh
runtime secret create shop-database --scope shop --env production < password.txt
```

The client reads the value from standard input and leaves out the final line break. With `--value-file`, it takes the
file exactly as it is, **including a line break at the end**. Most editors add one, and a password with a line break can
make a configuration file invalid. Use that option for content whose line breaks matter, such as a private key.

In the dashboard, choose **Secrets** and then **New secret**.

## Giving it to an application

An application receives a secret through a [variable](/docs/runtime/configuration/variables):

```cli
runtime apply shop database.password --kind variable --secret shop-database --env production -m "Use the stored password"
```

A file marked as a template can then contain `password = "${database.password}"`, and the workload can pass the value
in its `environment`. A secret that is limited to an environment needs a variable for the same one.

The value travels to the agent only when it prepares an instance. It then exists on that machine, in the file or the
environment of the container, and everybody with access to either can read it. Give an application only the secrets it
needs, and [exclude](/docs/runtime/configuration/files-and-layers#removing-an-inherited-file) shared files with
credentials from applications that do not use them.

## Replacing a secret

A release names the exact version of every secret. A new version therefore changes nothing by itself, and you decide
when each application moves to it. The old credential has to stay valid until the last application has changed.

1. Create the new credential in the system that checks it, and keep the old one valid. Then store it:

   ```sh
   runtime secret add-version shop-database --scope shop < new-password.txt
   ```

2. Look at who uses the secret. Every application with the old version is listed as `outdated`:

   ```cli
   runtime secret usage shop-database --scope shop
   ```

3. Create a release for each of them. It contains the configuration that already runs, with the newest versions of its
   secrets:

   ```cli
   runtime secret release shop-database --scope shop
   ```

4. Deploy the applications one after another, each with the release that the previous command printed for it:

   ```sh
   runtime deploy shop/web --env production --release <release-id> --wait
   ```

   Without `--release`, the command deploys the newest published configuration, which also uses the new secret but can
   contain other changes.

5. Repeat `runtime secret usage`. Once every application is `current`, disable the old credential.

| State | Meaning |
| --- | --- |
| `current` | The application runs with the newest version |
| `released` | A release with the newest version exists and has to be deployed |
| `outdated` | The application needs a new release |
| `pinned` | Its configuration names an older version, which only a published change can move |

If the new value prevents the application from becoming ready, the deployment fails, and the agent returns to the
previous release with the old version.

## If a credential was published as plain text

Revisions cannot be changed, so everybody who can read the configuration can also read the value in its history.
Moving it into a secret protects the next value and not this one. Replace the credential in the system that issued it,
and store the new one as a secret.

**Runtime does not warn you at present if you type a password into a file or an ordinary variable.** Recognising
credentials in configuration is planned. It will judge names and formats, which finds many credentials and misses
others, so it will not replace your attention. Of the ways to add configuration, only the
[import of an Egg](/docs/runtime/configuration/importing-eggs) recognises secrets today, and only by their names.

## Permissions

| Permission | What it allows |
| --- | --- |
| `secret.read` | Seeing names, versions, and where a secret is used, but never the value |
| `secret.use` | Referring to the secret in configuration, and publishing that reference |
| `secret.write` | Creating a secret and adding versions |
| `secret.reveal` | Showing the value of a version |
| `secret.declassify` | Turning protected content into ordinary, readable content |

Whoever controls what an application runs can make the application print its secrets. Hiding a value in the dashboard or
in console output prevents accidents, but it does not protect a secret from such a person. Give permission to change an
application only to people who may know its secrets.
