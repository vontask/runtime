---
title: Security
description: What Runtime protects, where its protection ends, and which page describes each control.
status: experimental
---

Runtime can replace the files and programs of everything it manages, so access to Runtime amounts to access to your
applications. The controls in this section decide who may use that power, which changes need a second person, and what
can be established afterwards. Most of them do nothing until you configure them, apart from permissions, which apply
from the first sign-in, and the audit log, which cannot be switched off.

| Question | Page |
| --- | --- |
| How do people sign in, and what happens if they lose access? | [Sign-in and accounts](/docs/runtime/security/sign-in) |
| How do I use the accounts of our identity provider? | [Identity providers](/docs/runtime/security/identity-providers) |
| Who may do what, and where? | [Permissions and group access](/docs/runtime/security/permissions) |
| Who can learn a credential? | [Protecting secrets](/docs/runtime/security/protecting-secrets) |
| How do I require a second person for important changes? | [Approvals](/docs/runtime/security/approvals) |
| Who did what, and can I trust the record? | [Audit log](/docs/runtime/security/audit-log) |
| What does a compromised machine or server expose? | [Agents and trust](/docs/runtime/security/agent-trust) |
| What is still enforced without a connection? | [Disconnected operation](/docs/runtime/security/offline-enforcement) |
| How do I name and style the installation? | [Branding](/docs/runtime/security/branding) and [themes](/docs/runtime/security/themes) |
| How do I install and run extensions safely? | [Plugins and packages](/docs/runtime/security/plugins) |

## Three boundaries to plan around

Some limits follow from what Runtime does, and no setting removes them. They should shape how you divide access.

**Whoever controls a program can read its secrets.** An application needs its credentials in a readable form. A person
who may publish its configuration, replace its files, or type into its console can therefore obtain them, even without
the permission to reveal secrets. Runtime shows a warning when you grant a role with such a permission.

**Whoever controls a machine controls what runs there.** An agent has the same power as root on its machine, and the
secrets of the applications on it are stored there. Keep applications on separate machines if their owners do not trust
each other. Containers are not a sufficient boundary for that.

**Whoever holds the database and the master key holds everything.** The key decrypts all stored secrets and signs the
audit log. Keep it apart from the database's backups, and send copies of the audit log to a place that the operators of
the server cannot change.

## A sensible starting point

1. Give every person an account of their own, and have at least the administrators add a
   [second factor](/docs/runtime/security/sign-in#adding-a-second-factor).
2. Grant roles on the groups that people work on instead of the whole workspace. Two people should hold the role
   `admin`, so that one can help when the other loses access.
3. Give automated systems [tokens](/docs/runtime/security/permissions#api-tokens) with the smallest role that works, an
   expiry date, and the networks they are used from.
4. Require an [approval](/docs/runtime/security/approvals) for changes to production once more than one person works on
   it.
5. [Send the audit log](/docs/runtime/security/audit-log#keeping-a-copy-elsewhere) to storage outside the server.
