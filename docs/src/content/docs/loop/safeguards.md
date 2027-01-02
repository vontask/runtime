---
title: Safeguards
description: Protection against frequent, conflicting, and destructive changes, and against publishing a secret.
status: experimental
sidebar:
    order: 30
---

Runtime can publish live changes without a person, so it stops when a change looks wrong. Each of these decisions is shown with its
reason in the dashboard, the CLI, and the API.

| Situation | What Runtime does |
| --- | --- |
| A file changes very often | Publishes only the latest content now and then, and names the keys that change most |
| A file keeps returning to earlier content | Stops using its changes until it has been quiet. Two writers are probably fighting over it |
| A change removes more than half of a file | Holds the change until somebody decides |
| Many managed files disappear from an instance | Suspends live changes for the application in that environment until somebody ends the suspension or a deployment succeeds. Until then, no file is restored either |
| An application overwrites a restored file again | The agent waits longer before each further restoration |

## Secrets

The agent knows where a secret was inserted into a file. If such a value changes, or a secret appears anywhere else in a
changed file, the change is withheld. It is listed with the path and the reason, and the value stays on the machine.
Content that looks like a credential is withheld in the same way. The server examines everything it receives once more.

### Decide about one credential

Open the live change in the dashboard. Each credential that stayed on the machine offers the decisions that you may
take:

| Decision | Result |
| --- | --- |
| Store as secret | The value moves from the machine into a new secret, and the configuration refers to it |
| Use existing secret | The configuration refers to a secret that you choose. Its value replaces the one on the machine with the next deployment |
| Update the secret | The changed value becomes the next version of the secret that the file already uses |
| Not a credential | A detection rule allows this key in this file. The value then becomes ordinary, readable configuration |

Runtime never shows the value and does not tell you whether an existing secret is the same. If the secret that you
update is used elsewhere, the dashboard lists those places and asks you to confirm them. Storing and updating wait until
the agent has sent the value, and the page shows when that is done. If the file changes in the meantime, the decision is
refused and you can look at the new content.

You can do the same from the command line. The list shows which decisions are open and the digest that a decision has to
repeat:

```sh
runtime loop credentials <change-id>
runtime loop credential <change-id>@<digest> --key "database > password" --decision adopt --reason "New database"
```

Each decision appears in the audit log without the value.

### Let a policy decide

A policy can set `credentials` to `adopt`. Runtime then stores a credential that it finds in a structured file as an
encrypted secret, and publishes the change with a reference to it. The value travels separately from the change and never
appears in a draft, a log, or the audit log.

Detection recognises known formats and suspicious keys, so it can miss a credential that looks like ordinary text. Keep
credentials in [secrets](/docs/runtime/configuration) from the start.
