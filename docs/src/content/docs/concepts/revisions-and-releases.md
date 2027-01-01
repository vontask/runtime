---
title: Revisions and releases
description: What Runtime records when you publish and when you deploy, and what that lets you undo.
status: available
sidebar:
    order: 5
---

Publishing and deploying are two decisions. The first says "this is what we want from now on", and the second "put it on
the machines, now". Many tools combine them, which is convenient until a harmless edit to a shared file restarts
everything that uses it. Runtime keeps them apart and records a separate, unchangeable result for each.

## Drafts and revisions

You collect changes in a **draft**. A draft can touch several applications and groups, and publishing it applies all of
them together or none. Before that, the preview shows every application whose result would differ.

Publishing creates a **revision** with the next number in the workspace. It records the author, the time, the message,
and each change, and nobody can edit it later. The configuration "at revision 41" is therefore a precise statement, and
stays one after a hundred further changes.

Two people can work on drafts at the same time. If somebody publishes a change to the same entry while you are editing
it, your draft is refused as a conflict instead of overwriting the other change. Changes to different entries do not get
in each other's way.

Runtime also refuses a draft that would produce an unusable result, such as a file that refers to a variable that does
not exist or a patch that no longer fits. Publishing also passes the approval rules, if you have any.

## Releases

A **release** is the finished result for one application in one environment: every file with its content, every value,
and the exact version of each secret, though never the secret itself. All inheritance has been worked out by then, so an
agent does not need to know about groups or layers.

Every release has a digest, a fingerprint of its content. Two releases with the same digest are identical, which makes
it easy to see whether two environments really run the same thing. It also means that building a release again from the
same revision gives the same result, unless a secret that it follows has a new version since.

Creating a release changes nothing on a machine. Deploying it does. The active release is the last one that reached
every instance of a target.

## What a new revision does not do

After you publish, the running applications differ from the configuration until you deploy them. This is intended, and it
has a consequence that surprises people at first: **a change to a shared setting reaches each application only with its
next deployment.** Deploying one application for a different reason also brings along every change that was published for
it in the meantime. The dashboard shows the difference from the active release before you confirm.

## Going back

There are two ways back, and they undo different things:

| | Rolling back | Restoring the configuration |
| --- | --- | --- |
| What you do | Deploy an earlier release | Publish the earlier content again |
| What changes | What runs in one environment | What every later release contains |
| When to use it | Now, because something is broken | Afterwards, so that the next deployment does not break it again |

A rollback needs no new build and works even while the configuration has an error. It restores files and values, but
nothing that the application has written itself. If a new version changed the structure of a database, the old version
has to cope with it.

Agents keep the previous release on the machine, and if a new one does not become ready, they return to it without
waiting for you.

Reverting works through a draft. Runtime prepares the changes that undo one revision, or that return to an earlier one,
and names everything that it had to leave out. You review and publish the draft like any other.
