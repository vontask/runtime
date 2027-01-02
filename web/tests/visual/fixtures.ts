import type {Schema} from "../../src/api/client";
import {resolveWorkload} from "../../src/features/configuration/workload-layers";

/** Responses for a fictional operator, used only to look at the interface. Application code never imports this. */

export const NOW = "2026-11-30T04:20:00Z";

const NOW_TIME: number = Date.parse(NOW);

export function ago(minutes: number): string {
    return new Date(NOW_TIME - minutes * 60_000).toISOString();
}

let sequence = 0;

/** Stable identifiers derived from a name, so addresses in the tests are readable. */
const issued = new Map<string, string>();

export function uuid(name: string): string {
    const known = issued.get(name);

    if (known !== undefined) {
        return known;
    }

    const value = `00000000-0000-7000-8000-${String(++sequence).padStart(12, "0")}`;

    issued.set(name, value);

    return value;
}

function digest(name: string): string {
    let hash = 2_166_136_261;
    let text = "";

    for (let index = 0; text.length < 64; index++) {
        for (const character of `${name}/${index}`) {
            hash = Math.imul(hash ^ character.charCodeAt(0), 16_777_619) >>> 0;
        }

        text += hash.toString(16).padStart(8, "0");
    }

    return text.slice(0, 64);
}

const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: "Mira Okafor"};
const jonas: Schema<"Actor"> = {kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"};
const pipeline: Schema<"Actor"> = {kind: "token", id: uuid("pipeline"), name: "Release pipeline"};

const ALL: Schema<"Permission">[] = [
    "config.read", "release.read", "instance.read", "operation.read", "agent.read", "secret.read", "config.write",
    "config.publish", "release.create", "deployment.create", "target.write", "instance.control", "secret.write",
    "secret.reveal", "access.manage", "token.manage", "workspace.manage", "environment.manage", "agent.manage",
    "scope.manage", "audit.read", "proposal.review", "policy.manage", "governance.override",
    "config.enforce", "console.read", "console.write", "file.read", "file.write",
    "backup.read", "backup.create", "backup.restore", "backup.delete", "schedule.manage",
    "datastore.use", "datastore.reveal", "datastore.create", "datastore.destroy",
    "config.enforce", "console.read", "console.write", "file.read", "file.write", "group.manage",
    "secret.use", "secret.declassify",
];

export const branding: Schema<"Branding"> = {revision: 1};

export const workspace: Schema<"Workspace"> = {
    id: uuid("workspace"),
    slug: "tidewater",
    name: "Tidewater",
    rootScopeId: uuid("root"),
    revision: 48,
    createdAt: ago(60 * 24 * 200),
};

export function principal(permissions: Schema<"Permission">[] = ALL): Schema<"Principal"> {
    return {
        kind: "user",
        id: uuid("mira"),
        name: "Mira Okafor",
        user: {id: uuid("mira"), email: "mira@tidewater.example", name: "Mira Okafor", administrator: true},
        workspaces: [
            {
                workspaceId: workspace.id,
                slug: workspace.slug,
                name: workspace.name,
                grants: [{scopeId: uuid("root"), role: "admin", permissions}],
                instanceGrants: [],
            },
            {workspaceId: uuid("lab"), slug: "lab", name: "Lab", grants: [], instanceGrants: []},
        ],
    };
}

function scope(name: string, slug: string, kind: Schema<"ScopeKind">, parent?: Schema<"Scope">): Schema<"Scope"> {
    return {
        id: uuid(slug),
        ...(parent === undefined ? {} : {parentId: parent.id}),
        kind,
        slug,
        name,
        path: parent === undefined || parent.path === "/"
            ? `/${kind === "root" ? "" : slug}`
            : `${parent.path}/${slug}`,
        includes: false,
        createdAt: ago(60 * 24 * 90),
    };
}

const root = scope("Tidewater", "root", "root");
const bots = scope("Discord bots", "bots", "group", root);
const games = scope("Game servers", "games", "group", root);
const survival = scope("Survival", "survival", "group", games);
const web = scope("Web", "web", "group", root);

const apps = {
    moderation: scope("Moderation bot", "moderation", "application", bots),
    tickets: scope("Tickets bot", "tickets", "application", bots),
    north: scope("Northreach", "northreach", "application", survival),
    south: scope("Southmere", "southmere", "application", survival),
    arena: scope("Arena", "arena", "application", games),
    lobby: scope("Lobby", "lobby", "application", games),
    site: scope("Website", "website", "application", web),
    api: scope("Status API", "status-api", "application", web),
};

export const scopes: Schema<"Scope">[] = [root, bots, games, web, survival, ...Object.values(apps)];

const seasonal: Schema<"Scope"> = {...scope("Seasonal", "seasonal", "group", games), archivedAt: ago(60 * 24 * 9)};

/** A group archived with an application in it, and an application that was archived in that group before. */
export const formerScopes: Schema<"Scope">[] = [
    {...seasonal, archivedWith: seasonal.id},
    {...scope("Harvest", "harvest", "application", seasonal), archivedAt: ago(60 * 24 * 9), archivedWith: seasonal.id},
    ...[scope("Lanterns", "lanterns", "application", seasonal)]
        .map(item => ({...item, archivedAt: ago(60 * 24 * 40), archivedWith: item.id})),
];

function environment(name: string, slug: string): Schema<"Environment"> {
    return {id: uuid(slug), slug, name, createdAt: ago(60 * 24 * 80)};
}

const production = environment("Production", "production");
const staging = environment("Staging", "staging");
const events = environment("Events", "events");

export const environments: Schema<"Environment">[] = [
    production,
    staging,
    events,
    {...environment("Migration 2025", "migration-2025"), archivedAt: ago(60 * 24 * 40)},
];

const GIB = 1024 ** 3;

function agent(name: string, change: Partial<Schema<"Agent">> = {}): Schema<"Agent"> {
    return {
        id: uuid(name),
        name,
        state: "online",
        cordoned: false,
        build: "0.4.0",
        platform: "linux/amd64",
        protocol: 1,
        labels: {region: "syd", disk: "nvme"},
        providers: [{
            name: "docker",
            available: true,
            capabilities: [
                "ports", "readiness", "files", "console", "output", "volumes", "volumes.files", "volumes.takeover",
                "procedures", "stop.requests",
            ],
        }],
        capacity: {memoryBytes: 64 * GIB, cpuMillis: 16_000},
        reportedAt: ago(0.1),
        createdAt: ago(60 * 24 * 70),
        ...change,
    };
}

export const agents: Schema<"Agent">[] = [
    agent("syd-01"),
    agent("syd-02", {capacity: {memoryBytes: 128 * GIB, cpuMillis: 32_000}}),
    agent("mel-01", {state: "offline", reportedAt: ago(14), labels: {region: "mel"}}),
    agent("per-01", {cordoned: true, labels: {region: "per"}, capacity: {memoryBytes: 32 * GIB, cpuMillis: 8000}}),
];

function room(index: number, reserved: number, cores: number): Schema<"CapacityAgent"> {
    const {id, name, state, cordoned, capacity, labels, providers, reportedAt} = agents[index]!;
    const memoryBytes = reserved * GIB;

    return {
        agentId: id,
        name,
        state,
        fresh: state === "online",
        cordoned,
        labels,
        providers,
        instances: 0,
        reservedPorts: [],
        usage: {
            source: "machine",
            measuredAt: reportedAt,
            fresh: state === "online",
            unknown: ["memory", "disk", "network"],
            cpuMillis: 900,
        },
        total: capacity,
        reserved: {memoryBytes, cpuMillis: cores * 1000},
        available: {
            memoryBytes: (capacity.memoryBytes ?? 0) - memoryBytes,
            cpuMillis: (capacity.cpuMillis ?? 0) - cores * 1000,
        },
    };
}

export const capacity: Schema<"Capacity"> = {
    agents: [room(0, 59, 13.5), room(1, 72, 14), room(2, 12, 4), room(3, 4, 1)],
    unsatisfied: [{
        applicationId: apps.arena.id,
        environmentId: events.id,
        releaseId: uuid("release/arena/events/12"),
        instances: 2,
        provider: "docker",
        labels: {region: "per"},
        hostPorts: [],
        capabilities: ["files", "resources"],
        waitingSince: ago(4),
        cause: "agents_unavailable",
        resources: {memoryBytes: 12 * GIB, cpuMillis: 4000},
        reasons: [
            {agentId: uuid("syd-01"), code: "label_mismatch", message: "The label region is syd, not per."},
            {agentId: uuid("syd-02"), code: "label_mismatch", message: "The label region is syd, not per."},
            {agentId: uuid("per-01"), code: "cordoned", message: "The machine takes no new instances."},
        ],
    }],
};

type App = keyof typeof apps;

function release(app: App, place: Schema<"Environment">, number: number, minutes: number): Schema<"Release"> {
    return {
        id: uuid(`release/${app}/${place.slug}/${number}`),
        applicationId: apps[app].id,
        environmentId: place.id,
        revision: number,
        digest: digest(`${app}/${place.slug}/${number}`),
        fileCount: 7,
        author: number % 2 === 0 ? mira : pipeline,
        createdAt: ago(minutes),
    };
}

export const releases: Schema<"Release">[] = [
    release("north", production, 48, 6),
    release("north", production, 46, 60 * 26),
    release("north", production, 41, 60 * 24 * 9),
    release("north", staging, 48, 40),
    release("south", production, 46, 60 * 25),
    release("arena", production, 45, 60 * 24 * 3),
    release("arena", events, 47, 60 * 20),
    release("lobby", production, 44, 60 * 24 * 5),
    release("moderation", production, 47, 60 * 5),
    release("moderation", production, 43, 60 * 24 * 6),
    release("moderation", staging, 47, 60 * 7),
    release("tickets", production, 40, 60 * 24 * 12),
    release("site", production, 48, 90),
    release("site", staging, 48, 120),
    release("api", production, 39, 60 * 24 * 14),
];

function releaseId(app: App, place: Schema<"Environment">, number: number): string {
    return uuid(`release/${app}/${place.slug}/${number}`);
}

interface Shape {
    readonly app: App;
    readonly place: Schema<"Environment">;
    readonly number: number;
    readonly count: number;
    readonly agent: string;
}

const shapes: Shape[] = [
    {app: "north", place: production, number: 48, count: 3, agent: "syd-02"},
    {app: "north", place: staging, number: 48, count: 1, agent: "syd-01"},
    {app: "south", place: production, number: 46, count: 2, agent: "syd-02"},
    {app: "arena", place: production, number: 45, count: 4, agent: "syd-01"},
    {app: "arena", place: events, number: 47, count: 2, agent: ""},
    {app: "lobby", place: production, number: 44, count: 2, agent: "syd-01"},
    {app: "moderation", place: production, number: 47, count: 1, agent: "syd-01"},
    {app: "moderation", place: staging, number: 47, count: 1, agent: "syd-02"},
    {app: "tickets", place: production, number: 40, count: 1, agent: "mel-01"},
    {app: "site", place: production, number: 48, count: 2, agent: "syd-02"},
    {app: "site", place: staging, number: 48, count: 1, agent: "syd-01"},
    {app: "api", place: production, number: 39, count: 1, agent: "mel-01"},
];

function instance(shape: Shape, index: number): Schema<"Instance"> {
    const {app, place, number, agent: host} = shape;
    const current = releaseId(app, place, number);
    const lost = host === "mel-01";
    const placed = host !== "";

    const id = uuid(`instance/${app}/${place.slug}/${index}`);

    const base: Schema<"Instance"> = {
        id,
        // One server came from a panel, and somebody has just changed the UUID of another.
        serverUuid: app === "north" && place === production && index < 2
            ? {value: uuid(`server/${app}/${index}`), chosen: true, pending: index === 1}
            : {value: id, chosen: false, pending: false},
        name: `${apps[app].slug}-${place.slug}-${index}`,
        applicationId: apps[app].id,
        environmentId: place.id,
        labels: {},
        ...(placed ? {agentId: uuid(host)} : {}),
        desired: {running: true, removed: false, releaseId: current},
        observed: {
            state: placed ? (lost ? "unknown" : "running") : "pending",
            ready: placed && !lost,
            ...(placed ? {releaseId: current, reportedAt: ago(lost ? 14 : 0.1), startedAt: ago(60 * 24)} : {}),
            ports: placed && app !== "moderation" && app !== "tickets"
                ? [{name: "http", container: 8080, host: 20_000 + sequence}]
                : [],
            drifted: [],
        },
        createdAt: ago(60 * 24 * 30),
    };

    if (app === "north" && place === production && index > 1) {
        const previous = releaseId("north", production, 46);

        return {
            ...base,
            operationId: uuid(`operation/${index}`),
            observed: {
                ...base.observed,
                releaseId: previous,
                ready: index === 3,
                state: index === 2 ? "starting" : "running",
            },
        };
    }

    if (app === "arena" && place === production && index === 2) {
        return {
            ...base,
            observed: {
                ...base.observed,
                state: "failed",
                ready: false,
                message: "Exited with status 137 four times in 2 min.",
            },
        };
    }

    if (app === "lobby" && index === 1) {
        return {...base, observed: {...base.observed, drifted: ["config/server.yaml", "motd.txt"]}};
    }

    if (app === "site" && place === staging) {
        return {
            ...base,
            desired: {...base.desired, running: false},
            observed: {...base.observed, state: "stopped", ready: false},
        };
    }

    return base;
}

export const instances: Schema<"Instance">[] = shapes.flatMap(shape =>
    Array.from({length: shape.count}, (_, index) => instance(shape, index + 1)));

export const hold: Schema<"Hold"> = {
    id: uuid("hold/north-production-1"),
    instanceId: uuid("instance/north/production/1"),
    reason: "Investigating a corrupted world",
    state: "active",
    author: mira,
    createdAt: ago(30),
    expiresAt: ago(-120),
};

const heldBase = instances.find(item => item.id === uuid("instance/north/production/1"))!;

export const heldInstance: Schema<"Instance"> = {
    ...heldBase,
    holds: [hold],
    desired: {...heldBase.desired, running: false},
    observed: {...heldBase.observed, state: "stopped", ready: false},
};

export const targets: Schema<"Target">[] = shapes.map(({app, place, number, count}): Schema<"Target"> => {
    const own = instances.filter(item => item.applicationId === apps[app].id && item.environmentId === place.id);

    return {
        id: uuid(`target/${app}/${place.slug}`),
        applicationId: apps[app].id,
        environmentId: place.id,
        replicas: count,
        provider: "docker",
        labels: app === "arena" && place === events ? {region: "per"} : {},
        maxUnavailable: 1,
        activeReleaseId: releaseId(app, place, number),
        status: {
            pending: own.filter(item => item.observed.state === "pending").length,
            running: own.filter(item => ["running", "starting"].includes(item.observed.state)).length,
            ready: own.filter(item => item.observed.ready).length,
            unknown: own.filter(item => item.observed.state === "unknown").length,
        },
        updatedAt: ago(60),
    };
});

export const deployments: Schema<"Deployment">[] = [
    {
        id: uuid("deployment/north"),
        kind: "release",
        failureThreshold: 1,
        automaticRollback: false,
        live: false,
        applicationId: apps.north.id,
        environmentId: production.id,
        releaseId: releaseId("north", production, 48),
        previousReleaseId: releaseId("north", production, 46),
        state: "running",
        cancelling: false,
        progress: {total: 3, succeeded: 1, failed: 0},
        steps: [
            {instanceId: uuid("instance/north/production/1"), operationId: uuid("operation/1"), state: "succeeded"},
            {instanceId: uuid("instance/north/production/2"), operationId: uuid("operation/2"), state: "running"},
            {instanceId: uuid("instance/north/production/3"), state: "pending"},
        ],
        author: mira,
        createdAt: ago(4),
    },
    {
        id: uuid("deployment/site"),
        kind: "release",
        failureThreshold: 1,
        automaticRollback: false,
        live: false,
        applicationId: apps.site.id,
        environmentId: production.id,
        releaseId: releaseId("site", production, 48),
        state: "succeeded",
        cancelling: false,
        progress: {total: 2, succeeded: 2, failed: 0},
        author: pipeline,
        createdAt: ago(88),
        finishedAt: ago(86),
    },
    {
        id: uuid("deployment/moderation"),
        kind: "release",
        failureThreshold: 1,
        automaticRollback: false,
        live: false,
        applicationId: apps.moderation.id,
        environmentId: production.id,
        releaseId: releaseId("moderation", production, 47),
        state: "succeeded",
        cancelling: false,
        progress: {total: 1, succeeded: 1, failed: 0},
        author: mira,
        createdAt: ago(60 * 5),
        finishedAt: ago(60 * 5 - 1),
    },
    {
        id: uuid("deployment/arena"),
        kind: "release",
        failureThreshold: 1,
        automaticRollback: false,
        live: false,
        applicationId: apps.arena.id,
        environmentId: production.id,
        releaseId: releaseId("arena", production, 45),
        state: "failed",
        cancelling: false,
        message: "Stopped after arena-production-2 did not become ready within 60 s.",
        progress: {total: 4, succeeded: 3, failed: 1},
        steps: [
            {instanceId: uuid("instance/arena/production/1"), operationId: uuid("operation/4"), state: "succeeded"},
            {
                instanceId: uuid("instance/arena/production/3"),
                operationId: uuid("operation/arena/3"),
                state: "succeeded",
            },
            {
                instanceId: uuid("instance/arena/production/4"),
                operationId: uuid("operation/arena/4"),
                state: "succeeded",
            },
            {
                instanceId: uuid("instance/arena/production/2"),
                operationId: uuid("operation/5"),
                state: "failed",
                message: "Port http did not accept a connection within 60 s.",
            },
        ],
        author: jonas,
        createdAt: ago(60 * 24 * 2),
        finishedAt: ago(60 * 24 * 2 - 6),
    },
    {
        id: uuid("deployment/lobby"),
        kind: "release",
        failureThreshold: 1,
        automaticRollback: false,
        live: false,
        applicationId: apps.lobby.id,
        environmentId: production.id,
        releaseId: releaseId("lobby", production, 44),
        state: "cancelled",
        cancelling: false,
        progress: {total: 2, succeeded: 1, failed: 0},
        author: jonas,
        createdAt: ago(60 * 24 * 5),
        finishedAt: ago(60 * 24 * 5 - 2),
    },
    {
        id: uuid("deployment/restart"),
        kind: "restart",
        failureThreshold: 1,
        automaticRollback: false,
        live: false,
        applicationId: apps.north.id,
        environmentId: production.id,
        releaseId: releaseId("north", production, 46),
        state: "failed",
        cancelling: false,
        message: "north-production-2: The drain hook failed.",
        progress: {total: 3, succeeded: 1, failed: 1},
        steps: [
            {
                instanceId: uuid("instance/north/production/2"),
                operationId: uuid("operation/restart"),
                state: "failed",
                message: "The drain hook failed.",
            },
        ],
        author: mira,
        createdAt: ago(60 * 24 * 6),
        finishedAt: ago(60 * 24 * 6 - 1),
    },
];

export const operation: Schema<"Operation"> = {
    id: uuid("operation/2"),
    kind: "deploy",
    state: "leased",
    instanceId: uuid("instance/north/production/2"),
    applicationId: apps.north.id,
    environmentId: production.id,
    agentId: uuid("syd-02"),
    deploymentId: uuid("deployment/north"),
    releaseId: releaseId("north", production, 48),
    attempt: 2,
    maxAttempts: 5,
    cancelling: false,
    rolledBack: false,
    author: mira,
    createdAt: ago(3),
    startedAt: ago(2.8),
    attempts: [
        {
            attempt: 1,
            agentId: uuid("syd-02"),
            state: "expired",
            message: "The agent stopped renewing its lease.",
            startedAt: ago(2.8),
            finishedAt: ago(1.8),
        },
        {attempt: 2, agentId: uuid("syd-02"), state: "leased", startedAt: ago(1.5)},
    ],
    events: [
        {attempt: 1, sequence: 1, stage: "stage", message: "Downloading 3 of 7 files.", at: ago(2.7)},
        {
            attempt: 2,
            sequence: 1,
            stage: "stage",
            message: "All 7 files are present and match their digests.",
            at: ago(1.4),
        },
        {attempt: 2, sequence: 2, stage: "stop", message: "Stopped the previous container in 4 s.", at: ago(1.2)},
        {attempt: 2, sequence: 3, stage: "promote", message: "Release r48 is in place.", at: ago(1.1)},
        {attempt: 2, sequence: 4, stage: "start", message: "Started the container.", at: ago(1)},
        {
            attempt: 2,
            sequence: 5,
            stage: "ready",
            message: "Waiting for port http to accept a connection.",
            at: ago(0.9),
        },
    ],
};

export const drained: Schema<"Operation"> = {
    ...operation,
    id: uuid("operation/restart"),
    kind: "restart",
    state: "failed",
    code: "drain_failed",
    deploymentId: uuid("deployment/restart"),
    attempt: 1,
    attempts: [],
    events: [
        {
            attempt: 1,
            sequence: 1,
            stage: "drain",
            message: "Running the drain hook.",
            at: ago(60 * 24 * 6),
            hook: {phase: "drain", kind: "http", state: "started", try: 1, milliseconds: 0},
        },
        {
            attempt: 1,
            sequence: 2,
            stage: "drain",
            message: "The proxy has no server of that name.",
            at: ago(60 * 24 * 6),
            hook: {phase: "drain", kind: "http", state: "failed", code: "hook_failed", try: 2, milliseconds: 1240},
        },
    ],
};

export const takenOperation: Schema<"Operation"> = {
    ...operation,
    id: uuid("operation/takeover"),
    kind: "takeover",
    state: "succeeded",
    attempt: 1,
    attempts: [],
    takenVolumes: [{
        volume: "world",
        sourceVolume: "world",
        capturedAt: ago(24),
        verification: "verified",
        verifiedAt: ago(22),
        source: {
            instanceId: uuid("retained/south"),
            instanceName: "southmere-production-3",
            applicationId: apps.south.id,
            environmentId: production.id,
            agentId: uuid("syd-02"),
            placement: 2,
            provider: "docker",
        },
    }],
    events: [
        {
            attempt: 1,
            sequence: 1,
            stage: "takeover",
            message: "Taking over the volume of the removed instance.",
            at: ago(23),
        },
    ],
};

const SERVER_YAML = `# Shared by every survival server.
server:
  name: Northreach
  max-players: 120
  view-distance: 10
  simulation-distance: 8

network:
  compression-threshold: 256
  proxy-protocol: true

storage:
  autosave-seconds: 300
  backups:
    enabled: true
    keep: 14
`;

const PLUGIN_JSON = `{
    "enabled": true,
    "regions": ["spawn", "market"],
    "limits": {"claims": 12, "homes": 5}
}
`;

export const contents: Readonly<Record<string, string>> = {
    "config/server.yaml": SERVER_YAML,
    "plugins/claims.json": PLUGIN_JSON,
    "motd.txt": "Welcome to {{SERVER_NAME}}\n",
};

function content(path: string): Schema<"FileContent"> {
    return {
        digest: digest(path),
        size: contents[path]?.length ?? 48_213,
        executable: false,
        template: path === "motd.txt",
    };
}

function entry(
    where: Schema<"Scope">,
    kind: Schema<"EntryKind">,
    path: string,
    change: Partial<Schema<"Entry">> = {},
): Schema<"Entry"> {
    return {
        id: uuid(`entry/${where.slug}/${kind}/${path}/${change.environmentId ?? ""}`),
        scopeId: where.id,
        kind,
        path,
        mandatory: false,
        include: [],
        exclude: [],
        deleted: false,
        revision: 41,
        ...(kind === "file" ? {file: content(path)} : {}),
        ...change,
    };
}

const SERVER_PATCH: Schema<"PatchDocument"> = {
    operations: [
        {op: "set", path: ["server", "max-players"], value: 200},
        {op: "set", path: ["server", "name"], value: "Northreach"},
    ],
};

const EVENT_PATCH: Schema<"PatchDocument"> = {
    operations: [
        {op: "set", path: ["storage", "autosave-seconds"], value: 60},
        {op: "remove", path: ["storage", "backups"]},
    ],
};

function assetVersion(version: number, label: string, minutes: number): Schema<"AssetVersion"> {
    return {
        assetId: uuid("asset/claims"),
        version,
        label,
        digest: digest(`asset/claims/${version}`),
        size: 4_812_044 + version * 90_112,
        available: version > 1,
        verification: "confirmed",
        author: version % 2 === 0 ? mira : pipeline,
        createdAt: ago(minutes),
    };
}

export const assetVersions: Schema<"AssetVersion">[] = [
    assetVersion(3, "1.4.2", 60 * 20),
    assetVersion(2, "1.4.0", 60 * 24 * 12),
    assetVersion(1, "1.3.9", 60 * 24 * 60),
];

/** Credentials in the configuration inside a plugin, which its examination found. */
export const heldVersion: Schema<"AssetVersion"> = {
    ...assetVersions[0]!,
    examination: "held",
    partial: true,
    findings: [
        {
            id: "6f1c", kind: "address", confidence: "certain", path: "config/storage.yaml",
            key: ["storage", "url"], line: 12, extractable: false, whole: false,
        },
        {
            id: "90ab", kind: "format", confidence: "certain", path: "config/discord.yaml",
            key: ["bot-token"], line: 3, extractable: false, whole: false,
        },
    ],
};

/** What the server finds in a drafted file: a value it can replace, one it cannot, and one in an address. */
export const credentialFindings: Schema<"CredentialFinding">[] = [
    {
        id: "1a2b", kind: "name", confidence: "likely", path: "plugins/claims.json",
        key: ["database", "password"], line: 14, reference: "DATABASE_PASSWORD", extractable: true, whole: false,
    },
    {
        id: "3c4d", kind: "address", confidence: "certain", path: "plugins/claims.json",
        key: ["metrics", "push-url"], line: 31, reference: "METRICS_PUSH_URL", extractable: true, whole: false,
    },
    {
        id: "5e6f", kind: "format", confidence: "certain", path: "plugins/claims.json",
        line: 52, extractable: false, whole: false,
    },
];

export const assets: Schema<"Asset">[] = [
    {
        id: uuid("asset/claims"),
        scopeId: games.id,
        name: "claims.jar",
        latest: assetVersions[0]!,
        createdAt: ago(60 * 24 * 60),
        updatedAt: ago(60 * 20),
    },
    {
        id: uuid("asset/world"),
        scopeId: survival.id,
        name: "northreach-spawn.zip",
        latest: {
            assetId: uuid("asset/world"),
            version: 1,
            digest: digest("asset/world"),
            size: 2.6 * GIB,
            available: true,
            verification: "confirmed",
            author: jonas,
            createdAt: ago(60 * 24 * 30),
        },
        createdAt: ago(60 * 24 * 30),
        updatedAt: ago(60 * 24 * 30),
    },
];

export const entries: Schema<"Entry">[] = [
    entry(games, "asset", "plugins/claims.jar", {
        asset: {
            id: uuid("asset/claims"),
            version: 2,
            name: "claims.jar",
            digest: assetVersions[1]!.digest,
            size: assetVersions[1]!.size,
        },
        revision: 40,
    }),
    entry(root, "variable", "TZ", {variable: {literal: "Australia/Brisbane"}, revision: 3}),
    entry(root, "variable", "LOG_SINK", {
        variable: {literal: "https://logs.tidewater.example"},
        mandatory: true,
        revision: 12,
    }),
    entry(games, "workload", "workload", {
        workload: {
            image: "ghcr.io/tidewater/game-server:21",
            resources: {memoryBytes: 8 * GIB, cpuMillis: 2000},
            ports: [{name: "game", container: 25_565}],
            readiness: {kind: "tcp", port: "game", timeoutSeconds: 120},
            limits: {memoryBytes: 10 * GIB, cpuMillis: 3000, processes: 4096},
            crash: {restarts: 5, periodSeconds: 600},
            install: {
                image: "ghcr.io/tidewater/installer:4",
                script: "set -eu\n\nfetch-server --version \"$GAME_VERSION\" --output server.jar\n"
                    + "sha256sum server.jar\n",
                environment: {GAME_VERSION: "1.21.4"},
                timeoutSeconds: 900,
                limits: {memoryBytes: 2 * GIB},
            },
            stop: {input: "stop"},
            stopSeconds: 90,
        },
        revision: 30,
    }),
    entry(games, "file", "motd.txt", {revision: 22}),
    entry(games, "file", "legacy/whitelist.txt", {revision: 2}),
    entry(survival, "file", "config/server.yaml", {revision: 41}),
    entry(survival, "file", "plugins/claims.json", {revision: 38, include: [apps.north.id]}),
    entry(apps.north, "patch", "config/server.yaml", {patch: SERVER_PATCH, revision: 46}),
    entry(apps.north, "patch", "config/server.yaml", {
        patch: EVENT_PATCH,
        environmentId: production.id,
        revision: 48,
    }),
    entry(apps.north, "exclusion", "legacy/whitelist.txt", {revision: 44}),
    entry(apps.north, "file", "maps/spawn.dat", {revision: 40}),
    entry(apps.north, "variable", "SERVER_NAME", {variable: {literal: "Northreach"}, revision: 40}),
    entry(apps.north, "variable", "DATABASE_PASSWORD", {
        variable: {secret: {id: uuid("secret/database"), name: "northreach-database"}},
        environmentId: production.id,
        revision: 46,
    }),
    entry(apps.north, "workload", "workload", {
        workload: {
            template: {id: uuid("template/blockfield"), version: 2},
            limits: {memoryBytes: 12 * GIB, diskBytes: 80 * GIB},
            volumes: [
                {name: "world", mount: "/data/world", sizeBytes: 60 * GIB},
                {name: "player-backups", mount: "/data/backups"},
            ],
        },
        revision: 47,
    }),
];

function origin(where: Schema<"Entry">): Schema<"Provenance"> {
    return {
        entryId: where.id,
        scopeId: where.scopeId,
        scopePath: scopes.find(item => item.id === where.scopeId)?.path ?? "/",
        ...(where.environmentId === undefined ? {} : {environmentId: where.environmentId}),
        kind: where.kind,
        mandatory: where.mandatory,
        revision: where.revision,
    };
}

export function effective(environmentId: string): Schema<"Effective"> {
    const used = entries.filter(item => !item.deleted
        && (item.environmentId === undefined || item.environmentId === environmentId)
        && [root.id, games.id, survival.id, apps.north.id].includes(item.scopeId));

    const excluded = new Set(used.filter(item => item.kind === "exclusion").map(item => item.path));

    const paths = [...new Set(used.filter(({kind}) => kind === "file" || kind === "asset").map(item => item.path))]
        .filter(path => !excluded.has(path))
        .sort();

    const {size, digest: sum} = assetVersions[1]!;
    const pinned = {size, digest: sum};

    const {template: _template, ...workload} = resolveWorkload(used.filter(item => item.kind === "workload")
        .map(item => ({key: item.id, label: "", workload: item.workload!})));

    return {
        applicationId: apps.north.id,
        environmentId,
        revision: 48,
        digest: digest(`effective/${environmentId}`),
        files: paths.map(path => ({
            path,
            ...content(path),
            ...(path.endsWith(".jar") ? {...pinned, asset: true} : {}),
            provenance: used
                .filter(item => item.path === path && ["file", "asset", "patch"].includes(item.kind))
                .map(origin),
        })),
        variables: used.filter(item => item.kind === "variable").map(item => ({
            name: item.path,
            source: item.variable!,
            provenance: origin(item),
        })),
        workload,
        workloadProvenance: used.filter(item => item.kind === "workload").map(origin),
    };
}

export const draft: Schema<"Draft"> = {
    id: uuid("draft"),
    title: "Raise player limits for the weekend",
    state: "open",
    baseRevision: 48,
    changeCount: 3,
    author: mira,
    createdAt: ago(55),
    updatedAt: ago(3),
};

export const drafts: Schema<"Draft">[] = [
    draft,
    {
        ...draft,
        id: uuid("draft/tickets"),
        title: "Move tickets to the new queue",
        baseRevision: 45,
        changeCount: 1,
        author: jonas,
        updatedAt: ago(60 * 30),
    },
];

function changeOf(source: Schema<"Entry">, update: Partial<Schema<"Change">> = {}): Schema<"Change"> {
    const {id, scopeId, environmentId, kind, path, mandatory, include, exclude, patch, variable} = source;

    return {
        id: uuid(`change/${id}`),
        entryId: id,
        scopeId,
        ...(environmentId === undefined ? {} : {environmentId}),
        kind,
        path,
        mandatory,
        include,
        exclude,
        delete: false,
        ...(patch === undefined ? {} : {patch}),
        ...(variable === undefined ? {} : {variable}),
        updatedAt: ago(4),
        ...update,
    };
}

export const changes: Schema<"Change">[] = [
    changeOf(entries[7]!, {
        patch: {
            operations: [
                {op: "set", path: ["server", "max-players"], value: 260},
                {op: "set", path: ["server", "name"], value: "Northreach"},
            ],
        },
    }),
    changeOf(entries[11]!, {id: uuid("change/new"), kind: "variable", path: "SPAWN_LIMIT", variable: {literal: "40"}}),
    changeOf(entries[4]!, {delete: true}),
].map((item, index) => {
    if (index !== 1) {
        return item;
    }

    const fresh = {...item};

    delete fresh.entryId;

    return fresh;
});

export const preview: Schema<"Preview"> = {
    items: [
        {app: "north", place: production, changed: 1, removed: 0, variables: 1},
        {app: "north", place: staging, changed: 1, removed: 0, variables: 1},
        {app: "south", place: production, changed: 0, removed: 1, variables: 0},
        {app: "arena", place: production, changed: 0, removed: 1, variables: 0},
    ].map(({app, place, changed, removed, variables}) => ({
        applicationId: apps[app as App].id,
        applicationPath: apps[app as App].path,
        environmentId: place.id,
        addedFiles: 0,
        changedFiles: changed,
        removedFiles: removed,
        changedVariables: variables,
        workloadChanged: false,
    })),
    violations: [],
    conflicts: [],
};

export const diff: Schema<"Diff"> = {
    applicationId: apps.north.id,
    environmentId: production.id,
    files: [{
        path: "config/server.yaml",
        status: "changed",
        binary: false,
        truncated: false,
        beforeText: SERVER_YAML.replace("120", "200"),
        afterText: SERVER_YAML.replace("120", "260"),
    }],
    variables: [{name: "SPAWN_LIMIT", status: "added", after: {literal: "40"}}],
    workloadChanged: false,
    violations: [],
};

export const revisions: Schema<"Revision">[] = [
    ["Shorten autosave in production and stop local backups", 1, mira],
    ["Point the moderation bot at the new gateway", 2, jonas],
    ["Raise Northreach to 200 players", 2, mira],
    ["Arena: longer readiness timeout", 1, jonas],
    ["Drop the legacy whitelist from Northreach", 1, mira],
    ["Moderation bot 3.2", 4, pipeline],
].map(([message, changeCount, author], index) => ({
    id: uuid(`revision/${48 - index}`),
    number: 48 - index,
    message: message as string,
    changeCount: changeCount as number,
    author: author as Schema<"Actor">,
    createdAt: ago(8 + index * 60 * 11),
}));

export const manifest: Schema<"Manifest"> = {
    format: 1,
    files: effective(production.id).files.map(({path, digest: sum, size}) => ({path, digest: sum, size})),
    variables: [
        {name: "DATABASE_PASSWORD", secret: {id: uuid("secret/database"), version: 3}},
        {name: "LOG_SINK", literal: "https://logs.tidewater.example"},
        {name: "SERVER_NAME", literal: "Northreach"},
        {name: "TZ", literal: "Australia/Brisbane"},
    ],
    workload: effective(production.id).workload,
};

export const secrets: Schema<"Secret">[] = [
    ["northreach-database", apps.north, 3, production, "secret/database"],
    ["discord-token", apps.moderation, 2, production, "secret/discord"],
    ["registry-pull", root, 5, undefined, "secret/registry"],
    ["session-key", web, 1, undefined, "secret/session"],
].map(([name, where, latestVersion, place, key], index) => ({
    id: uuid(key as string),
    scopeId: (where as Schema<"Scope">).id,
    ...(place === undefined ? {} : {environmentId: (place as Schema<"Environment">).id}),
    name: name as string,
    latestVersion: latestVersion as number,
    createdAt: ago(60 * 24 * 60),
    updatedAt: ago(60 * 24 * (index * 9 + 1)),
}));

const CREDENTIAL = {
    entryId: entries[13]!.id,
    name: "DATABASE_PASSWORD",
    scopeId: apps.north.id,
    environmentId: production.id,
};

const SINK = {entryId: entries[2]!.id, name: "LOG_SINK", scopeId: root.id};

function affect(app: App, inherited: boolean): Schema<"ConversionApplication"> {
    return {
        applicationId: apps[app].id,
        applicationPath: apps[app].path,
        environmentId: production.id,
        inherited,
        files: [],
        workload: true,
    };
}

/** Turning a secret into plaintext, as its preview shows it. */
export const exposure: Schema<"ConversionPreview"> = {
    to: "plaintext",
    baseRevision: 48,
    violations: [],
    confirmation: "EXAMPLECONFIRMATION",
    items: [{
        ...CREDENTIAL,
        mandatory: false,
        secret: {id: uuid("secret/database"), name: "northreach-database", version: 3},
        applicationCount: 1,
        applications: [affect("north", false)],
        blockers: [],
    }],
};

/** Turning two inherited variables into secrets, as its preview shows it. */
export const shielding: Schema<"ConversionPreview"> = {
    to: "secret",
    baseRevision: 48,
    violations: [],
    items: [
        {
            entryId: entries[1]!.id,
            name: "TZ",
            scopeId: root.id,
            mandatory: false,
            applicationCount: 3,
            applications: [affect("north", true), affect("south", true), affect("arena", true)],
            blockers: [],
        },
        {
            ...SINK,
            mandatory: true,
            applicationCount: 3,
            applications: [affect("north", true), affect("south", true), affect("arena", true)],
            blockers: [],
        },
    ],
};

export const protection: Schema<"Conversion"> = {
    to: "secret",
    revision: {...revisions[0]!, number: 49, message: "Turn variables into secrets", changeCount: 2},
    items: [
        {
            entryId: entries[1]!.id,
            name: "TZ",
            scopeId: root.id,
            secret: {id: uuid("secret/zone"), name: "TZ", version: 1},
            history: {revisionNumbers: [3], revisionCount: 1, draftCount: 0, releaseCount: 41},
        },
        {
            ...SINK,
            secret: {id: uuid("secret/sink"), name: "LOG_SINK", version: 1},
            history: {revisionNumbers: [12, 5], revisionCount: 2, draftCount: 1, releaseCount: 36},
        },
    ],
};

export const versions: Schema<"Version">[] = [3, 2, 1].map(version => ({
    version,
    author: version === 2 ? jonas : mira,
    createdAt: ago(60 * 24 * (31 - version * 10)),
}));

export const members: Schema<"Member">[] = [
    {userId: uuid("mira"), name: "Mira Okafor", email: "mira@tidewater.example", createdAt: ago(60 * 24 * 200)},
    {userId: uuid("jonas"), name: "Jonas Lindqvist", email: "jonas@tidewater.example", createdAt: ago(60 * 24 * 120)},
    {userId: uuid("aroha"), name: "Aroha Ngata", email: "aroha@tidewater.example", createdAt: ago(60 * 24)},
];

function grant(
    subject: Schema<"Subject">,
    role: Schema<"Role">,
    scopeId: string,
    environmentId?: string,
): Schema<"Grant"> {
    return {
        id: uuid(`grant/${subject.id}/${role}/${scopeId}`),
        subject,
        role,
        scopeId,
        ...(environmentId === undefined ? {} : {environmentId}),
        included: "none",
        approved: 0,
        waiting: 0,
        createdAt: ago(60 * 24 * 60),
    };
}

export const grants: Schema<"Grant">[] = [
    grant({kind: "user", id: uuid("mira"), name: "Mira Okafor"}, "admin", root.id),
    grant({kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"}, "operator", games.id),
    grant({kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"}, "admin", apps.arena.id, events.id),
    grant({kind: "token", id: uuid("pipeline"), name: "Release pipeline"}, "operator", web.id),
];

export const tokens: Schema<"Token">[] = [
    {
        id: uuid("pipeline"),
        name: "Release pipeline",
        ownerId: uuid("jonas"),
        ownerName: "Jonas Lindqvist",
        createdAt: ago(60 * 24 * 40),
        lastUsedAt: ago(88),
        expiresAt: ago(-60 * 24 * 50),
        networks: ["203.0.113.0/24", "2001:db8:40::/48"],
    },
    {
        id: uuid("monitor"),
        name: "Uptime monitor",
        ownerId: uuid("mira"),
        ownerName: "Mira Okafor",
        createdAt: ago(60 * 24 * 2),
    },
];

export const methods: Schema<"SignInMethods"> = {
    password: true,
    providers: [{id: uuid("directory"), name: "Tidewater Directory"}],
};

export const challenge: Schema<"SignInChallenge"> = {
    methods: ["totp", "passkey"],
    recoveryCodes: true,
    passkey: {challenge: "c2FtcGxl"},
    expiresAt: ago(-5),
};

export const sshKeys: Schema<"SshKey">[] = [
    {
        id: uuid("ssh-key"),
        name: "Workstation",
        algorithm: "ssh-ed25519",
        fingerprint: "SHA256:exampleFingerprintForFixturesOnly000000000000000",
        publicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleOnly",
        comment: "mira@workstation",
        createdAt: ago(60 * 24 * 20),
        lastUsedAt: ago(60 * 3),
    },
];

export const security: Schema<"AccountSecurity"> = {
    password: true,
    passkeysAvailable: true,
    fresh: true,
    secondFactors: [
        {id: uuid("phone"), kind: "totp", name: "Pixel", createdAt: ago(60 * 24 * 30), lastUsedAt: ago(60 * 9)},
        {id: uuid("key"), kind: "passkey", name: "Security key", createdAt: ago(60 * 24 * 12)},
    ],
    recoveryCodes: 2,
    identities: [
        {
            id: uuid("identity"),
            providerId: uuid("directory"),
            providerName: "Tidewater Directory",
            email: "mira@tidewater.example",
            createdAt: ago(60 * 24 * 60),
        },
    ],
};

export const roles: Schema<"RoleDefinition">[] = [
    {role: "viewer", name: "viewer", permissions: ["config.read"]},
    {
        role: "custom",
        id: uuid("role"),
        name: "Release manager",
        description: "Ships releases and cannot change configuration.",
        permissions: ["config.read", "release.read", "release.create", "deployment.create", "console.read"],
        version: 3,
        updatedAt: ago(60 * 24 * 4),
    },
];

export const enrolments: Schema<"Enrolment">[] = [
    {id: uuid("enrolment"), name: "bne-01", createdAt: ago(20), expiresAt: ago(-40)},
];

export const audits: Schema<"Audit">[] = ([
    ["deployment.created", mira, apps.north, production, {}],
    ["release.created", mira, apps.north, production, {}],
    ["revision.published", mira, root, undefined, {number: 48, message: "Shorten autosave in production"}],
    ["secret.revealed", mira, apps.north, production, {name: "northreach-database", version: 3}],
    ["deployment.created", pipeline, apps.site, production, {}],
    ["grant.created", mira, apps.arena, events, {role: "admin"}],
    ["scope.moved", jonas, apps.arena, undefined, {name: "Arena", path: "/games/arena"}],
    ["member.created", mira, root, undefined, {}],
] as const).map(([action, actor, where, place, details], index) => ({
    id: uuid(`audit/${index}`),
    at: ago(4 + index * 47),
    actor,
    action,
    resourceKind: action.split(".")[0]!,
    ...(index === 4
        ? {outcome: "denied" as const, code: "forbidden", occurrences: 3, owner: jonas}
        : {outcome: "succeeded" as const, occurrences: 1}),
    scopeId: where.id,
    ...(place === undefined ? {} : {environmentId: place.id}),
    details,
}));

export const installationAudits: Schema<"InstallationAudit">[] = [
    {
        id: uuid("audit/session"),
        at: ago(14),
        actor: mira,
        action: "session.created",
        outcome: "succeeded",
        occurrences: 1,
        resourceKind: "session",
        requestId: "req_01HZX3",
    },
    {
        id: uuid("audit/refused"),
        at: ago(60 * 9),
        actor: {kind: "unknown", name: "unknown"},
        action: "session.created",
        outcome: "denied",
        code: "invalid_credentials",
        occurrences: 6,
        resourceKind: "session",
    },
];

export const checkpoint: Schema<"AuditCheckpoint"> = {
    purpose: "head",
    chain: workspace.id,
    sequence: 18_204,
    hash: digest("checkpoint"),
    at: ago(1),
    keyId: digest("key").slice(0, 16),
    signature: "c2lnbmF0dXJl",
};

export const health: Schema<"AuditHealth"> = {
    healthy: true,
    pendingRecords: 3,
    sealingLagSeconds: 0.8,
    lostRefusals: 0,
    brokenChains: 0,
    verificationFailures: 0,
    failingDestinations: 0,
};

export const auditKey: Schema<"AuditKey"> = {
    keyId: digest("key").slice(0, 16),
    algorithm: "ed25519",
    publicKey: "MCowBQYDK2VwAyEAV2l0aG91dE1lYW5pbmdFeGFtcGxlS2V5MDA=",
};

const FLOOR: Schema<"PolicySettings"> = {
    mandatory: true,
    approvals: 1,
    separateAuthors: true,
    separatePublisher: false,
};

function policy(
    name: string,
    kind: Schema<"PolicyKind">,
    place: Pick<Schema<"Policy">, "scopeId" | "environmentId" | "path">,
    settings: Schema<"PolicySettings">,
    version = 1,
): Schema<"Policy"> {
    return {
        id: uuid(`policy/${name}`),
        kind,
        ...place,
        version,
        settings,
        author: mira,
        createdAt: ago(60 * 24 * 30),
        updatedAt: ago(60 * 24 * (version === 1 ? 30 : 4)),
    };
}

const floor = policy("floor", "publication", {scopeId: root.id, environmentId: production.id}, FLOOR, 2);

const quorum = policy("survival", "publication", {scopeId: survival.id, environmentId: production.id}, {
    mandatory: false,
    approvals: 2,
    reviewers: [uuid("jonas"), uuid("aroha"), uuid("stranger")],
    separateAuthors: true,
    separatePublisher: true,
});

const rollout = policy("rollout", "deployment", {scopeId: root.id, environmentId: production.id}, FLOOR);
const control = policy("control", "administration", {scopeId: root.id}, FLOOR);

export const policies: Schema<"Policy">[] = [floor, quorum, rollout, control];

export const policyVersions: Schema<"PolicyVersion">[] = [
    {version: 2, settings: FLOOR, deleted: false, author: mira, createdAt: ago(60 * 24 * 4)},
    {
        version: 1,
        settings: {...FLOOR, mandatory: false, separateAuthors: false},
        deleted: false,
        author: jonas,
        createdAt: ago(60 * 24 * 30),
    },
];

const sources: Schema<"PolicySource">[] = [
    {policy: floor, applies: true, reason: "mandatory"},
    {policy: quorum, applies: true, reason: "most_specific"},
    {policy: rollout, applies: true, reason: "most_specific"},
    {policy: control, applies: true, reason: "most_specific"},
];

export function effectivePolicy(address: URL): Schema<"EffectivePolicy"> {
    return {sources: sources.filter(({policy: {kind}}) => kind === address.searchParams.get("kind"))};
}

function requirement(held: Schema<"Policy">, received: number): Schema<"Requirement"> {
    const {id, version, kind, scopeId, environmentId, settings} = held;

    return {
        policyId: id,
        version,
        kind,
        scopeId,
        ...(environmentId === undefined ? {} : {environmentId}),
        ...settings,
        received,
        met: received >= settings.approvals,
    };
}

const CONTENT = digest("content");
const IMPACT = digest("impact");

export const readiness: Schema<"ApprovalReadiness"> = {
    ready: false,
    content: CONTENT,
    impact: IMPACT,
    authors: [uuid("jonas")],
    requirements: [requirement(floor, 1), requirement(quorum, 1)],
    blockers: [],
};

/** No approval is left once the outcome is different from what was approved. */
export const lapsedReadiness: Schema<"ApprovalReadiness"> = {
    ...readiness,
    requirements: [requirement(floor, 0), requirement(quorum, 0)],
};

export const readyReadiness: Schema<"ApprovalReadiness"> = {
    ...readiness,
    ready: true,
    requirements: [requirement(floor, 2), requirement(quorum, 2)],
};

/** Written by Jonas, so the reader of the screens may approve it. */
export const proposal: Schema<"Proposal"> = {
    id: uuid("proposal"),
    kind: "publication",
    state: "open",
    reason: "Weekend event needs room for 260 players on Northreach. Load tests held at 280.",
    tickets: ["OPS-412"],
    draftId: draft.id,
    title: draft.title,
    submitter: jonas,
    createdAt: ago(40),
    readiness,
};

export const moveProposal: Schema<"Proposal"> = {
    id: uuid("proposal/grant"),
    kind: "administration",
    state: "open",
    reason: "Aroha takes over the web group from Monday.",
    tickets: [],
    change: {
        action: "grant.create",
        grant: {subjectKind: "user", subjectId: uuid("aroha"), role: "operator", scopeId: web.id},
    },
    submitter: jonas,
    createdAt: ago(60 * 7),
    readiness: {...readiness, requirements: [requirement(control, 0)]},
};

export const quotaProposal: Schema<"Proposal"> = {
    ...moveProposal,
    id: uuid("proposal/quota"),
    reason: "The weekend event needs two more groups.",
    change: {
        action: "quota.update",
        resourceId: uuid("quota/groups"),
        quotaUpdate: {limit: 12},
        quotaSubject: {
            resource: "groups",
            unit: "count",
            scopeId: root.id,
            scopePath: "/",
            currentLimit: 10,
            proposedLimit: 12,
            used: 4,
        },
    },
};

export const proposals: Schema<"Proposal">[] = [proposal, moveProposal];

export const submittedDraft: Schema<"Draft"> = {...draft, state: "submitted", author: jonas};

const aroha: Schema<"Actor"> = {kind: "user", id: uuid("aroha"), name: "Aroha Ngata"};

export const submission: Schema<"Decision"> = {
    id: uuid("decision/submitted"),
    action: "submitted",
    actor: jonas,
    personId: uuid("jonas"),
    requirements: [],
    at: ago(40),
};

export const approval: Schema<"Decision"> = {
    id: uuid("decision/approved"),
    action: "approved",
    actor: aroha,
    personId: uuid("aroha"),
    comment: "Capacity looks fine.",
    content: CONTENT,
    impact: IMPACT,
    requirements: [{policyId: floor.id, version: 2}, {policyId: quorum.id, version: 1}],
    at: ago(12),
};

export const decisions: Schema<"Decision">[] = [submission, approval];

export const outdatedDecisions: Schema<"Decision">[] = [submission, {...approval, impact: digest("earlier impact")}];

export const heldDeployment: Schema<"Deployment"> = {
    ...deployments[0]!,
    id: uuid("deployment/held"),
    state: "awaiting_approval",
    message: "1 approval is missing.",
    progress: {total: 3, succeeded: 0, failed: 0},
    steps: deployments[0]!.steps!.map(({instanceId}) => ({instanceId, state: "pending"})),
    author: jonas,
};

export function deploymentApproval(received: number): Schema<"DeploymentApproval"> {
    return {
        deploymentId: heldDeployment.id,
        state: "awaiting_approval",
        readiness: {...readiness, ready: received > 0, requirements: [requirement(rollout, received)]},
        decisions: received === 0 ? [] : [{...approval, requirements: [{policyId: rollout.id, version: 1}]}],
    };
}

export const providers: Schema<"IdentityProvider">[] = [
    {
        id: uuid("directory"),
        name: "Tidewater Directory",
        issuer: "https://login.tidewater.example/realms/operators",
        clientId: "runtime-dashboard",
        clientSecretSet: true,
        scopes: ["groups"],
        groupsClaim: "groups",
        provision: true,
        enabled: true,
        callbackUrl: "https://runtime.tidewater.example/api/v1/sign-ins/callback",
        createdAt: ago(60 * 24 * 90),
    },
    {
        id: uuid("contractors"),
        name: "Contractors",
        issuer: "https://id.contractors.example",
        clientId: "tidewater",
        clientSecretSet: false,
        scopes: [],
        groupsClaim: "roles",
        provision: false,
        enabled: false,
        callbackUrl: "https://runtime.tidewater.example/api/v1/sign-ins/callback",
        createdAt: ago(60 * 24 * 30),
    },
];

export const accounts: Schema<"UserAccount">[] = [
    {
        user: {id: uuid("mira"), email: "mira@tidewater.example", name: "Mira Okafor", administrator: true},
        password: true,
        secondFactor: true,
        providers: ["Tidewater Directory"],
        createdAt: ago(60 * 24 * 200),
    },
    {
        user: {id: uuid("jonas"), email: "jonas@tidewater.example", name: "Jonas Lindqvist", administrator: false},
        password: false,
        secondFactor: false,
        providers: ["Tidewater Directory"],
        createdAt: ago(60 * 24 * 40),
    },
];

export const mappings: Schema<"GroupMapping">[] = [{
    id: uuid("mapping"),
    providerId: uuid("directory"),
    providerName: "Tidewater Directory",
    group: "platform-operators",
    role: "operator",
    scopeId: uuid("survival"),
    environmentId: uuid("production"),
    createdAt: ago(60 * 24 * 20),
}];

export const destinations: Schema<"Destination">[] = [
    {
        id: uuid("siem"),
        name: "Security archive",
        kind: "https",
        format: "splunk_hec",
        url: "https://collector.tidewater.example/v1/audit",
        enabled: true,
        authenticated: true,
        state: "failing",
        pendingRecords: 1_284,
        deliveredThrough: 16_920,
        deliveredAt: ago(95),
        failingSince: ago(90),
        code: "rejected",
        status: 503,
        nextAttemptAt: ago(-4),
        createdAt: ago(60 * 24 * 60),
    },
    {
        id: uuid("bucket"),
        name: "Long-term archive",
        kind: "s3",
        format: "ndjson",
        url: "https://objects.tidewater.example",
        storage: {bucket: "audit-archive", region: "eu-west-1", accessKeyId: "AKIAEXAMPLE", prefix: "runtime",
            lockDays: 365},
        enabled: true,
        authenticated: true,
        state: "current",
        pendingRecords: 0,
        deliveredThrough: 18_204,
        deliveredAt: ago(2),
        createdAt: ago(60 * 24 * 20),
    },
    {
        id: uuid("stream"),
        name: "Operator stream",
        kind: "stream",
        format: "ndjson",
        enabled: true,
        authenticated: false,
        state: "current",
        pendingRecords: 0,
        deliveredAt: ago(1),
        createdAt: ago(60 * 24 * 60),
    },
];

const unused = {secretVersions: 0, credentials: 0, signInSecrets: 0, auditChains: 0};

export const masterKeys: Schema<"MasterKeyList"> = {
    replicas: 2,
    unassigned: unused,
    items: [
        {
            keyId: "9f2c41d07a5be813",
            state: "active",
            held: true,
            replicas: 2,
            activatedAt: ago(30),
            usage: {secretVersions: 41, credentials: 1, signInSecrets: 3, auditChains: 1},
        },
        {
            keyId: "04b7e6a9c1d35f28",
            state: "retiring",
            held: true,
            replicas: 2,
            activatedAt: ago(60 * 24 * 200),
            usage: {secretVersions: 12, credentials: 0, signInSecrets: 0, auditChains: 1},
        },
    ],
};

function line(position: number, text: string, extra: Partial<Schema<"ConsoleLine">> = {}): Schema<"ConsoleLine"> {
    return {
        position,
        at: new Date(Date.parse(NOW) - (400 - position) * 900).toISOString(),
        stream: "stdout",
        text,
        dropped: 0,
        ...extra,
    };
}

const ESCAPE = "\u001b[";

const CHATTER: readonly string[] = [
    `${ESCAPE}32mINFO${ESCAPE}0m  [World] Saved region ${ESCAPE}36mnorthreach/12.-4${ESCAPE}0m in 41 ms`,
    `${ESCAPE}32mINFO${ESCAPE}0m  [Net] Tamsin joined from the lobby`,
    `${ESCAPE}2mDEBUG [Tick] 50 ticks in 2,481 ms, 12 entities asleep${ESCAPE}0m`,
    `${ESCAPE}33mWARN${ESCAPE}0m  [Market] Price feed answered after 2,140 ms`,
    `${ESCAPE}32mINFO${ESCAPE}0m  [Chat] <Oru> anyone near the ${ESCAPE}1mold lighthouse${ESCAPE}0m?`,
    `${ESCAPE}35mTRACE${ESCAPE}0m ${ESCAPE}34mhttps://status.tidewater.example${ESCAPE}0m answered 200`,
];

/** What an application writes, including colours, a trace on the error stream, and lines that were not kept. */
export const consoleOutput: Schema<"ConsoleOutput"> = {
    lines: [
        ...Array.from({length: 60}, (_, index) => line(index + 300, CHATTER[index % CHATTER.length]!)),
        line(361, "", {dropped: 1284}),
        line(362, `${ESCAPE}31mERROR${ESCAPE}0m [Market] Could not store 3 offers`, {stream: "stderr"}),
        line(363, "java.net.SocketTimeoutException: Read timed out", {stream: "stderr"}),
        line(364, "\tat tidewater.market.Feed.poll(Feed.java:118)", {stream: "stderr"}),
        line(365, "<img src=x onerror=alert(1)> is text, like everything else here"),
        line(366, `${ESCAPE}42m OK ${ESCAPE}0m Market recovered, ${ESCAPE}7m3 offers${ESCAPE}0m stored`),
        line(367, `${ESCAPE}32mINFO${ESCAPE}0m  [World] Autosave finished`),
    ],
    next: 368,
    lost: false,
    earlier: true,
};

export const consoleHistory: Schema<"ConsoleOutput"> = {
    lines: [
        line(120, `${ESCAPE}33mWARN${ESCAPE}0m  [Market] Price feed answered after 1,020 ms`),
        line(181, `${ESCAPE}33mWARN${ESCAPE}0m  [Market] Price feed answered after 1,611 ms`),
        line(243, `${ESCAPE}31mERROR${ESCAPE}0m [Market] Could not store 1 offer`, {stream: "stderr"}),
        line(303, `${ESCAPE}33mWARN${ESCAPE}0m  [Market] Price feed answered after 2,140 ms`),
    ],
    next: 368,
    lost: false,
    earlier: true,
};

function liveEntry(name: string, extra: Partial<Schema<"FileEntry">> = {}): Schema<"FileEntry"> {
    return {
        name,
        kind: "file",
        size: 2048,
        modifiedAt: ago(60 * 26),
        executable: false,
        mode: 0o644,
        managed: false,
        drifted: false,
        rendered: false,
        ...extra,
    };
}

const NOTES = "Check the lighthouse quest after the next restart.\nAsk Jonas about the market feed.\n";

export const listings: Readonly<Record<string, Schema<"FileListing">>> = {
    "": {
        path: "",
        truncated: false,
        entries: [
            liveEntry("server.jar", {size: 48_300_112, managed: true}),
            liveEntry("config", {kind: "folder", size: 0, managed: true, rendered: true}),
            liveEntry("world", {kind: "folder", size: 0, modifiedAt: ago(1)}),
            liveEntry("logs", {kind: "folder", size: 0, modifiedAt: ago(1)}),
            liveEntry("server.properties", {size: 912, managed: true, drifted: true, modifiedAt: ago(42)}),
            liveEntry("credentials.yaml", {size: 311, managed: true, rendered: true}),
            liveEntry("notes.txt", {size: NOTES.length, modifiedAt: ago(12)}),
            liveEntry("current", {kind: "link", size: 0}),
            liveEntry("world-2026-11-29.tar.gz", {size: 734_003_200, modifiedAt: ago(60 * 31)}),
        ],
    },
    config: {
        path: "config",
        truncated: false,
        entries: [
            liveEntry("market.yaml", {managed: true}),
            liveEntry("server.yaml", {size: 264, managed: true, drifted: true, modifiedAt: ago(42)}),
        ],
    },
    logs: {
        path: "logs",
        truncated: false,
        entries: [
            liveEntry("latest.log", {size: 1_204_224, modifiedAt: ago(1)}),
            liveEntry("2027-01-01.log.gz", {size: 388_120, modifiedAt: ago(60 * 19)}),
        ],
    },
    empty: {path: "empty", truncated: false, entries: []},
};

export const texts: Readonly<Record<string, string>> = {
    "notes.txt": NOTES,
    "server.properties": "max-players=120\nmotd=Welcome to Northreach\nview-distance=12\n",
    "credentials.yaml": "market:\n  token: example\n",
    "config/server.yaml": SERVER_YAML.replace("120", "140"),
};

export function fileText(path: string, content = texts[path] ?? ""): Schema<"FileText"> {
    const slash: number = path.lastIndexOf("/");

    const found = listings[path.slice(0, Math.max(0, slash))]?.entries
        .find(item => item.name === path.slice(slash + 1));

    return {path, content, digest: content.length.toString(16).padStart(64, "0"), entry: found ?? liveEntry(path)};
}

export const protectedPaths: Schema<"EffectiveProtectedPathList"> = {
    items: [
        {
            volume: "",
            path: "secret/config.yml",
            source: `template ${uuid("template/guarded")} version 2`,
            lifted: false,
        },
        {
            volume: "worlds",
            path: "level.dat",
            source: `policy ${uuid("rule/level")}`,
            policyId: uuid("rule/level"),
            lifted: true,
        },
    ],
};

export const fileChange: Schema<"FileChange"> = {
    sessionId: uuid("session/change"),
    changed: 1,
    skipped: 0,
    digest: "f".repeat(64),
};

function usagePoint(minutesAgo: number, values: Partial<Schema<"Usage">>): Schema<"Usage"> {
    return {
        source: "docker",
        measuredAt: ago(minutesAgo),
        fresh: minutesAgo < 0.5,
        unknown: [],
        ...values,
    };
}

function usageSample(
    minutes: number,
    cpu: number,
    memory: number | null,
    disk: number | null,
    received: number | null,
    sent: number | null,
): Schema<"Usage"> {
    const unknown: Schema<"UsageMetric">[] = [];
    const values: Partial<Schema<"Usage">> = {cpuMillis: cpu};

    if (memory === null) {
        unknown.push("memory");
    } else {
        values.memoryBytes = memory * GIB;
    }

    if (disk === null) {
        unknown.push("disk");
    } else {
        values.diskBytes = disk * GIB;
    }

    if (received === null || sent === null) {
        unknown.push("network");
    } else {
        values.receivedBytesPerSecond = received;
        values.sentBytesPerSecond = sent;
    }

    return usagePoint(minutes, {...values, unknown});
}

export const fileSearch: Schema<"FileSearchResult"> = {
    path: "",
    matches: [
        {
            path: "notes.txt",
            entry: liveEntry("notes.txt", {size: NOTES.length}),
            lines: [{number: 2, text: "Ask Jonas about the market feed."}],
        },
        {
            path: "logs",
            entry: liveEntry("logs", {kind: "folder", size: 0, mode: 0o755}),
        },
    ],
    truncated: false,
    skipped: 0,
    scanned: 7,
    limits: {entries: 5000, fileBytes: 1024 ** 2, totalBytes: 32 * 1024 ** 2, results: 50, fileMatches: 3, seconds: 10},
    limitedBy: [],
};

export const usage: Schema<"UsageHistory"> = {
    current: {
        source: "docker",
        measuredAt: ago(0.4),
        fresh: true,
        unknown: [],
        cpuMillis: 1240,
        memoryBytes: 11.1 * GIB,
        diskBytes: 41.6 * GIB,
        receivedBytesPerSecond: 48_200,
        sentBytesPerSecond: 312_000,
    },
    points: [
        usageSample(1_440, 540, 6.2, 38.1, 18_000, 41_000),
        usageSample(1_320, 610, 6.8, null, null, null),
        usageSample(1_200, 720, 7.4, 38.8, 22_400, 68_000),
        usageSample(1_080, 840, 8.1, 39.2, 31_900, 92_000),
        usageSample(960, 930, 8.6, 39.8, 29_500, 121_000),
        usageSample(840, 1_070, 9.2, 40.2, 41_000, 168_000),
        usageSample(720, 1_190, 9.8, 40.6, 52_300, 204_000),
        usageSample(600, 1_340, 10.4, null, null, null),
        usageSample(480, 1_150, 10.7, 41.0, 44_100, 236_000),
        usageSample(360, 1_280, 11.0, 41.2, 50_800, 274_000),
        usageSample(240, 1_410, 11.2, 41.4, 58_600, 302_000),
        usageSample(120, 1_320, 11.0, 41.5, 51_300, 289_000),
        usageSample(0.4, 1_240, 11.1, 41.6, 48_200, 312_000),
    ],
    from: ago(1_440),
    to: NOW,
    bucketSeconds: 3_600,
    aggregation: "avg",
    retentionSeconds: 86_400,
    freshnessDeadlineSeconds: 90,
};

/** The live stream starts with the current measurement, as the server does. */
export function usageStream({current}: Schema<"UsageHistory">): string {
    return `id: ${current.measuredAt ?? ""}\nevent: usage\ndata: ${JSON.stringify(current)}\n\n`;
}

const monitoredInstances = instances.slice(0, 5);

function monitoredMember(
    index: number,
    health: Schema<"MonitoringHealth">,
    memberUsage: Schema<"Usage">,
    concern?: Schema<"MonitoringConcern">,
): Schema<"MonitoringMember"> {
    const instance = monitoredInstances[index] ?? instances[0]!;

    return {
        instanceId: instance.id,
        name: instance.name,
        applicationId: instance.applicationId,
        environmentId: instance.environmentId,
        agentId: instance.agentId,
        provider: "docker",
        labels: instance.labels,
        state: instance.observed.state,
        health,
        ...(concern === undefined ? {} : {concern}),
        usage: memberUsage,
    };
}

const staleUse: Schema<"Usage"> = {
    source: "docker",
    measuredAt: ago(9),
    fresh: false,
    unknown: ["disk", "network"],
    cpuMillis: 610,
    memoryBytes: 4.2 * GIB,
};

const partialUse: Schema<"Usage"> = {
    source: "docker",
    measuredAt: ago(0.6),
    fresh: true,
    unknown: ["memory", "network"],
    cpuMillis: 820,
    diskBytes: 12.4 * GIB,
};

export const monitoringMembers: Schema<"MonitoringMember">[] = [
    monitoredMember(0, "failed", usage.current, {
        code: "failed",
        severity: "critical",
        message: "The instance is in a failed state.",
    }),
    monitoredMember(1, "unreachable", staleUse, {
        code: "unreachable",
        severity: "critical",
        message: "The agent that holds the instance is not reporting, or its provider is unavailable.",
    }),
    monitoredMember(2, "running", staleUse, {
        code: "stale",
        severity: "warning",
        message: "The latest measurement is out of date.",
    }),
    monitoredMember(3, "running", partialUse),
    monitoredMember(4, "stopped", {
        source: "docker",
        measuredAt: ago(0.2),
        fresh: true,
        unknown: [],
        diskBytes: 4.8 * GIB,
    }),
];

export const monitoring: Schema<"MonitoringOverview"> = {
    scope: {id: uuid("root"), kind: "root", name: "Tidewater", path: "/"},
    generatedAt: NOW,
    incomplete: false,
    retentionSeconds: 86_400,
    freshnessDeadlineSeconds: 90,
    counts: {
        total: 5,
        running: 2,
        stopped: 1,
        managed: 0,
        failed: 1,
        transitional: 0,
        pending: 0,
        unreachable: 1,
        unknown: 0,
        fresh: 3,
        stale: 2,
        neverMeasured: 0,
    },
    usage: {
        cpu: {aggregation: "sum", value: 3_600, known: 4, unknown: 1},
        memory: {aggregation: "sum", value: 15.3 * GIB, known: 2, unknown: 3},
        disk: {aggregation: "sum", value: 54 * GIB, known: 3, unknown: 2},
        received: {aggregation: "sum", value: 48_200, known: 1, unknown: 4},
        sent: {aggregation: "sum", value: 312_000, known: 1, unknown: 4},
    },
    attention: monitoringMembers.filter(member => member.concern !== undefined).map(member => ({
        instanceId: member.instanceId,
        name: member.name,
        applicationId: member.applicationId,
        environmentId: member.environmentId,
        ...member.agentId === undefined ? {} : {agentId: member.agentId},
        code: member.concern!.code,
        severity: member.concern!.severity,
        message: member.concern!.message,
    })),
    members: monitoringMembers,
};

const measuredInstance = {
    instanceId: uuid("instance/north/production/1"),
    instanceName: "north-production-1",
    applicationId: apps.north.id,
    environmentId: production.id,
    intervalSeconds: 30,
} as const;

export const metrics: Schema<"InstanceMetricList"> = {
    items: [
        {
            ...measuredInstance,
            name: "chunks_loaded",
            unit: "",
            kind: "gauge",
            state: "stale",
            value: 18_442,
            measuredAt: ago(6),
            problem: "timeout",
            points: [{measuredAt: ago(11), value: 17_910}, {measuredAt: ago(6), value: 18_442}],
        },
        {
            ...measuredInstance,
            name: "logins_total",
            unit: "logins",
            kind: "counter",
            state: "fresh",
            value: 9120,
            ratePerSecond: 0.4,
            measuredAt: ago(0.3),
            points: [
                {measuredAt: ago(5), value: 9000, ratePerSecond: 0.2},
                {measuredAt: ago(0.3), value: 9120, ratePerSecond: 0.4},
            ],
        },
        {
            ...measuredInstance,
            name: "players_online",
            unit: "players",
            kind: "gauge",
            state: "fresh",
            value: 0,
            measuredAt: ago(0.3),
            points: [{measuredAt: ago(5), value: 212}, {measuredAt: ago(0.3), value: 0}],
        },
        {
            ...measuredInstance,
            name: "queue_length",
            unit: "",
            kind: "gauge",
            state: "missing",
            problem: "absent",
            points: [],
        },
    ],
};

export const crashes: Schema<"CrashList"> = {
    items: [
        {
            id: "crash-3",
            releaseId: releaseId("north", production, 48),
            startedAt: ago(60 * 5 + 42),
            at: ago(42),
            exitCode: 137,
            memoryExhausted: true,
            restarted: true,
            output: [
                `${ESCAPE}32mINFO${ESCAPE}0m  [World] Saved region northreach/12.-4 in 41 ms`,
                `${ESCAPE}33mWARN${ESCAPE}0m  [Memory] The heap is 97% full after collection`,
                `${ESCAPE}31mERROR${ESCAPE}0m [Memory] Could not reserve 512 MiB for region northreach/12.-3`,
                "<img src=x onerror=alert(1)> is text here as well",
            ].join("\n"),
        },
        {
            id: "crash-2",
            releaseId: releaseId("north", production, 46),
            startedAt: ago(60 * 24 * 2 + 3),
            at: ago(60 * 24 * 2),
            exitCode: 1,
            memoryExhausted: false,
            restarted: false,
        },
        {id: "crash-1", at: ago(60 * 24 * 3), exitCode: 139, memoryExhausted: false, restarted: true},
    ],
};

type TransferChange = Partial<Schema<"Transfer">>;

function transfer(name: string, {size = 48.2 * GIB, ...extra}: TransferChange): Schema<"Transfer"> {
    return {
        id: uuid(`transfer/${name}`),
        purpose: "upload",
        state: "running",
        route: "relay",
        source: {kind: "client"},
        target: {kind: "instance", instanceId: instances[0]?.id ?? "", path: name},
        ...(extra.source?.archive === true ? {} : {size}),
        partSize: 16 * 1024 * 1024,
        received: 0,
        rate: 0,
        author: {kind: "user", id: uuid("transfer/author"), name: "Wren Halloran"},
        createdAt: ago(12),
        startedAt: ago(12),
        expiresAt: ago(-60 * 24),
        ...extra,
    };
}

function fileJob(name: string, extra: Partial<Schema<"FileJob">>): Schema<"FileJob"> {
    return {
        id: uuid(`file-job/${name}`),
        instanceId: uuid("instance/north/production/1"),
        applicationId: apps.north.id,
        environmentId: production.id,
        agentId: uuid("file-job/agent"),
        action: "copy",
        state: "running",
        phase: "preparing",
        cancelling: false,
        connected: true,
        replace: false,
        managed: false,
        concealed: false,
        items: 0,
        bytes: 0,
        changed: 0,
        skipped: 0,
        partial: false,
        author: {kind: "user", id: uuid("transfer/author"), name: "Wren Halloran"},
        createdAt: ago(6),
        startedAt: ago(6),
        expiresAt: ago(-60 * 24),
        ...extra,
    };
}

export const fileJobs: Schema<"FileJob">[] = [
    fileJob("compress", {
        action: "compress",
        paths: ["world"],
        target: "world-season-4.tar.gz",
        items: 1840,
        totalItems: 5212,
        bytes: 7.4 * GIB,
        totalBytes: 21.9 * GIB,
    }),
    fileJob("delete", {
        action: "delete",
        phase: "erasing",
        paths: ["cache", "logs"],
        items: 48_210,
        totalItems: 61_004,
        cancelling: true,
        connected: false,
    }),
    fileJob("fetch", {
        action: "fetch",
        state: "queued",
        source: "https://example.com",
        path: "maps",
        createdAt: ago(2),
    }),
    fileJob("stopped", {
        action: "delete",
        state: "cancelled",
        paths: ["archive"],
        items: 210,
        totalItems: 940,
        partial: true,
        createdAt: ago(30),
        finishedAt: ago(20),
    }),
    fileJob("full", {
        action: "extract",
        state: "failed",
        path: "terrain-pack.zip",
        target: "maps",
        code: "outcome_unknown",
        partial: true,
        createdAt: ago(50),
        finishedAt: ago(40),
    }),
    fileJob("brief", {
        state: "succeeded",
        path: "notes.txt",
        target: "notes-copy.txt",
        createdAt: ago(55),
        finishedAt: ago(55),
    }),
];

export const transfers: Schema<"Transfer">[] = [
    transfer("world/region.tar", {
        received: 19.6 * GIB,
        rate: 118 * 1024 * 1024,
        target: {kind: "instance", instanceId: instances[0]?.id ?? "", volume: "world", path: "region.tar"},
    }),
    transfer("logs", {
        purpose: "download",
        source: {kind: "instance", instanceId: instances[0]?.id ?? "", path: "logs", archive: true},
        target: {kind: "client"},
        received: 412 * 1024 * 1024,
        rate: 22 * 1024 * 1024,
    }),
    transfer("backups/season-4.tar.gz", {state: "paused", received: 3.1 * GIB}),
    transfer("maps/arena.schem", {state: "waiting", reason: "insufficient_space", size: 6.4 * GIB}),
    transfer("terrain-pack.zip", {
        purpose: "asset",
        state: "verifying",
        target: {kind: "storage", scopeId: apps.arena.id, path: "terrain-pack.zip"},
        size: 1.8 * GIB,
        received: 1.8 * GIB,
    }),
    transfer("logs/latest.log", {
        purpose: "download",
        state: "failed",
        code: "source_changed",
        source: {kind: "instance", instanceId: instances[0]?.id ?? "", path: "logs/latest.log"},
        target: {kind: "client"},
        size: 310 * 1024 * 1024,
        received: 64 * 1024 * 1024,
        finishedAt: ago(4),
    }),
    transfer("level.dat", {
        state: "succeeded",
        size: 88_000,
        received: 88_000,
        digest: digest("level"),
        finishedAt: ago(30),
    }),
];

export const retained: Schema<"RetainedData">[] = [
    {
        instanceId: uuid("retained/south"),
        instanceName: "southmere-production-3",
        applicationId: apps.south.id,
        environmentId: production.id,
        agentId: uuid("syd-02"),
        removedAt: ago(60 * 24 * 3),
        files: true,
        volumes: [{name: "world", bytes: 38.2 * GIB}, {name: "player-backups", bytes: 6.4 * GIB}],
        reportedAt: ago(0.1),
    },
    {
        instanceId: uuid("retained/arena"),
        instanceName: "arena-events-7",
        applicationId: apps.arena.id,
        environmentId: events.id,
        agentId: uuid("per-01"),
        removedAt: ago(60 * 24 * 46),
        files: false,
        volumes: [{name: "replays", bytes: 212 * GIB}],
        reportedAt: ago(0.1),
    },
    {
        instanceId: uuid("retained/lobby"),
        instanceName: "lobby-production-9",
        applicationId: apps.lobby.id,
        environmentId: production.id,
        agentId: uuid("mel-01"),
        removedAt: ago(35),
        files: true,
        volumes: [{name: "cosmetics"}],
        reportedAt: ago(14),
    },
];

function erasure(name: string, state: Schema<"OperationState">): Schema<"Operation"> {
    const instanceId = uuid(`retained/${name}`);

    return {...operation, id: uuid(`operation/erase/${name}`), kind: "erase", state, instanceId};
}

export const erasures: Schema<"Operation">[] = [erasure("arena", "leased"), erasure("lobby", "failed")];

const movedOne = instances.find(item => item.id === uuid("instance/north/production/1"))!;
const movedTwo = instances.find(item => item.id === uuid("instance/north/production/2"))!;

export const moved: Schema<"MovedData">[] = [
    {
        id: uuid("moved/north-1"),
        instanceId: movedOne.id,
        instanceName: movedOne.name,
        applicationId: movedOne.applicationId,
        environmentId: movedOne.environmentId,
        agentId: uuid("syd-01"),
        placement: 1,
        migrationId: uuid("migration/north"),
        files: true,
        volumes: [{name: "world", bytes: 912_680_960}],
        filesBytes: 2_576_980_378,
        measuredAt: ago(120),
        reportedAt: ago(120),
        acceptedAt: ago(115),
        createdAt: ago(125),
    },
    {
        id: uuid("moved/north-2"),
        instanceId: movedTwo.id,
        instanceName: movedTwo.name,
        applicationId: movedTwo.applicationId,
        environmentId: movedTwo.environmentId,
        agentId: uuid("syd-01"),
        placement: 1,
        migrationId: uuid("migration/north-2"),
        files: true,
        volumes: [{name: "world", bytes: 624_951_296}],
        filesBytes: 1_288_490_189,
        measuredAt: ago(8),
        reportedAt: ago(8),
        createdAt: ago(10),
    },
];

export const movedRetention: Schema<"MovedDataRetention"> = {days: 14, updatedAt: ago(60 * 24 * 3)};

export const movedRetentionPreview: Schema<"MovedDataRetentionPreview"> = {
    days: 7,
    count: 1,
    bytes: 3_489_660_338,
    items: [moved[0]!],
};

export const instanceMigrations: Schema<"InstanceMigration">[] = [
    {
        id: uuid("migration/north"),
        workspaceId: workspace.id,
        kind: "relocate",
        state: "started",
        instanceId: movedOne.id,
        targetInstanceId: movedOne.id,
        sourceAgentId: uuid("syd-01"),
        sourcePlacement: 1,
        targetAgentId: uuid("syd-02"),
        releaseId: movedOne.desired.releaseId,
        transferId: uuid("transfer/migration-north"),
        stopOperationId: uuid("operation/migration-stop"),
        deployOperationId: uuid("operation/migration-deploy"),
        sourceRunning: true,
        targetRunning: true,
        cancelling: false,
        author: mira,
        createdAt: ago(125),
        updatedAt: ago(5),
        switchedAt: ago(12),
    },
    {
        id: uuid("migration/north-2"),
        workspaceId: workspace.id,
        kind: "relocate",
        state: "failed",
        instanceId: movedTwo.id,
        targetInstanceId: movedTwo.id,
        sourceAgentId: uuid("syd-01"),
        sourcePlacement: 1,
        targetAgentId: uuid("syd-02"),
        releaseId: movedTwo.desired.releaseId,
        sourceRunning: true,
        targetRunning: true,
        cancelling: false,
        code: "source_changed",
        message: "The data could not be copied.",
        author: mira,
        createdAt: ago(10),
        updatedAt: ago(9),
        finishedAt: ago(9),
    },
    {
        id: uuid("migration/clone-north"),
        workspaceId: workspace.id,
        kind: "clone",
        state: "accepted",
        instanceId: movedOne.id,
        targetInstanceId: uuid("instance/north/production/clone"),
        sourceAgentId: uuid("syd-02"),
        sourcePlacement: 2,
        targetAgentId: uuid("syd-01"),
        releaseId: movedOne.desired.releaseId,
        sourceRunning: true,
        targetRunning: true,
        cancelling: false,
        author: mira,
        createdAt: ago(300),
        updatedAt: ago(290),
        acceptedAt: ago(290),
        finishedAt: ago(290),
    },
];

export const registries: Schema<"Registry">[] = [
    {host: "docker.io", username: "tidewater", updatedAt: ago(60 * 24 * 120)},
    {host: "ghcr.io", username: "tidewater-deploy", updatedAt: ago(60 * 24 * 6)},
    {host: "registry.tidewater.example:5000", username: "runtime", updatedAt: ago(90)},
];

const mainDatabase = uuid("datastore/main");
const analyticsDatabase = uuid("datastore/analytics");

export const datastores: Schema<"Datastore">[] = [
    {
        id: mainDatabase,
        scopeId: root.id,
        ownerId: uuid("mira"),
        ownerName: "Mira Okafor",
        name: "main-db",
        description: "Primary PostgreSQL cluster for the bots and the website.",
        engine: "postgres",
        endpoint: {host: "db.tidewater.internal", port: 5432, database: "tidewater", options: {sslmode: "require"}},
        driver: "fake",
        scopeIds: [root.id, bots.id, web.id],
        createdAt: ago(60 * 24 * 45),
        updatedAt: ago(60 * 24 * 3),
    },
    {
        id: analyticsDatabase,
        scopeId: games.id,
        ownerId: uuid("jonas"),
        ownerName: "Jonas Lindqvist",
        name: "survival-analytics",
        description: "Read replica that only the game servers may query.",
        engine: "mariadb",
        endpoint: {host: "analytics.tidewater.internal", port: 3306, database: "stats"},
        driver: "external",
        scopeIds: [games.id, survival.id],
        createdAt: ago(60 * 24 * 20),
        updatedAt: ago(60 * 24 * 20),
    },
];

export const datastoreOutputs: Record<string, Schema<"DatastoreOutput">[]> = {
    [mainDatabase]: [
        {
            name: "host", description: "Reachable database host name.", secret: false, latestVersion: 1,
            value: "db.tidewater.internal", createdAt: ago(60 * 24 * 45), updatedAt: ago(60 * 24 * 45),
        },
        {
            name: "port", description: "Database port.", secret: false, latestVersion: 1,
            value: "5432", createdAt: ago(60 * 24 * 45), updatedAt: ago(60 * 24 * 45),
        },
        {
            name: "password", description: "Application account password, rotated monthly.", secret: true,
            latestVersion: 3,
            createdAt: ago(60 * 24 * 45), updatedAt: ago(60 * 24 * 3),
        },
    ],
    [analyticsDatabase]: [
        {
            name: "host", description: "Read replica host.", secret: false, latestVersion: 1,
            value: "analytics.tidewater.internal", createdAt: ago(60 * 24 * 20), updatedAt: ago(60 * 24 * 20),
        },
    ],
};

export const datastoreBindings: Record<string, Schema<"DatastoreBinding">[]> = {
    [mainDatabase]: [
        {
            id: uuid("binding/bots"),
            datastoreId: mainDatabase,
            scopeId: bots.id,
            environmentId: production.id,
            items: [
                {output: "host", kind: "variable", path: "database.host", pinnedVersion: 1, source: "literal"},
                {output: "port", kind: "variable", path: "database.port", pinnedVersion: 1, source: "literal"},
                {output: "password", kind: "variable", path: "database.password", pinnedVersion: 3, source: "secret"},
                {
                    output: "password", kind: "file", path: "secrets/database-password", pinnedVersion: 3,
                    source: "secret",
                },
            ],
            createdAt: ago(60 * 24 * 30),
            updatedAt: ago(60 * 24 * 3),
        },
        {
            id: uuid("binding/web"),
            datastoreId: mainDatabase,
            scopeId: web.id,
            items: [
                {output: "host", kind: "variable", path: "database.host", pinnedVersion: 1, source: "literal"},
                {
                    output: "password", kind: "variable", path: "database.password", pinnedVersion: 2, source: "secret",
                },
            ],
            createdAt: ago(60 * 24 * 15),
            updatedAt: ago(60 * 24 * 15),
        },
    ],
    [analyticsDatabase]: [],
};

export const datastoreOperations: Record<string, Schema<"DatastoreOperation">[]> = {
    [mainDatabase]: [
        {
            id: uuid("datastore-operation/1"),
            datastoreId: mainDatabase,
            driver: "fake",
            action: "create",
            state: "succeeded",
            database: "tidewater",
            account: "tidewater_app",
            result: {database: "tidewater", account: "tidewater_app", state: "created"},
            author: mira,
            createdAt: ago(60 * 24 * 45),
            completedAt: ago(60 * 24 * 45),
        },
        {
            id: uuid("datastore-operation/2"),
            datastoreId: mainDatabase,
            driver: "fake",
            action: "archive",
            state: "failed",
            database: "tidewater_old",
            account: "",
            failureCode: "driver_failed",
            failureMessage: "database \"tidewater_old\" does not exist",
            author: jonas,
            createdAt: ago(60 * 24 * 4),
            completedAt: ago(60 * 24 * 4),
        },
    ],
    [analyticsDatabase]: [],
};

export const revealedDatastoreOutput = {name: "password", version: 3, value: "rotated-password-value"};

const backupDigest = (name: string): string => digest(`backup/${name}`);

const northOne = uuid("instance/north/production/1");
const northTwo = uuid("instance/north/production/2");
const arenaOne = uuid("instance/arena/production/1");

export const backupSummary: Schema<"BackupSummary"> = {
    instances: dataInstancesCount(),
    covered: 3,
    withoutBackup: 5,
    available: 5,
    failed: 1,
    inProgress: 1,
    protected: 3,
    storageBytes: 2_819_513_344,
};

function dataInstancesCount(): number {
    return 8;
}

export const backupPolicies: Schema<"BackupPolicy">[] = [
    {
        id: uuid("backup-policy/games"),
        scopeId: uuid("games"),
        name: "Game worlds nightly",
        enabled: true,
        retentionDays: 30,
        retentionCount: 14,
        exclude: ["logs/**", "cache/**"],
        protect: false,
        schedule: {
            id: uuid("backup-schedule/games"),
            policyId: uuid("backup-policy/games"),
            cron: "0 3 * * *",
            timeZone: "Australia/Brisbane",
            enabled: true,
            missedRun: "skip",
            overlap: "skip",
            nextRunAt: "2026-12-01T17:00:00Z",
            lastRunAt: ago(9),
            lastBackupId: uuid("backup/north/1"),
            author: mira,
            createdAt: ago(60 * 24 * 44),
            updatedAt: ago(60 * 24 * 3),
        },
        author: mira,
        createdAt: ago(60 * 24 * 45),
        updatedAt: ago(60 * 24 * 3),
    },
    {
        id: uuid("backup-policy/production"),
        scopeId: uuid("root"),
        name: "Production retention",
        enabled: true,
        retentionDays: 90,
        retentionCount: 30,
        exclude: [],
        protect: true,
        author: jonas,
        createdAt: ago(60 * 24 * 20),
        updatedAt: ago(60 * 24 * 2),
    },
];

export const backups: Schema<"Backup">[] = [
    {
        id: uuid("backup/north/1"),
        workspaceId: workspace.id,
        instanceId: northOne,
        applicationId: uuid("northreach"),
        environmentId: uuid("production"),
        policyId: uuid("backup-policy/games"),
        source: "policy",
        owner: "runtime",
        label: "Before Paper update",
        protected: true,
        protectedAt: ago(60 * 24 * 2),
        protectedBy: "Mira Okafor",
        state: "available",
        running: true,
        archiveTransferId: uuid("backup-transfer/north/1/archive"),
        manifestTransferId: uuid("backup-transfer/north/1/manifest"),
        archiveDigest: backupDigest("north/1/archive"),
        archiveSize: 1_288_490_188,
        archiveProfile: "local",
        manifestDigest: backupDigest("north/1/manifest"),
        manifestSize: 48_120,
        manifestProfile: "local",
        author: mira,
        createdAt: ago(60 * 24 * 5),
        updatedAt: ago(60 * 24 * 5),
        completedAt: ago(60 * 24 * 5 - 4),
    },
    {
        id: uuid("backup/north/2"),
        workspaceId: workspace.id,
        instanceId: northOne,
        applicationId: uuid("northreach"),
        environmentId: uuid("production"),
        source: "manual",
        owner: "runtime",
        label: "After plugin change",
        protected: false,
        state: "available",
        running: false,
        archiveTransferId: uuid("backup-transfer/north/2/archive"),
        manifestTransferId: uuid("backup-transfer/north/2/manifest"),
        archiveDigest: backupDigest("north/2/archive"),
        archiveSize: 1_302_883_328,
        archiveProfile: "local",
        manifestDigest: backupDigest("north/2/manifest"),
        manifestSize: 49_882,
        manifestProfile: "local",
        author: mira,
        createdAt: ago(60 * 24 * 2),
        updatedAt: ago(60 * 24 * 2),
        completedAt: ago(60 * 24 * 2 - 3),
    },
    {
        id: uuid("backup/north/3"),
        workspaceId: workspace.id,
        instanceId: northTwo,
        applicationId: uuid("northreach"),
        environmentId: uuid("production"),
        policyId: uuid("backup-policy/games"),
        source: "policy",
        owner: "runtime",
        protected: false,
        state: "failed",
        code: "digest_mismatch",
        running: true,
        archiveTransferId: uuid("backup-transfer/north/3/archive"),
        archiveDigest: backupDigest("north/3/archive"),
        archiveSize: 987_340_800,
        archiveProfile: "local",
        author: pipeline,
        createdAt: ago(60 * 24 * 1),
        updatedAt: ago(60 * 24 * 1),
    },
    {
        id: uuid("backup/arena/1"),
        workspaceId: workspace.id,
        instanceId: arenaOne,
        applicationId: uuid("arena"),
        environmentId: uuid("production"),
        source: "manual",
        owner: "runtime",
        label: "Tournament reset",
        protected: false,
        state: "available",
        running: true,
        archiveTransferId: uuid("backup-transfer/arena/1/archive"),
        manifestTransferId: uuid("backup-transfer/arena/1/manifest"),
        archiveDigest: backupDigest("arena/1/archive"),
        archiveSize: 138_412_032,
        archiveProfile: "local",
        manifestDigest: backupDigest("arena/1/manifest"),
        manifestSize: 9_814,
        manifestProfile: "local",
        author: jonas,
        createdAt: ago(60 * 8),
        updatedAt: ago(60 * 8),
        completedAt: ago(60 * 8 - 2),
    },
    {
        id: uuid("backup/arena/2"),
        workspaceId: workspace.id,
        instanceId: arenaOne,
        applicationId: uuid("arena"),
        environmentId: uuid("production"),
        source: "manual",
        owner: "runtime",
        protected: true,
        state: "uploading",
        running: true,
        archiveTransferId: uuid("backup-transfer/arena/2/archive"),
        archiveProfile: "local",
        author: mira,
        createdAt: ago(2),
        updatedAt: ago(1),
    },
    {
        id: uuid("backup/panel/north"),
        workspaceId: workspace.id,
        instanceId: northOne,
        applicationId: uuid("northreach"),
        environmentId: uuid("production"),
        source: "import",
        owner: "external",
        label: "Before migration",
        protected: true,
        state: "available",
        running: false,
        archiveDigest: backupDigest("panel/north/archive"),
        archiveSize: 764_411_904,
        archiveProfile: "previous-panel",
        manifestDigest: backupDigest("panel/north/manifest"),
        manifestSize: 31_240,
        externalPanel: "pterodactyl",
        externalBackupId: uuid("panel-backup/north"),
        externalServerId: uuid("panel-server/north"),
        externalName: "Before migration",
        externalChecksum: `sha1:${backupDigest("panel/north/checksum").slice(0, 40)}`,
        externalSize: 764_411_904,
        externalLocked: true,
        externalCompletedAt: ago(60 * 24 * 9),
        externalIgnoredFiles: ["logs/**"],
        externalVerifiedAt: ago(60 * 24 * 8),
        author: mira,
        createdAt: ago(60 * 24 * 8),
        updatedAt: ago(60 * 24 * 8),
        completedAt: ago(60 * 24 * 8),
    },
    {
        id: uuid("backup/panel/arena"),
        workspaceId: workspace.id,
        instanceId: arenaOne,
        applicationId: uuid("arena"),
        environmentId: uuid("production"),
        source: "import",
        owner: "external",
        label: "Old arena snapshot",
        protected: false,
        state: "missing",
        code: "backup_missing",
        running: false,
        archiveProfile: "previous-panel",
        externalPanel: "pelican",
        externalBackupId: uuid("panel-backup/arena"),
        externalServerId: uuid("panel-server/arena"),
        externalName: "Old arena snapshot",
        externalSize: 512_000_000,
        externalLocked: false,
        externalCompletedAt: ago(60 * 24 * 20),
        externalIgnoredFiles: [],
        author: mira,
        createdAt: ago(60 * 24 * 19),
        updatedAt: ago(60 * 24 * 18),
    },
];

export const backupExemptions: Schema<"BackupExemption">[] = [
    {
        id: uuid("backup-exemption/arena"),
        policyId: uuid("backup-policy/games"),
        instanceId: arenaOne,
        instanceName: "Arena",
        reason: "Tournament weekend resets would lose the snapshot",
        endsAt: "2026-12-05T00:00:00Z",
        author: mira,
        createdAt: ago(60 * 24 * 4),
    },
];

export const backupRestores: Schema<"BackupRestore">[] = [
    {
        id: uuid("restore/north"),
        workspaceId: workspace.id,
        backupId: uuid("backup/north/1"),
        instanceId: northOne,
        applicationId: uuid("northreach"),
        environmentId: uuid("production"),
        archiveTransferId: uuid("restore-transfer/north/archive"),
        manifestTransferId: uuid("restore-transfer/north/manifest"),
        operationId: uuid("restore-operation/north"),
        state: "restored",
        running: true,
        dataKept: true,
        dataDeleting: false,
        undoable: true,
        author: mira,
        createdAt: ago(40),
        updatedAt: ago(35),
        finishedAt: ago(35),
    },
    {
        id: uuid("restore/arena"),
        workspaceId: workspace.id,
        backupId: uuid("backup/arena/1"),
        instanceId: arenaOne,
        applicationId: uuid("arena"),
        environmentId: uuid("production"),
        state: "failed",
        code: "insufficient_space",
        running: true,
        dataKept: false,
        dataDeleting: false,
        undoable: false,
        author: jonas,
        createdAt: ago(60 * 5),
        updatedAt: ago(60 * 5),
        finishedAt: ago(60 * 5),
    },
    {
        id: uuid("restore/accepted"),
        workspaceId: workspace.id,
        backupId: uuid("backup/arena/1"),
        instanceId: arenaOne,
        applicationId: uuid("arena"),
        environmentId: uuid("production"),
        state: "accepted",
        running: true,
        dataKept: true,
        dataDeleting: false,
        undoable: true,
        undoUntil: ago(-60 * 24 * 5),
        keptUntil: ago(-60 * 24 * 5),
        author: jonas,
        createdAt: ago(60 * 24 * 2 + 30),
        updatedAt: ago(60 * 24 * 2),
        finishedAt: ago(60 * 24 * 2 + 20),
        acceptedAt: ago(60 * 24 * 2),
        acceptedBy: jonas.name,
    },
    {
        id: uuid("restore/undone"),
        workspaceId: workspace.id,
        backupId: uuid("backup/north/1"),
        instanceId: northOne,
        applicationId: uuid("northreach"),
        environmentId: uuid("production"),
        state: "undone",
        running: true,
        dataKept: true,
        dataDeleting: false,
        undoable: false,
        keptUntil: ago(-60 * 24 * 6),
        undoneAt: ago(60 * 24),
        undoneBy: mira.name,
        undoReason: "The backup was taken before the season reset",
        author: mira,
        createdAt: ago(60 * 26),
        updatedAt: ago(60 * 24),
        finishedAt: ago(60 * 25),
    },
];

export const backupBatches: Schema<"BackupBatch">[] = [
    {
        id: uuid("backup-batch/games"),
        action: "backup",
        state: "failed",
        allOrNothing: false,
        author: mira,
        createdAt: ago(60 * 24 * 1),
        finishedAt: ago(60 * 24 * 1 - 8),
        items: [
            {instanceId: northOne, applicationId: uuid("northreach"), environmentId: uuid("production"), position: 0,
                state: "succeeded", backupId: uuid("backup/north/2")},
            {instanceId: northTwo, applicationId: uuid("northreach"), environmentId: uuid("production"), position: 1,
                state: "failed", code: "digest_mismatch", backupId: uuid("backup/north/3")},
            {instanceId: arenaOne, applicationId: uuid("arena"), environmentId: uuid("production"), position: 2,
                state: "refused", code: "forbidden"},
        ],
    },
];
