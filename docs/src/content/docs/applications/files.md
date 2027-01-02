---
title: Live files
description: Looking at and changing files of a running instance, and what happens when a file belongs to a release.
status: experimental
sidebar:
    order: 5
---

Configuration should come from a release. Sometimes you still need to see what is actually on a machine, rescue a file
that the application has written, or delete a cache. The file manager does this without a login on the machine, with
Runtime's permissions and audit log.

## Two kinds of files

| | |
| --- | --- |
| **Managed** files | Came with the release. Runtime knows what they should contain |
| All others | Were written by the application or by people. Runtime never changes them in a deployment |

The listing shows which is which, and whether a managed file now differs from its release, as `DRIFTED`:

```cli
runtime file list web-production-0 --app storefront/web --env production --path conf
```

In the dashboard, open the instance and choose **Files**. **Tree** shows the files beside the one that you have open, and
**Explorer** shows one folder at a time. A [volume](/docs/runtime/applications/volumes) is a place of its own. Choose it
in the dashboard, or name it with `--volume`:

```cli
runtime file list store-production-0 --app storefront/store --env production --volume data
```

### Switching to the configuration

At the top of the dashboard's file page, **Live files** and **Configuration** show the two sides of the same path. Live
files are what this instance has now, and a change to them affects only this instance. The configuration is what every
instance receives at its next deployment, and a change to it goes to your draft first. The open file, your place in it,
and text that you have not saved remain when you switch.

Names in grey belong to files that are not part of the configuration. **Edited** marks a file that was changed on the
machine, and every folder that contains one.

If the open file exists on only one side, the other one says so. A file that only the instance has can be added to the
configuration with its present content, unless Runtime has inserted variables into it.

## Reading and downloading

```sh
runtime file read web-production-0 conf/site.conf --app storefront/web --env production
runtime file download web-production-0 uploads --archive --file uploads.tar.gz \
  --app storefront/web --env production
```

Text files of up to 1 MiB can be read and edited directly. Downloads have no such limit, continue after an interruption,
and are verified at the end. `--archive` packs a directory.

A file into which Runtime has inserted a secret can be read only by people with `secret.reveal`. Others see that it
exists. [Protected paths](/docs/runtime/security/protecting-secrets#protecting-files-that-runtime-did-not-write) do not
appear at all.

## Searching

A search covers a folder and everything below it:

```sh
runtime file search web-production-0 --name .conf --content timeout --app storefront/web --env production
runtime file search web-production-0 --path logs --content 'took \d{4,} ms' --content-regex \
  --app storefront/web --env production
```

`--name-regex` and `--content-regex` read the text as a regular expression in
[RE2 syntax](https://github.com/google/re2/wiki/Syntax), one line at a time for content. Searches ignore letter case
unless you add `--case-sensitive`.

Each search has limits, so that it cannot occupy the machine. Unless the operator of your installation has chosen
others, they are:

| Option | Limits | Default | Maximum |
| --- | --- | --- | --- |
| `--entries` | Files and folders examined | 5,000 | 50,000 |
| `--file-bytes` | Content read of each file | 1 MiB | 8 MiB |
| `--total-bytes` | Content read altogether | 32 MiB | 256 MiB |
| `--limit` | Matches returned | 50 | 200 |
| `--file-matches` | Lines returned of each file | 3 | 20 |
| `--seconds` | Time | 10 | 30 |

Runtime refuses a value above the maximum. If a limit ends a search early, the result says that it is incomplete and
names the limit. It also counts what was skipped, such as links and protected files. Files that may contain a secret are
never searched for content unless you have `secret.reveal`.

In the dashboard, choose **Search files** and open **Advanced search options**. **Save as my defaults** keeps your
choice for your next searches in every workspace.

An operator changes the limits with settings of the server, such as `RUNTIME_SEARCH_ENTRIES` for a default and
`RUNTIME_SEARCH_ENTRIES_MAXIMUM` for its maximum.

These options need an agent of the same version or later. An older agent still answers searches without them.

## Changing files

```sh
runtime file mkdir web-production-0 uploads/2027 --app storefront/web --env production
runtime file upload web-production-0 logo.png uploads/2027/logo.png --app storefront/web --env production
runtime file delete web-production-0 cache --app storefront/web --env production
```

The directory for an upload has to exist. `runtime file compress` and `runtime file extract` create and unpack `.zip`
and `.tar.gz` archives on the machine. An archive that contains a link or a path outside the target is refused as a
whole.

There is no undo. Download a file before you replace or delete it if you may need it again.

### Long changes run in the background

Deleting, copying, compressing, extracting, and fetching from an address run as file jobs on the instance's machine. A
job continues when you close the dashboard, sign out, or lose your connection, and the dashboard lists it above the
files, also on another device. Each instance can have 20 unfinished jobs, and two of them work at the same time.

The command line waits and shows progress. Interrupting it with Ctrl+C ends only the waiting. Add `--detach` to return
at once:

```sh
runtime file compress store-production-0 world.tar.gz world --detach --app storefront/store --env production
runtime file job list --instance store-production-0 --app storefront/store --env production
runtime file job wait <job-id>
runtime file job cancel <job-id>
```

If a job is cancelled or fails:

- A copy, an archive, or a fetched file is either complete or not there at all.
- A deletion puts back whatever it has not erased yet. If something is already gone, the job is marked as partly done.
- An archive that was being unpacked can leave some of its files, and the job is then marked as partly done.

If the agent is not connected, a job waits, and so does your cancellation. A job ends after 24 hours at the latest.
Runtime keeps the list for 30 days and the [audit log](/docs/runtime/security/audit-log) for longer. If a job ends with
`outcome_unknown`, the agent stopped at a moment when nobody could tell whether the change was complete, so check the
files before you repeat it.

Jobs need an agent of the same version or later. Runtime refuses to start one on an older agent and asks you to update
it.

### Changing a managed file

A change to a managed file is refused at first:

```text
The active release owns "nightly.sh". Change it through a draft, or allow drift for this change.
```

The reason is that the next deployment would replace your change, and nobody would know what you had found out. If the
change should last, [publish it](/docs/runtime/configuration/drafts-and-review). To try something out on one instance
nevertheless, add `--managed`:

```cli
runtime file write web-production-0 conf/site.conf -f site.conf --managed --app storefront/web --env production
```

This also needs `config.write`, and is refused if a policy requires [approval](/docs/runtime/security/approvals) for
such changes. The file then counts as different from the configuration. The next deployment makes a copy of it on the machine and restores the
version from the release, unless [Live changes](/docs/runtime/loop) is set up to take the change over into the configuration.

## If a change is refused as busy

File changes and deployments never happen at the same time. If you receive `instance_busy`, a deployment is replacing
files at this moment. Wait until it is finished and try again.
