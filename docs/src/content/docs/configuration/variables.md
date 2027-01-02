---
title: Variables
description: How to define a value once, use it in files and in the workload, and vary it between applications and environments.
status: available
sidebar:
    order: 4
---

A variable gives a value a name. You need one when the same value occurs in several places, when it differs between
environments, or when it is a [secret](/docs/runtime/configuration/secrets), which never appears in a file directly. If a
value occurs in one file only and never varies, write it into the file.

## Defining a variable

Names consist of lowercase letters, digits, and hyphens, and dots can divide them into parts:

```cli
runtime apply shop log-level --kind variable --value info -m "Set the log level"
```

Variables are inherited like files. The most specific definition wins, and `--env` limits one to an environment:

```cli
runtime apply shop log-level --kind variable --value debug --env staging -m "Log more in staging"
```

**Everybody who can read the configuration can read these values.** Store credentials as secrets instead.

## Using a variable

Write `${name}` where the value belongs. Runtime replaces it in these places:

- Files that are marked as templates, with `--template` or **Fill in variables**
- The `environment` of the workload, and of its installation and other procedures
- The values in the workload's `settings`
- The arguments, address, headers, body, and console input of deployment hooks

This workload passes the value to the application as an environment variable:

```yaml
environment:
  LOG_LEVEL: ${log-level}
```

The `command` of a workload and the text of its scripts are never changed, because a value could then alter the program
that runs. Pass the value through `environment`, and let the script read it from there.

## Values that Runtime provides

Some values exist only once an instance has a machine. Their names begin with `runtime.`, and you can use them like your
own:

| Name | Value |
| --- | --- |
| `runtime.instance.id`, `runtime.instance.name` | The instance's identifier, and its readable name such as `web-production-0` |
| `runtime.instance.ordinal` | The number of the instance within its application, beginning with 0 |
| `runtime.agent.id`, `runtime.agent.name` | The agent that runs the instance |
| `runtime.machine.address` | The address of the machine |
| `runtime.port.<name>` | The port on the machine for the workload's port of that name |
| `runtime.memory.limit` | The memory that the application may use, in MiB, if the workload limits or reserves any |

An application that registers itself with a proxy can announce
`${runtime.machine.address}:${runtime.port.http}`, for example, even though the port is chosen only on the machine.

### Variables of Pterodactyl and Pelican

Images and programs made for these panels expect variables that the panel sets without being asked. To supply the same
ones, set `panelVariables` in the workload, or choose **Supply** under **Panel compatibility** in the workload's
settings. Templates that were [imported from an Egg](/docs/runtime/configuration/importing-eggs) already do this.

```yaml
panelVariables: true
```

| Variable | Value |
| --- | --- |
| `SERVER_IP`, `SERVER_PORT` | Where the program has to listen: `0.0.0.0`, and the container port named `primary`, or else the first one |
| `SERVER_MEMORY` | The memory limit in MiB, or `0` without a limit |
| `P_SERVER_UUID` | The [server UUID](#keeping-the-uuid-of-a-server) of the instance |
| `P_SERVER_LOCATION` | The label `location` of the agent, or nothing |
| `P_SERVER_ALLOCATION_LIMIT` | `0`, because the workload decides the ports |
| `TZ` | The time zone of the machine |
| `STARTUP` | The `command` of the workload, if it has one |

A variable that you set in `environment` always wins. Files can refer to the same values as `${runtime.panel.uuid}`,
`.port`, `.memory`, `.swap`, `.disk`, `.cpu`, `.io`, `.timezone`, and `.location`. Sizes are in MiB, `cpu` is a
percentage of one core, and `0` means that there is no limit.

All of these values are written when an instance is deployed. After you change a limit, a port, or the server UUID,
deploy the application. Restarting it is not enough.

### Keeping the UUID of a server

Some licences, data paths, and file names contain the UUID that a server had in its panel. Each instance has a server
UUID for them, which is the UUID of the instance itself unless you choose another. A server that is imported from a
panel keeps its original one.

Change it in the dashboard under **Settings**, then **Server UUID**, on the page of the instance, or with the CLI. This
needs permission to change the targets of the application. An empty value returns to the UUID of the instance.

```sh
runtime instance server-uuid INSTANCE 5f0c9f0e-6f8a-4b9e-9c3f-0d1f3c5f7a21
```

Two instances of a workspace can never have the same server UUID at once, so further replicas and clones get their own.
To hand one over, change or remove the instance that has it first.

## Text that looks like a variable

Only valid names are replaced, so shell expressions such as `${HOME}` and `${PORT:-8080}` stay as they are. If a file
needs the literal text `${log-level}`, write `$${log-level}`.

A name that is valid but not defined anywhere is an error. The draft cannot be published, and the message lists every
file that uses it:

```text
variable_undefined: log-level No entry defines this variable. Affected: config/service.toml.
```

Runtime checks every environment, including those to which you have never deployed. A variable that a shared file uses
therefore needs a definition for each of them, or a general one.

Values are inserted exactly as they are. A value that contains `${…}` is not replaced again, and quotation marks are not
escaped for the format of the file. A value with a quotation mark inside a quoted JSON text makes the file invalid.

## Changing a value

A new value is published like every other change and reaches an application with its next deployment. To see which
applications would change, add `--dry-run` to the command, or look at the preview of the draft. To find out which place
defines a value, use `runtime effective explain`, which
[Previews and provenance](/docs/runtime/configuration/previews-and-provenance) describes.
