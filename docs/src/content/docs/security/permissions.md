---
title: Permissions and group access
description: Roles and grants, access through groups, tokens for automated systems, and custom roles.
status: experimental
sidebar:
    order: 3
---

A permission allows one kind of action, such as publishing configuration or reading a console. People receive
permissions through **roles**, and a **grant** gives somebody a role at one place. Grants only ever add. There is no
rule that takes a permission away, so to understand what somebody can do, it is enough to read their grants.

## Built-in roles

| Role | Suits | Can |
| --- | --- | --- |
| `viewer` | People who need to see what runs | Read configuration, releases, and instances, without values of secrets |
| `developer` | People who change applications | Also edit and publish configuration, and review change requests |
| `operator` | People who run applications | Also deploy, scale, restart, store secrets, and use consoles and files |
| `admin` | People who run the workspace | Also reveal secrets, read the audit log, and manage members, policies, and machines |
| `auditor` | People who examine, but do not operate | Read configuration and the audit log, and nothing else |

The first four build on each other. A `developer` can publish but not deploy, so a change can wait for the person who is
responsible for running it. The [permission reference](/docs/runtime/reference/permissions) lists every permission of
each role.

Roles that can change what an application runs carry a warning when you grant them. It is a reminder that such a person
can also [obtain the application's secrets](/docs/runtime/security/protecting-secrets#what-redaction-cannot-do).

## Granting a role

Choose the lowest place that covers what the person works on, and limit the grant to an environment if they should not
touch the others:

```cli
runtime grant create --role developer --scope storefront --env staging --member bo@example.com
```

In the dashboard, grants are under **Settings** and **Members**. `--scope .` names the whole workspace. The role applies
to the place itself and everything beneath it, including applications that are added later.

A grant for one environment does not permit changes to configuration that applies to all environments, because such a
change would also reach the others. Somebody with a grant only for `staging` has to write values for `staging`.

You can grant only what you hold yourself at that place. This also applies to custom roles and to change requests, so nobody
can raise their own access with the help of an approval.

To see and remove grants:

```sh
runtime grant list --scope storefront
runtime grant delete <grant-id>
```

Removing a member from the workspace removes all their grants and revokes the tokens that they created there.

## Access through groups

A group contains the applications that [belong to it](/docs/runtime/concepts/groups) and may include others. A role on the
group treats the two differently:

- What belongs to the group receives the whole role.
- What is only included receives the part that concerns running instances, such as restarting them, reading their
  console, and working with their files. Configuration, secrets, and deployments stay with the home.

Including something therefore never opens its configuration. It could still let people restart an application that they
had no access to before, so each grant states what happens to included members:

| `--included` | Effect |
| --- | --- |
| `none` | Included members are not covered |
| `approval` | Members that are added later wait until somebody approves them. This is the default |
| `automatic` | Members are covered as soon as they are included |

For example, this gives a token the role `operator` for everything in the region `sydney`:

```sh
runtime grant create --api-token sydney-automation --role operator --scope sydney --included approval
runtime group include sydney --scope storefront/web --preview
```

The preview shows how many instances the group would gain, and which grants would reach them. Without `--preview`, the
application is included, and the access waits:

```sh
runtime access-request list
runtime access-request approve --group sydney
```

Only somebody who could grant the role on those instances can approve. Use `automatic` for groups whose members come
from a rule and change often, and only if everybody who can influence the rule may decide about that access. Creating
such a grant requires the permission to grant the role for the whole workspace, because nobody can know which instances
will follow.

An instance that leaves the group loses this access at once. To find out why an instance is in a group, run
`runtime group explain`.

## Access to one instance

A role can also be granted on a single instance, for example to let somebody look after one game server. It conveys the
same part of the role as for included members, and stays valid when the instance moves to another machine:

```cli
runtime instance-grant create --role operator --instance survival-production-0 --member bo@example.com
```

In the dashboard, open **Instances** and choose **Give access** in the menu of the instance.

## API tokens

A program should not use a person's account. A token has an identity and grants of its own, begins without any
permission, and never receives those of its creator:

```sh
runtime token create ci --expires-in 2160h --network 203.0.113.0/24
runtime grant create --api-token ci --role operator --scope storefront
```

The value is printed once. With `--network`, the token works only from these addresses, which makes a leaked token
useless elsewhere. A caller from another address is told that the token is invalid, and the real reason is in the
[audit log](/docs/runtime/security/audit-log).

A token belongs to the person who created it. When that person leaves the workspace, the token stops working, so create
tokens for important systems from an account that stays. To replace a token without an interruption, create the second
one, change the system over, and then run `runtime token revoke`.

## Custom roles

If no built-in role fits, define one from individual permissions:

```cli
runtime role create console-reader --permission instance.read,console.read --description "Reads consoles, changes nothing"
```

No permission implies another. A role with `config.write` but without `config.read` can store files that its holder
cannot see, which is rarely intended. A change to a role applies at once to everybody who holds it, and a role that is
still granted or mapped cannot be deleted.

### Roles from an earlier version

Referring to a secret and seeing that it exists used to be one permission, `secret.read`. They are now separate:

- During the upgrade, every custom role with `secret.read` also receives `secret.use`, so nobody loses an ability.
- No custom role receives `secret.declassify`, which permits storing protected content as ordinary configuration. Of the
  built-in roles only `admin` has it.

Review your custom roles after the upgrade. Remove `secret.use` from those that were only meant to look, and add
`secret.declassify` only for people who already may reveal the secrets concerned:

```cli
runtime role update console-reader --version 1 --permission instance.read,console.read,secret.read
```

`--permission` replaces the whole list, so name every permission that the role should keep. `--version` is the number
that `runtime role list` shows. If somebody else has changed the role since, the command fails instead of undoing their
work.

## Checking what somebody can do

Runtime cannot yet show in one place [everything that a person reaches](/docs/runtime/security/effective-permissions).
Until then, read their grants, and include the groups that contain the application in question. To see what somebody
actually did, filter the audit log by person.
