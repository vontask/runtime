---
title: Agents and trust
description: What an agent can reach, how it proves who it is, what a compromised machine exposes, and how to withdraw its access.
status: experimental
sidebar:
    order: 7
---

An agent runs applications on a machine on behalf of the server. Each side has to trust the other to some degree, and it
helps to know to which, before you add a machine that belongs to somebody else.

## How an agent proves who it is

An agent joins with an enrolment token, which works once and expires after an hour by default. The agent creates its own
credential on the machine and sends the server only a fingerprint. Somebody who finds the token afterwards can do
nothing with it. If it is stolen before use, the thief can join a machine to your workspace, so treat it like a password
and revoke one that you no longer need with `runtime enrolment revoke`.

The credential is in the agent's data directory. Only the account of the agent can open it, and on Windows also
administrators. Do not copy this directory to a second machine. Two agents with the same identity would work against
each other.

All connections go from the agent to the server, over HTTPS. A machine needs no open port for Runtime.

## If a machine is compromised

Somebody who controls a machine or its agent can:

- read the files, environment, and secrets of every application on it;
- change what runs there, and report a false state to the server;
- read the releases and secrets of the instances assigned to this agent, until you revoke it.

They cannot read the releases of other machines, publish configuration, approve changes, or act as a person. The server
checks for each request whether the instance belongs to the agent that asks.

Revoke the agent first:

```cli
runtime agent revoke machine-2
```

This ends its access at once and leaves the applications running, which are under the intruder's control like the rest
of the machine. Disconnect the machine at the network, and then replace every secret that it held. Their names are in
`runtime secret usage`, which lists the applications that use each one. Set the machine up from scratch before you enrol
it again.

## If the server is compromised

The server decides which images and files run on every machine. Whoever controls it can run any container on all of
them, which in practice means control over those machines.

An agent does set limits of its own, which the server cannot change:

- Programs outside of containers run only if an administrator of the machine has allowed the exact file by name, in
  `RUNTIME_HOOK_COMMANDS`.
- Hooks may send HTTP requests only to destinations in `RUNTIME_HOOK_DESTINATIONS`.
- Data that already lies on the machine can be [imported](/docs/runtime/fleet/importing-data) only from beneath the
  directories in `RUNTIME_IMPORT_ROOTS`. There are none by default.
- The agent accepts [rules for live files](/docs/runtime/loop/policies) only with the signature of the installation that
  it joined.

These prevent a mistake in the configuration from reaching further than intended. They do not make a compromised server
harmless. Protect the server as you would protect root access to all its machines: with few administrators who have
second factors, regular updates, and a master key that is stored separately from the database backups.

## What containers keep apart

Each container starts with restrictions that a workload cannot lift. It cannot gain privileges, has almost no special
rights on the system, sees only its own files and volumes, and has a network of its own. This contains errors and
ordinary intrusions.

It is not enough between people who distrust each other. Containers share the kernel of the machine, a published port
can be reached by other applications there, and outgoing connections are not restricted, including those to the
machine's private network. Give such applications separate machines, and select them with
[labels](/docs/runtime/getting-started/add-a-machine#labels).

Images that start as root receive a few rights that they commonly need to prepare their files. Set `user` in the
workload whenever the image does not need them.

## Removing a machine in an orderly way

[Remove a machine](/docs/runtime/getting-started/add-a-machine#remove-a-machine) describes the steps when nothing is
wrong: no new instances, move or remove the old ones, and revoke the agent last.
