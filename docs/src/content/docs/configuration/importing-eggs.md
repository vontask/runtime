---
title: Import an Egg
description: How to turn an exported Egg from Pterodactyl or Pelican into a template, and how to read the report of the conversion.
status: experimental
sidebar:
    order: 8
---

Pterodactyl and Pelican describe applications with Eggs. Runtime can convert an exported Egg into a
[template](/docs/runtime/configuration/templates). Some parts of an Egg have no equivalent, so every import comes with a
report that says what behaves as before, what behaves differently, and what has no effect.

The import converts the description only. Servers, their files, and their databases stay in the panel.

## Requirements

- The Egg, exported from the panel as JSON or YAML. Exports of Pterodactyl (`PTDL_v1`, `PTDL_v2`) and Pelican
  (`PLCN_v1` to `PLCN_v3`) are supported.
- The port on which the application listens, because an Egg does not contain it. The import assumes 25565 otherwise.

## Preview and import

Read the report before you store anything:

```cli
runtime template import egg.json --scope community --port 28015 --preview
```

Each line of the report has an outcome:

| Outcome | Meaning |
| --- | --- |
| `converted` | It behaves as it does in the panel |
| `changed` | It works differently, or you have to decide something |
| `unsupported` | It has no effect in Runtime |

If the result suits you, repeat the command without `--preview`. In the dashboard, the import is under **Applications**, then **Templates**.

## What to check

- **The installation script.** The import runs none of it, but the first deployment does, in a container of its own. An
  Egg from somebody else is a program from somebody else. Read the script first.
- **Secrets.** Runtime recognises them only by the names of variables, such as `RCON_PASSWORD`. A credential with an
  unremarkable name becomes an ordinary variable that everybody with access to the configuration can read.
- **Memory.** An Egg does not say how much the application needs. The template reserves 1 GiB, which you can replace in
  each application.
- **Variables that the panel sets.** The application still receives `SERVER_PORT`, `SERVER_MEMORY`, `P_SERVER_UUID`, and
  the others, which follow the ports and limits of its workload.
  [Variables of Pterodactyl and Pelican](/docs/runtime/configuration/variables#variables-of-pterodactyl-and-pelican)
  lists them.
- **Images.** A template has one image, the first of the Egg. The report lists the others.
- **Changes to configuration files.** Changes to YAML, JSON, and properties files become
  [settings](/docs/runtime/configuration/patches#files-that-the-application-owns) of the workload. Changes to other kinds
  of files, and those with wildcards or list positions, are not converted.

When a newer version of the Egg appears, import it with `--template` and the name of the template. It becomes the next
version, and no application changes until you [upgrade it](/docs/runtime/configuration/templates#upgrading-an-application).
