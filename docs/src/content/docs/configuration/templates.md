---
title: Templates
description: How to describe a kind of application once, use it with typed values, and upgrade each application when you choose.
status: experimental
sidebar:
    order: 7
---

A template describes a kind of application: the image and command, how it is installed, how to recognise that it is
ready, and which values somebody has to choose. An application that uses the template supplies those values and can
replace any other part.

A group can also share a workload, which is the simpler choice for applications that belong together and change
together. A template suits applications that have only their kind in common. Its values have types and rules, and every
application decides for itself when to move to a new version.

## Adding a template

Runtime's source contains two definitions in `deploy/templates`, one for a Minecraft server with Paper and one for a
Discord bot in Node.js. A template belongs to a place and can be used there and beneath it:

```cli
runtime template create "Minecraft Paper" --scope community -f deploy/templates/minecraft-paper.json
```

## Using a template

`runtime template use` adds the template and its values to a draft:

```cli
runtime draft create "Add the survival server"
```

```cli
runtime template use "Minecraft Paper" "Add the survival server" community/survival --set accept-eula=true --set max-players=40
```

`--set` gives an ordinary value, and `--secret` names a stored [secret](/docs/runtime/configuration/secrets). Preview
and publish the draft like any other. If a required value is missing or breaks a rule, the publication is refused:

| Code | Reason |
| --- | --- |
| `variable_required` | The template needs this value, and nobody has set it |
| `variable_invalid` | The value has the wrong type or breaks a rule, or a secret was given as plain text |
| `template_unavailable` | The version does not exist, or the template belongs to an unrelated place |

## Changing what a template provides

The template lies beneath every layer, so each of your entries takes precedence over it. To change a part of the
workload, such as the memory or a port, add a workload entry with only that part.

**Add your own workload entry before you use the template in the same place.** The template's name and version are
stored in that entry. `runtime template use` keeps what the entry contains, while `runtime draft set workload` replaces
all of it, and with it the connection to the template. If that has happened, run `runtime template use` again.

## The types of values

A definition is a JSON or YAML file with a `workload`, `files`, and `variables`, each of which is optional. Every
variable has a type:

| Type | Accepts | Rules |
| --- | --- | --- |
| `text` | Any text | `minLength`, `maxLength`, and `pattern`, a regular expression |
| `integer`, `number` | A number | `minimum`, `maximum` |
| `boolean` | `true`, `false`, `1`, or `0` | |
| `choice` | One of the texts in `choices` | |
| `secret` | Only a stored secret | No default is possible |

Everybody who can use the template can read its definition, so it must not contain credentials.

## Upgrading an application

Versions of a template never change. `runtime template add` stores a new one, and applications stay on theirs:

```cli
runtime template add "Minecraft Paper" -f minecraft-paper.json --note "Allow more memory"
```

`runtime template uses` shows which application has which version. To upgrade one, use the template again in a draft,
without repeating values that stay the same. The draft's difference shows exactly what the new version changes for that
application.
