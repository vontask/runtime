---
title: Console
description: Reading the output of an instance, searching what it printed before a crash, and sending commands to it.
status: experimental
sidebar:
    order: 4
---

The console shows what an application prints, and can type a line into it. The agent records the output all the time,
whether or not somebody is watching, so you can still read after a crash what led to it.

## Reading

In the dashboard, open the instance and choose its console. With the client, follow the output as it appears:

```cli
runtime console follow web-production-0 --app storefront/web --env production --tail 50
```

Or search what was recorded:

```cli
runtime console history web-production-0 --app storefront/web --env production --search "timeout"
```

For each instance, the agent keeps the latest 8 MiB, and nothing older than 7 days. The output stays on the machine. If
you need it longer or want to search several applications together, send it from the application to a logging system of
its own.

An application that prints more than about 1 MiB a second loses lines. The console then shows how many. It also marks
places where output may be missing because it was deleted before the agent could read it, for example when a container
was replaced while the agent was not running.

Programs often hold back output when they are not connected to a terminal, so that it appears late or not at all. Many
languages have a setting for this. For Python, it is the environment variable `PYTHONUNBUFFERED=1`.

## Sending a command

```cli
runtime console send survival-production-0 "save-all" --app community/survival --env production
```

The line goes to the standard input of the program. Only programs that read it react, such as game servers. A web
service usually ignores it. It is not a shell inside the container, and Runtime does not offer one.

If the connection breaks while you are sending, the command may or may not have arrived. Look at the output before you
repeat it.

## Who may use it

`console.read` allows reading and `console.write` sending. The role `operator` has both. To let somebody read the output
and nothing more, use a [custom role](/docs/runtime/security/permissions#custom-roles).

The audit log records who opened a console and who sent a command, but not its text, since that could contain a
password.

Values of the application's secrets appear as `[redacted]`. This protects against accidents and
[not against intent](/docs/runtime/security/protecting-secrets#what-redaction-cannot-do). Commands can do whatever the
program offers. On a game server with an operator console, this includes a great deal.

The console is available for the provider `docker`. In Pterodactyl and Pelican, commands can be sent, and you read the
output in the panel.
