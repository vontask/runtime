---
title: Protecting secrets
description: Who can learn a credential, what Runtime hides and why, protected files on machines, and where hiding stops being protection.
status: experimental
sidebar:
    order: 4
---

A [stored secret](/docs/runtime/configuration/secrets) is encrypted in the database. That leaves the other places in
which its value appears: a rendered file on a machine, the console output of an application, and the screens of people
who administer it. This page describes what Runtime does in each of them, and what it cannot do.

## Who can do what with a secret

Four abilities that are easily confused have separate permissions:

| Ability | Permission | Has it by default |
| --- | --- | --- |
| Seeing that a secret exists and where it is used | `secret.read` | `viewer` and above |
| Giving it to an application by reference | `secret.use` | `viewer` and above, but only together with the right to edit |
| Storing or replacing a value | `secret.write` | `operator` and above |
| Reading a value | `secret.reveal` | `admin` |
| Turning protected content into ordinary configuration | `secret.declassify` | `admin` |

These permissions count at the place where the secret is stored. Somebody who administers only `storefront/web` cannot
reveal a secret that belongs to `storefront`, although the application uses it.

Every time a value is revealed, the audit log records who did it, and the value is returned only once that record
exists.

`secret.declassify` is separate because its effect cannot be undone. Revisions never change, so a credential that is
published as plain text stays readable in the history for everybody who can read the configuration.

## What previews and files show

When a file is built with a secret, Runtime treats the whole file as protected. In a preview, a difference, or the file
browser, people without `secret.reveal` see `[redacted]` in place of the values, and reading the live file on the
machine fails:

```text
The file may contain secrets, which need permission to reveal them.
```

They can still see that the file exists, which release it belongs to, and whether it changed. This is enough for most
work, so a request for `secret.reveal` deserves the question of what it is needed for.

## Protecting files that Runtime did not write

Applications also write credentials themselves, for example a key that is created at first start. Runtime cannot know
which of these files matter. Name them with a policy:

```cli
runtime policy create --kind protected --scope storefront/web --env production --path data/keys
```

The path names a file or directory relative to the application's files, including everything in it, and applies to each
volume as well. `*` and `?` match within one segment, so `config/*.yml` covers every YAML file in that directory. With
`--volume` the policy covers one volume only. From then on, people without `secret.reveal` at the place of the policy
neither see the path in listings nor can they read, change, download, or transfer it. An attempt is refused with
`path_protected`. To see which rules cover an instance, run `runtime instance protected-paths`.

In the dashboard, add the policy under **Settings** and **Policies** with the kind **Protected path**. To lift the
protection, delete the policy, which requires `policy.manage` and `secret.declassify`.

The protection covers file access through Runtime only. The console and the configuration are other ways to the same
content, since somebody who can send commands to a shell in the application can print a protected file. Keep that in
mind when you grant `console.write` or the right to publish.

## Console output

Runtime replaces the values of an application's secrets with `[redacted]` before console output leaves the machine, also
when they appear in Base64. This prevents the most common accident, in which an application prints its database address
at start and somebody copies the log into a ticket.

### What redaction cannot do

**Redaction is not a security boundary.** It looks for values that it knows. In a test for this page, an application
printed its secret, the same secret in Base64, and the secret backwards. The first two were hidden, and the third
appeared in full. Any program can transform a value in a way that nobody has thought of, or send it somewhere else
without printing it.

The following people can therefore read the secrets of an application, whatever other permissions they lack:

- whoever can publish its configuration and have it deployed, because the configuration decides what runs;
- whoever can change files that the application executes;
- whoever can send commands to a console in which code can be run;
- whoever administers the machine.

If that is not acceptable, separate the application instead of trying to hide the value better. Give the worker with the
payment credentials its own group and its own people, or let the application fetch short-lived credentials from a system
that decides by itself who may have them.

## Credentials in ordinary configuration

Runtime examines files, variables, and templates when somebody saves them, and asks before it stores something that
looks like a credential. [Configuration](/docs/runtime/configuration#credentials-in-ordinary-configuration) describes
what you are asked. A policy of the kind `detection` adjusts what counts as one:

```sh
runtime policy create --kind detection --scope . \
  --secret 'config/app.yml:licence.*=Issued to us personally' \
  --ordinary 'config/app.yml:session.key-name=The name of a cookie'
```

The part before the colon is the file, then follow the key and a reason for the people who read it later. A rule with
`--ordinary` makes the value readable, so creating it requires `secret.declassify`. The rules of all policies from the
workspace down to the application apply together, and the last one that matches decides. A `--mandatory` rule with
`--secret` cannot be undone further down.

`--intake warn` stores the content and only lists what was found. It is meant for a place whose files were reviewed
already. Everywhere else, keep the default, `protect`.

## If a value has leaked

Removing it from Runtime does not help, because you cannot know who has read it. Replace it in the system that issued
it, [store the new value](/docs/runtime/configuration/secrets#replacing-a-secret), and deploy every application that
uses it. The audit log then shows who revealed the old value through Runtime. It cannot show who read it on the machine
or in the application.
