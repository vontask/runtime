---
title: Git integration
description: Connecting a Git repository to Runtime's drafts without bypassing validation, permissions, or revisions.
status: planned
sidebar:
    order: 20
---

Configuration already lives in Runtime as drafts and immutable revisions, and Runtime already imports assets that a
repository references through DVC pointers. A general connection to a Git repository is planned and does not work yet.

Such a connection would bring changes from a repository into Runtime, while still requiring validation, permissions, and
published revisions, so that Git could never bypass the rules that govern a change. The planned behaviour is listed
under [milestone 4](https://github.com/vontask/runtime/blob/main/ROADMAP.md#4-versioned-storage-and-inheritance) of the
roadmap.
