---
title: Databases
description: Recording databases and other data services, binding them to applications, and rotating their credentials.
status: planned
sidebar:
    order: 40
---

A database here, called a datastore in the API and CLI, would be any service that keeps data for applications. Runtime is planned to record one of any
engine with its endpoint, named outputs, and owner, bind it to an application as variables or files, and list everything
that uses it before removal or rotation. Drivers for common engines would create, adopt, archive, and remove databases
and accounts. This does not work yet.

The planned behaviour is listed under [Datastores](https://github.com/vontask/runtime/blob/main/ROADMAP.md#datastores) of
the roadmap.
