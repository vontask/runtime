---
title: Readiness and shutdown
description: Telling Runtime when an application works, how long that may take, and how to stop it without losing data.
status: experimental
sidebar:
    order: 2
---

Runtime decides by one check whether a deployment succeeded. Without it, a container that starts and then fails to reach
its database counts as a success, and the rollout continues until every instance is broken. Describe the check in the
workload, and choose one that fails when the application cannot do its work.

## Checks

| `kind` | The application is ready when | Suits |
| --- | --- | --- |
| `running` | It has started. This is the default | Programs that offer nothing to ask |
| `tcp` | It accepts a connection on `port` | Databases |
| `http` | A request to `path` on `port` returns a status from 200 to 399 | Web services |
| `console` | A line of its output matches `pattern` | Bots, workers, and game servers that say when they are done |

```yaml
readiness:
  kind: http
  port: web
  path: /health
  timeoutSeconds: 90
```

`port` is the name of a port from the workload's `ports`. `pattern` is a regular expression in the syntax of
[RE2](https://github.com/google/re2/wiki/Syntax), and only output since the latest start counts:

```yaml
readiness:
  kind: console
  pattern: "Logged in as .+"
  timeoutSeconds: 60
```

`timeoutSeconds` is the time within which the check has to succeed once. Measure how long the application takes at its
slowest start, which is usually the first one on a new machine, and add a margin. A limit that is too short turns a slow
start into a failed deployment.

### What to check

A path that always answers "ok" proves little more than a connection. Let it verify what the application cannot do
without, for instance with a query to its database. Leave out services that it can miss for a while, since their outage
would otherwise block deployments that have nothing to do with them.

Runtime uses the check after a start. It does not restart an application that stops working later but keeps running, so
monitor that separately.

## Shutdown

An application receives a signal when it is to stop, and is killed if it has not ended after `stopSeconds`:

```yaml
stop:
  signal: SIGINT
stopSeconds: 30
```

Without `stop`, it receives the signal that its image defines, usually `SIGTERM`. Some programs expect a command on
their console, which `input` sends:

```yaml
stop:
  input: stop
stopSeconds: 90
```

Set `stopSeconds` to what the application needs for its longest shutdown, such as finishing a job or saving a world. It
is an upper limit, so an application that ends earlier is replaced earlier.

A common mistake is an image that starts the program through a shell. The shell receives the signal and does not pass it
on, so the program is killed every time after the whole waiting period. If each deployment takes about `stopSeconds`
longer than expected, this is the likely cause. Begin the command with `exec`, or use an image that starts the program
directly.

## After a crash

An application that ends by itself is started again. Without further settings Docker repeats this without a limit, at
growing intervals. A policy limits it, so that a broken application does not restart all night:

```yaml
crash:
  restarts: 5
  periodSeconds: 600
```

After five restarts within ten minutes, the next crash leaves the instance `failed` until somebody starts or deploys it.
With `ignoreClean: true`, an exit with code 0 counts as intended and is not followed by a restart.

`runtime instance crashes` lists the last crashes with their exit codes, and the dashboard also shows the end of the
output:

```cli
runtime instance crashes web-production-0 --app storefront/web --env production
```

Exit code 137 means that the application was killed, most often because it reached its
[memory limit](/docs/runtime/applications/limits).
