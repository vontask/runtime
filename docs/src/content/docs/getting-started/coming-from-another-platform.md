---
title: Coming from another platform
description: How Runtime compares with Docker Compose, Ansible, Pterodactyl, and Pelican, and what does not carry over.
status: available
sidebar:
    order: 6
---

If your applications already run somewhere, the question is less what Runtime can do than what would change and what you
would lose. This page answers it for four common starting points. There is no automatic import of an existing
installation from any of them, so moving means describing each application once and bringing its data over yourself.

## Docker Compose

Compose describes several containers of one machine in a file, and you run it on that machine. Runtime describes
applications for many machines, keeps every version of that description, and has agents carry it out. A Compose setup on
one machine that rarely changes gains little from the move.

| In Compose | In Runtime |
| --- | --- |
| A service | An [application](/docs/runtime/concepts/applications-and-instances) with one container for each instance |
| `docker-compose.override.yaml`, several `-f` files | Groups and environments, whose values [inheritance](/docs/runtime/concepts/inheritance) combines |
| `.env` and `environment` | Variables and secrets, used in the workload's `environment` or in files |
| Bind-mounted configuration files | Files that belong to the release and are replaced with it |
| `healthcheck` | `readiness`, which decides whether a deployment succeeded |
| `docker compose up` | A deployment, which returns to the previous release if the new one does not become ready |

What does not carry over:

- **There is no shared network.** Compose lets services reach each other by name. Runtime publishes ports on the machine,
  and applications have to use its address.
  [Private networks](/docs/runtime/applications/private-networks) are planned.
- **There is no start order.** Nothing corresponds to `depends_on`, so an application has to wait for its database
  itself.
- **A volume belongs to one instance.** Two applications cannot share a named volume.
- **Images are not built.** Build them in your pipeline and push them to a registry.

A provider that runs an [existing Compose file](/docs/runtime/deployment/docker-compose) is planned. Until then, keeping
a database in Compose beside applications managed by Runtime is a reasonable arrangement.

## Ansible

Ansible runs tasks on machines in order, from your computer or a pipeline. It can do almost anything to a machine and
remembers nothing afterwards. Runtime only manages applications, but it knows at all times what should run, what does
run, and who changed it.

| In Ansible | In Runtime |
| --- | --- |
| Inventory groups, `group_vars`, and `host_vars` | Groups, applications, and environments. Values belong to applications and never to machines |
| `template` with Jinja2 | Template files, which only replace `${name}` and have no conditions or loops |
| `lineinfile`, `blockinfile` | [Patches](/docs/runtime/configuration), which change a value by its position in YAML, JSON, TOML, or properties files |
| Vault | Secrets, encrypted by the server and given only to the agent that needs them |
| `--check --diff` | The preview and the difference of a draft |
| `serial` | The number of instances that may be unavailable during a deployment |

Runtime does not replace Ansible for packages, users, firewalls, or the installation of Docker. The two work well
together: Ansible prepares the machine and starts the agent, and Runtime takes over from there.

Templates with logic have no counterpart. Move the decision into the structure instead, for example by giving an
environment or application its own value, or generate the file before you publish it.

## Pterodactyl and Pelican

Both panels manage game servers one at a time, and are made for people who each look after their own. Runtime is made for
the case where many servers share their configuration, and where a change should be reviewed, released, and undone for
all of them together.

| In a panel | In Runtime |
| --- | --- |
| Node with Wings | Machine with an [agent](/docs/runtime/concepts/agents) |
| Server | Instance of an application |
| Egg | Template with versions. An exported Egg [can be imported](/docs/runtime/configuration/importing-eggs), with a report of what could not be converted |
| Startup variables | Variables, which groups and environments can share |
| Console and file manager | Console and files of an instance, with their own permissions |
| Subusers | Roles for a workspace, a group, an application, or one instance |

You do not have to replace the panel. An agent can work through Pterodactyl 2.x or Pelican 1.x on the same machine, so
that the panel keeps running the servers while Runtime manages their files and releases.

If you wanted to replace it today, you would miss these:

- **Backups and schedules.** Runtime has neither for applications yet.
- **SFTP.** Files are reached through the dashboard, the client, and the API.
- **Databases for a server.** Runtime does not create them.
- **Migration.** Moving an installation with its data is
  [planned](/docs/runtime/getting-started/coming-from-pterodactyl-or-pelican).

## Moving one application first

Whatever you come from, begin with an application that you can afford to stop:

1. Describe it in Runtime with the image and files that it uses now, and compare the preview with the original files.
2. Stop the original, so that two copies never write to the same data or connect with the same account.
3. Deploy it through Runtime, copy its data into the instance, and restart it.
4. Keep the original, stopped, until you are satisfied. To go back, stop the instance in Runtime and start the original
   again. Whatever the application has written in the meantime is then only in the instance.
