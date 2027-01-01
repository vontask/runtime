---
title: Safeguards
description: Protection against frequent, conflicting, and destructive changes, and against publishing a secret.
status: experimental
sidebar:
    order: 30
---

Loop can publish without a person, so it stops when a change looks wrong. Each of these decisions is shown with its
reason in the dashboard, the CLI, and the API.

| Situation | What Loop does |
| --- | --- |
| A file changes very often | Publishes only the latest content now and then, and names the keys that change most |
| A file keeps returning to earlier content | Stops using its changes until it has been quiet. Two writers are probably fighting over it |
| A change removes more than half of a file | Holds the change until somebody decides |
| Many managed files disappear from an instance | Suspends Loop for the application in that environment until somebody ends the suspension or a deployment succeeds. Until then, no file is restored either |
| An application overwrites a restored file again | The agent waits longer before each further restoration |

## Secrets

The agent knows where a secret was inserted into a file. If such a value changes, or a secret appears anywhere else in a
changed file, the change is withheld. It is listed with the path and the reason, and the value stays on the machine.
Content that looks like a credential is withheld in the same way. The server examines everything it receives once more.

A policy can set `credentials` to `adopt`. Runtime then stores a credential that it finds in a structured file as an
encrypted secret, and publishes the change with a reference to it. The value travels separately from the change and never
appears in a draft, a log, or the audit log.

Detection recognises known formats and suspicious keys, so it can miss a credential that looks like ordinary text. Keep
credentials in [secrets](/docs/runtime/configuration) from the start.
