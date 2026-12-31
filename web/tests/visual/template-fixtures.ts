import type {Schema} from "../../src/api/client";

import {ago, operation, principal, uuid, type listings} from "./fixtures";

/** Templates of the fictional operator, and what the server makes of an exported Egg. */

const MIB = 1024 ** 2;
const GIB = 1024 ** 3;

const {user} = principal();
const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: user!.name};
const jonas: Schema<"Actor"> = {kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"};

const SCRIPT = `#!/bin/bash
set -eu

cd /mnt/server

echo "Looking up Blockfield \${GAME_VERSION}"
curl --fail --silent --show-error --location \\
    --output "\${SERVER_JARFILE}" \\
    "https://downloads.blockfield.example/v2/\${GAME_VERSION}/server.jar"

echo "eula=true" > eula.txt
`;

export const EGG = `{
    "meta": {"version": "PTDL_v2", "update_url": null},
    "name": "Blockfield server",
    "startup": "java -Xmx{{SERVER_MEMORY}}M -jar {{SERVER_JARFILE}}"
}`;

const variables: Schema<"TemplateVariable">[] = [
    {
        name: "server-jarfile",
        title: "Server JAR",
        description: "The file that the installation writes and the server runs.",
        type: "text",
        default: "server.jar",
        required: true,
        pattern: String.raw`^([\w\d._-]+)(\.jar)$`,
    },
    {
        name: "game-version",
        title: "Game version",
        description: "A version such as 1.21.4, or latest.",
        type: "text",
        default: "latest",
        required: true,
        maxLength: 20,
    },
    {name: "server-name", title: "Server name", type: "text", required: true, minLength: 3, maxLength: 40},
    {name: "max-players", title: "Most players", type: "integer", default: "60", minimum: 1, maximum: 500},
    {name: "difficulty", title: "Difficulty", type: "choice", default: "normal", choices: ["easy", "normal", "hard"]},
    {name: "rcon-password", title: "Remote console password", type: "secret", required: true},
];

const install: Schema<"Procedure"> = {
    image: "ghcr.io/blockfield/installer:12",
    command: ["/bin/bash"],
    script: SCRIPT,
    user: "0:0",
    mount: "/mnt/server",
    environment: {GAME_VERSION: "${game-version}", SERVER_JARFILE: "${server-jarfile}"},
};

export const definition: Schema<"TemplateDefinition"> = {
    workload: {
        image: "ghcr.io/blockfield/java:21",
        mount: "/home/container",
        ports: [{name: "primary", container: 25_565}, {name: "primary-udp", container: 25_565, protocol: "udp"}],
        environment: {STARTUP: "java -Xmx{{SERVER_MEMORY}}M -jar {{SERVER_JARFILE}}", TZ: "UTC"},
        resources: {memoryBytes: GIB},
        readiness: {kind: "console", pattern: "Done \\([0-9.]+s\\)!", timeoutSeconds: 900},
        install,
        stop: {input: "stop"},
        settings: [
            {
                path: "server.properties",
                patch: {
                    operations: [
                        {op: "set", path: ["server-port"], value: "25565"},
                        {op: "set", path: ["max-players"], value: "${max-players}"},
                    ],
                },
            },
        ],
    },
    files: [
        {path: "config/welcome.txt", text: "Welcome to ${server-name}\n", template: true},
        {path: "server-icon.png", base64: "iVBORw0KGgo".repeat(400)},
    ],
    variables,
};

const FINDINGS: readonly (readonly [Schema<"TemplateFinding">["outcome"], string, string])[] = [
    ["converted", "docker_images", "The application uses ghcr.io/blockfield/java:21."],
    [
        "changed", "docker_images.Java 17",
        "A template has one image. Set image in the workload of an application to use ghcr.io/blockfield/java:17.",
    ],
    [
        "converted", "startup",
        "The image receives the command in STARTUP, as it does from both panels. An image that does not read STARTUP "
            + "needs a command in the workload.",
    ],
    [
        "changed", "scripts.installation",
        "The script always starts with an empty directory, must finish within 30 minutes, and has failed when it ends "
            + "with an error. Both panels ignore how it ends.",
    ],
    [
        "changed", "ports",
        "An Egg does not say which ports it uses. The application listens on port 25565 for TCP and UDP. Each "
            + "instance gets its own port on the machine, so a server that announces its port needs a fixed host port.",
    ],
    [
        "changed", "variables.RCON_PASSWORD",
        "Its default was left out, because a template must not contain a secret.",
    ],
    ["converted", "variables.MAX_PLAYERS", "It is the variable max-players of type integer."],
    ["converted", "config.stop", "An application that does not stop in time is ended, as stopSeconds says."],
    [
        "converted", "config.files.server.properties",
        "Values set before every start: 2. The rest of the file belongs to the application.",
    ],
    [
        "unsupported", "config.files.config.yml.listeners[0].host",
        "Runtime cannot change every entry of a list or mapping at once, so this value is not set.",
    ],
    ["unsupported", "features", "Dialogs of the panels for these features do not exist."],
    ["unsupported", "<img src=x onerror=alert(1)>", "Whatever an Egg contains is shown as text."],
];

export const report: Schema<"TemplateFinding">[] = FINDINGS.map(([outcome, field, message]) =>
    ({outcome, field, message}));

export const conversion: Schema<"TemplateConversion"> = {
    name: "Blockfield server",
    description: "A survival server for Blockfield, with an installation that downloads the chosen version.",
    origin: "PTDL_v2",
    definition,
    report,
};

export const templates: Schema<"Template">[] = [
    {
        id: uuid("template/blockfield"),
        scopeId: uuid("games"),
        name: "Blockfield server",
        description: conversion.description,
        latestVersion: 3,
        createdAt: ago(60 * 24 * 60),
        updatedAt: ago(60 * 20),
    },
    {
        id: uuid("template/bot"),
        scopeId: uuid("bots"),
        name: "Discord bot",
        description: "The runtime, health check, and log settings that every bot shares.",
        latestVersion: 1,
        createdAt: ago(60 * 24 * 30),
        updatedAt: ago(60 * 24 * 30),
    },
];

export const archivedTemplate: Schema<"Template"> = {
    id: uuid("template/legacy"),
    scopeId: uuid("root"),
    name: "Legacy proxy",
    description: "",
    latestVersion: 7,
    createdAt: ago(60 * 24 * 300),
    updatedAt: ago(60 * 24 * 90),
    archivedAt: ago(60 * 24 * 9),
};

export function templateVersion(number: number): Schema<"TemplateVersion"> {
    const imported: boolean = number === 1;

    return {
        templateId: uuid("template/blockfield"),
        version: number,
        digest: String(number).repeat(64),
        note: ["Imported from the panel", "Allow a longer first start", "Ask for a server name"][number - 1]!,
        ...(imported ? {origin: "PTDL_v2", report} : {}),
        author: imported ? jonas : mira,
        createdAt: ago(60 * 24 * 20 * (4 - number)),
        definition: number === 3
            ? {...definition, workload: {...definition.workload, install: {...install, timeoutSeconds: 1200}}}
            : {...definition, variables: variables.filter(({name}) => name !== "server-name")},
    };
}

export const templateUses: Schema<"TemplateUse">[] = [
    {entryId: uuid("use/north"), scopeId: uuid("northreach"), scopePath: "/games/survival/northreach", version: 2},
    {
        entryId: uuid("use/arena"),
        scopeId: uuid("arena"),
        scopePath: "/games/arena",
        environmentId: uuid("events"),
        version: 3,
    },
];

export const reinstalled: Schema<"Operation"> = {
    ...operation,
    id: uuid("operation/reinstall"),
    kind: "reinstall",
    attempt: 1,
    attempts: [],
    events: ([
        ["install", "started", "Running the installation in a container of its own."],
        [
            "install",
            "output",
            "Looking up Blockfield 1.21.4\n  % Total    % Received  Time\n 38 48.1M   38 18.3M  0:00:06\n"
                + "100 48.1M  100 48.1M  0:00:11\n<b>Markup is text here as well</b>",
        ],
        ["install", "output", "(212 lines were left out)\nVerified server.jar"],
        ["install", "succeeded", "The installation is complete."],
        ["stop", undefined, "Stopped the previous container in 4 s."],
        ["start", undefined, "Started the container."],
    ] as const).map(([stage, phase, message], index) => ({
        attempt: 1, sequence: index + 1, stage, message, at: ago(2.6 - index * 0.3),
        ...(phase === undefined ? {} : {procedure: {name: "install", phase}}),
    })),
};

function volumeEntry(name: string, kind: "file" | "folder", size: number): Schema<"FileEntry"> {
    return {
        name, kind, size, modifiedAt: ago(2), executable: false, mode: kind === "folder" ? 0o755 : 0o644,
        managed: false, drifted: false, rendered: false,
    };
}

/** What the volume `world` holds. */
export const volumeListings: typeof listings = {
    "": {
        path: "",
        truncated: false,
        entries: [
            volumeEntry("region", "folder", 0),
            volumeEntry("playerdata", "folder", 0),
            volumeEntry("level.dat", "file", 2914),
            volumeEntry("session.lock", "file", 3),
            volumeEntry("generation.yaml", "file", 188),
        ],
    },
    region: {
        path: "region",
        truncated: false,
        entries: [volumeEntry("r.0.0.mca", "file", 8.4 * MIB), volumeEntry("r.0.-1.mca", "file", 7.9 * MIB)],
    },
};
