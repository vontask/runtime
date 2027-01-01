---
title: A chat bot
description: A Discord bot that publishes no port, keeps its token in a secret, and is ready only once it has signed in.
status: experimental
sidebar:
    order: 2
---

A bot connects to a chat service and waits for messages. It publishes no port, so nothing can ask it whether it works,
and it is useless without its token. This example runs a small Discord bot that answers the command `/hello`.

You need a workspace with the environment `production`, an agent on a machine that can reach the internet, and a bot
with a token from the [Discord developer portal](https://discord.com/developers/applications). Invite it to a server
with the scopes `bot` and `applications.commands`.

:::note
For this page, the example was run with an invented token, up to the point at which Discord's library refuses it. The
answer to `/hello` has not been tested.
:::

## 1. Store the token

Whoever has the token controls the bot, so it does not belong in a file or an ordinary variable. Save it to `token.txt`,
store it, and delete the file:

```sh
runtime group create community
runtime application create community/helper --name "Helper bot"
runtime secret create helper-token --scope community/helper --env production < token.txt
rm token.txt
```

The secret is limited to `production`. A bot for testing should have a token of its own. Two programs with the same
token would both receive every message and answer twice.

## 2. Write the bot

`bot.js` prints a line as soon as it has signed in, which Runtime will wait for:

```js
const { Client, Events, GatewayIntentBits, SlashCommandBuilder } = require("discord.js");

const client = new Client({ intents: [GatewayIntentBits.Guilds] });
const hello = new SlashCommandBuilder().setName("hello").setDescription("Says hello");

client.once(Events.ClientReady, async ({ application, user }) => {
    await application.commands.set([hello]);
    console.log(`Logged in as ${user.tag}`);
});

client.on(Events.InteractionCreate, async interaction => {
    if (interaction.isChatInputCommand() && interaction.commandName === "hello") {
        await interaction.reply(process.env.GREETING);
    }
});

process.on("SIGTERM", async () => {
    await client.destroy();
    process.exit(0);
});

client.login(process.env.DISCORD_TOKEN);
```

## 3. Describe how it runs

`workload.yaml`:

```yaml
image: node:22-alpine
command: [node, /app/bot.js]
mount: /app
environment:
  DISCORD_TOKEN: ${discord.token}
  GREETING: ${greeting}
install:
  script: npm install --no-audit --no-fund discord.js@14
readiness:
  kind: console
  pattern: "^Logged in as"
  timeoutSeconds: 60
stopSeconds: 15
crash:
  restarts: 5
  periodSeconds: 600
resources:
  memoryBytes: 134217728
  cpuMillis: 100
```

Three parts matter for a bot:

- **`readiness` waits for the sign-in.** A bot with a wrong token starts without a problem and ends a moment later.
  Without this check, the deployment would count as a success.
- **`crash` limits restarts.** Discord restricts how often a bot may sign in, so a broken bot should not try it all
  night.
- **There are no `ports`.** The bot opens the connection itself.

## 4. Publish and deploy

```sh
runtime draft create "Add the helper bot"
runtime draft set workload "Add the helper bot" community/helper -f workload.yaml
runtime draft set file "Add the helper bot" community/helper bot.js -f bot.js
runtime draft set variable "Add the helper bot" community/helper discord.token \
  --secret helper-token --env production
runtime draft set variable "Add the helper bot" community/helper greeting --value "Good to see you."
runtime draft publish "Add the helper bot"

runtime target set community/helper --env production --provider docker --replicas 1
runtime deploy community/helper --env production --wait
```

If the workspace has other environments, publishing fails with `variable_undefined`, because `discord.token` is not
defined there. Create a secret and a variable for each of them as well.

Keep the number of instances at 1. Discord would deliver each message to both of two.

## If the bot does not sign in

The deployment fails and says that the application stopped too early:

```text
helper-production-0: the application stopped before it was ready: exited with code 1. Afterwards, there is no last
known good release, so the instance was left stopped
```

The console still has the reason:

```cli
runtime console history helper-production-0 --app community/helper --env production
```

```text
DiscordjsError [TokenInvalid]: An invalid token was provided.
```

Create a new token in the developer portal, add it as a
[new version of the secret](/docs/runtime/configuration/secrets#replacing-a-secret), and deploy again. Later deployments
are safer than the first one: if a new version of the bot does not sign in, the previous one returns.

## Adapt it

**Data.** A bot that remembers something needs a [volume](/docs/runtime/applications/volumes), for example for a SQLite
database.

**A bot in a Git repository.** Runtime's source contains the template `deploy/templates/discord-bot.json`. It fetches a
public repository and installs its packages, so you enter only the repository, the branch, and the token.
[A game server](/docs/runtime/configuration/examples/game-server) shows how to use a template.

**Other services.** The same workload suits bots for Matrix, Telegram, or Slack. Change the package and the line that
`readiness` waits for.
