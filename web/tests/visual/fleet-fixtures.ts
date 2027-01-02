import type {Schema} from "../../src/api/client";

import * as data from "./fixtures";
import {ago, uuid} from "./fixtures";

/**
 * A busy workspace with about sixty instances of games, websites, bots, and databases in six groups, on seven machines,
 * and in every state. Pass `FLEET` as the overrides of a screen that has to stay readable at a realistic size.
 */

type Scope = Schema<"Scope">;
type Instance = Schema<"Instance">;
type Member = Schema<"MonitoringMember">;

const GIB = 1024 ** 3;
const MIB = 1024 ** 2;
const DAY = 60 * 24;

const root: Scope = data.scopes.find(item => item.kind === "root")!;

const [production, staging, events] = data.environments as [
    Schema<"Environment">, Schema<"Environment">, Schema<"Environment">,
];

function scope(name: string, slug: string, kind: Scope["kind"], parent: Scope): Scope {
    const path = parent.kind === "root" ? `/${slug}` : `${parent.path}/${slug}`;

    return {
        id: uuid(`fleet/${slug}`), parentId: parent.id, kind, slug, name, path, includes: false,
        createdAt: ago(DAY * 90),
    };
}

const games = scope("Game servers", "games", "group", root);
const survival = scope("Survival", "survival", "group", games);
const minigames = scope("Minigames", "minigames", "group", games);
const web = scope("Web", "web", "group", root);
const bots = scope("Discord bots", "bots", "group", root);
const storage = scope("Data services", "data-services", "group", root);

interface Shape {
    readonly name: string;
    readonly slug: string;
    readonly parent: Scope;
    readonly place: Schema<"Environment">;
    readonly count: number;
    readonly agent: string;
    /** In GiB. */
    readonly memory: number;
    readonly port: number;
}

function shape(
    name: string,
    slug: string,
    parent: Scope,
    place: Schema<"Environment">,
    count: number,
    agent: string,
    memory: number,
    port: number,
): Shape {
    return {name, slug, parent, place, count, agent, memory, port};
}

const shapes: readonly Shape[] = [
    shape("Northreach", "northreach", survival, production, 6, "syd-02", 12, 25565),
    shape("Northreach", "northreach", survival, staging, 2, "syd-03", 6, 25565),
    shape("Southmere", "southmere", survival, production, 4, "syd-02", 10, 25565),
    shape("Skyward Isles", "skyward-isles", survival, production, 3, "mel-02", 8, 25565),
    shape("Arena", "arena", minigames, production, 8, "syd-01", 4, 25565),
    shape("Arena", "arena", minigames, events, 4, "per-01", 4, 25565),
    shape("Build Battle", "build-battle", minigames, production, 4, "syd-03", 3, 25565),
    shape("Hide and Seek", "hide-and-seek", minigames, production, 3, "syd-03", 3, 25565),
    shape("Lobby", "lobby", games, production, 4, "syd-01", 2, 25565),
    shape("Network proxy", "network-proxy", games, production, 2, "syd-01", 1, 25577),
    shape("Website", "website", web, production, 3, "syd-02", 1, 3000),
    shape("Website", "website", web, staging, 1, "syd-03", 1, 3000),
    shape("Customer support portal", "customer-support-portal", web, production, 2, "mel-02", 2, 8080),
    shape("Status API", "status-api", web, production, 2, "mel-01", 0.5, 8080),
    shape("Image resizer", "image-resizer", web, production, 3, "syd-03", 1, 9000),
    shape("Moderation bot", "moderation", bots, production, 2, "syd-01", 0.5, 0),
    shape("Moderation bot", "moderation", bots, staging, 1, "syd-03", 0.5, 0),
    shape("Tickets bot", "tickets", bots, production, 1, "mel-01", 0.5, 0),
    shape("PostgreSQL", "postgresql", storage, production, 2, "syd-04", 16, 5432),
    shape("Redis", "redis", storage, production, 2, "syd-04", 4, 6379),
    shape("Metrics collector", "metrics-collector", storage, production, 1, "syd-04", 2, 9090),
];

const applications = new Map(shapes.map(({name, slug, parent}) => [slug, scope(name, slug, "application", parent)]));

export const fleetScopes: Scope[] = [
    root, games, survival, minigames, web, bots, storage, ...applications.values(),
];

const model: Schema<"Agent"> = data.agents[0]!;

function agent(name: string, memory: number, change: Partial<Schema<"Agent">> = {}): Schema<"Agent"> {
    return {
        ...model,
        id: uuid(name),
        name,
        labels: {region: name.slice(0, 3), disk: "nvme"},
        capacity: {memoryBytes: memory * GIB, cpuMillis: memory * 250},
        ...change,
    };
}

export const fleetAgents: Schema<"Agent">[] = [
    agent("syd-01", 64),
    agent("syd-02", 128),
    agent("syd-03", 64),
    agent("syd-04", 64),
    agent("mel-01", 32, {state: "offline", reportedAt: ago(14)}),
    agent("mel-02", 64),
    agent("per-01", 32, {cordoned: true}),
];

/** The names of the instances that are out of the ordinary, with what happened to them. */
const EXCEPTIONS: Readonly<Record<string, Partial<Instance["observed"]> & {
    readonly off?: boolean;
    readonly busy?: boolean;
    readonly behind?: boolean;
}>> = {
    "northreach-production-3": {behind: true, busy: true, state: "starting", ready: false},
    "northreach-production-4": {behind: true},
    "arena-production-2": {state: "failed", ready: false, message: "Exited with status 137 four times in 2 min."},
    "arena-production-7": {ready: false},
    "arena-events-3": {off: true, state: "stopped", ready: false},
    "arena-events-4": {off: true, state: "stopped", ready: false},
    "lobby-production-1": {drifted: ["config/server.yaml", "motd.txt"]},
    "build-battle-production-4": {off: true, state: "stopped", ready: false},
    "website-staging-1": {off: true, state: "stopped", ready: false},
    "image-resizer-production-3": {state: "pending", ready: false},
    "southmere-production-4": {busy: true, state: "stopped", ready: false},
    "customer-support-portal-production-2": {state: "stopped", ready: false},
};

function instance(shape: Shape, index: number, order: number): Instance {
    const {slug, place, agent: host, port} = shape;
    const name = `${slug}-${place.slug}-${index}`;
    const {off = false, busy = false, behind = false, ...change} = EXCEPTIONS[name] ?? {};
    const id = uuid(`fleet/instance/${name}`);
    const releaseId = uuid(`fleet/release/${slug}/${place.slug}`);
    const pending = change.state === "pending";
    const lost = host === "mel-01";

    return {
        id,
        serverUuid: {value: id, chosen: false, pending: false},
        name,
        applicationId: applications.get(slug)!.id,
        environmentId: place.id,
        labels: {},
        ...(pending ? {} : {agentId: uuid(host)}),
        ...(busy ? {operationId: uuid("operation/1")} : {}),
        desired: {running: !off, removed: false, releaseId},
        observed: {
            state: lost ? "unknown" : "running",
            ready: !lost,
            ...(pending ? {} : {
                releaseId: behind ? uuid(`fleet/release/${slug}/${place.slug}/previous`) : releaseId,
                reportedAt: ago(lost ? 14 : 0.1),
                startedAt: ago(60 * (3 + order * 7 % 400)),
            }),
            ports: port === 0 || pending ? [] : [{name: "main", container: port, host: 20_000 + order}],
            drifted: [],
            ...change,
        },
        createdAt: ago(DAY * 30),
    };
}

export const fleetInstances: Instance[] = shapes
    .flatMap(shape => Array.from({length: shape.count}, (_, index) => [shape, index + 1] as const))
    .map(([shape, index], order) => instance(shape, index, order));

const fleetReleases: Schema<"Release">[] = shapes.flatMap(({slug, place}, index) =>
    (["", "/previous"] as const).map(suffix => ({
        ...data.releases[0]!,
        id: uuid(`fleet/release/${slug}/${place.slug}${suffix}`),
        applicationId: applications.get(slug)!.id,
        environmentId: place.id,
        revision: suffix === "" ? 40 + index % 9 : 31,
        createdAt: ago(suffix === "" ? 60 * (index + 1) : DAY * 12),
    })));

const fleetTargets: Schema<"Target">[] = shapes.map(({slug, place, count}) => {
    const applicationId = applications.get(slug)!.id;
    const own = fleetInstances.filter(item => item.applicationId === applicationId && item.environmentId === place.id);

    return {
        ...data.targets[0]!,
        id: uuid(`fleet/target/${slug}/${place.slug}`),
        applicationId,
        environmentId: place.id,
        replicas: count,
        labels: {},
        activeReleaseId: uuid(`fleet/release/${slug}/${place.slug}`),
        status: {
            pending: own.filter(item => item.observed.state === "pending").length,
            running: own.filter(item => ["running", "starting"].includes(item.observed.state)).length,
            ready: own.filter(item => item.observed.ready).length,
            unknown: own.filter(item => item.observed.state === "unknown").length,
        },
    };
});

const HEALTH: Readonly<Record<Schema<"InstanceState">, Schema<"MonitoringHealth">>> = {
    pending: "pending",
    unknown: "unreachable",
    starting: "transitional",
    running: "running",
    stopped: "stopped",
    failed: "failed",
    damaged: "failed",
    managed: "managed",
};

function measure(item: Instance, order: number): Schema<"Usage"> {
    const {memory} = shapes.find(shape => item.applicationId === applications.get(shape.slug)!.id)!;
    const live = item.observed.state === "running" || item.observed.state === "starting";

    if (item.observed.state === "pending") {
        return {fresh: false, unknown: ["cpu", "memory", "disk", "network"]};
    }

    return {
        source: "docker",
        measuredAt: ago(item.observed.state === "unknown" ? 14 : 0.2),
        fresh: item.observed.state !== "unknown",
        unknown: [],
        diskBytes: (memory * 2 + order % 5) * GIB,
        ...(live || item.observed.state === "unknown" ? {
            cpuMillis: 40 + order * 137 % (memory * 260),
            memoryBytes: Math.round(memory * GIB * (0.35 + order * 29 % 60 / 100)),
            memoryTotalBytes: memory * GIB,
            receivedBytesPerSecond: 800 + order * 7919 % 90_000,
            sentBytesPerSecond: 1200 + order * 6271 % 420_000,
        } : {}),
    };
}

const fleetMembers: Member[] = fleetInstances.map((item, order) => ({
    instanceId: item.id,
    name: item.name,
    applicationId: item.applicationId,
    environmentId: item.environmentId,
    ...(item.agentId === undefined ? {} : {agentId: item.agentId}),
    provider: "docker",
    labels: {},
    state: item.observed.state,
    health: HEALTH[item.observed.state],
    ...(item.observed.state === "failed" ? {
        concern: {code: "failed", severity: "critical", message: "The instance is in a failed state."} as const,
    } : {}),
    ...(item.observed.state === "unknown" ? {
        concern: {
            code: "unreachable", severity: "critical", message: "The machine of this instance is not reporting.",
        } as const,
    } : {}),
    usage: measure(item, order),
}));

function add(members: readonly Member[], pick: (usage: Schema<"Usage">) => number | undefined) {
    const values = members.flatMap(({usage}) => usage.fresh ? pick(usage) ?? [] : []);

    return {
        aggregation: "sum" as const,
        value: values.reduce((total, value) => total + value, 0),
        known: values.length,
        unknown: members.length - values.length,
    };
}

function monitor(members: readonly Member[]): Schema<"MonitoringOverview"> {
    const count = (health: Member["health"]): number => members.filter(item => item.health === health).length;
    const fresh = members.filter(({usage}) => usage.fresh).length;
    const measured = members.filter(({usage}) => usage.measuredAt !== undefined).length;

    return {
        ...data.monitoring,
        counts: {
            total: members.length,
            running: count("running"),
            stopped: count("stopped"),
            managed: count("managed"),
            failed: count("failed"),
            transitional: count("transitional"),
            pending: count("pending"),
            unreachable: count("unreachable"),
            unknown: count("unknown"),
            fresh,
            stale: measured - fresh,
            neverMeasured: members.length - measured,
        },
        usage: {
            cpu: add(members, usage => usage.cpuMillis),
            memory: add(members, usage => usage.memoryBytes),
            disk: add(members, usage => usage.diskBytes),
            received: add(members, usage => usage.receivedBytesPerSecond),
            sent: add(members, usage => usage.sentBytesPerSecond),
        },
        attention: members.flatMap(({concern, instanceId, name, applicationId, environmentId, agentId}) =>
            concern === undefined ? [] : [{
                instanceId, name, applicationId, environmentId, ...(agentId === undefined ? {} : {agentId}), ...concern,
            }]),
        members: [...members].sort((left, right) => Number(right.concern !== undefined)
            - Number(left.concern !== undefined)),
    };
}

function choose<Item extends {readonly applicationId: string; readonly environmentId: string}>(
    items: readonly Item[],
    address: URL,
): readonly Item[] {
    return items.filter(item => (["applicationId", "environmentId"] as const)
        .every(key => [null, item[key]].includes(address.searchParams.get(key))));
}

const capacityModel: Schema<"CapacityAgent"> = data.capacity.agents[0]!;

const fleetCapacity: Schema<"Capacity"> = {
    agents: fleetAgents.map(({id, name, state, cordoned, capacity, labels, providers}) => {
        const own = fleetInstances.filter(item => item.agentId === id);

        const memoryBytes = own.reduce((total, item) => total + GIB * shapes
            .find(shape => item.applicationId === applications.get(shape.slug)!.id)!.memory, 0);

        return {
            ...capacityModel,
            agentId: id, name, state, cordoned, labels, providers,
            fresh: state === "online",
            instances: own.length,
            total: capacity,
            reserved: {memoryBytes, cpuMillis: own.length * 500},
            available: {
                memoryBytes: (capacity.memoryBytes ?? 0) - memoryBytes,
                cpuMillis: (capacity.cpuMillis ?? 0) - own.length * 500,
            },
        };
    }),
    unsatisfied: [{
        ...data.capacity.unsatisfied[0]!,
        applicationId: applications.get("image-resizer")!.id,
        environmentId: production.id,
        instances: 1,
        labels: {gpu: "true"},
        resources: {memoryBytes: 512 * MIB},
        reasons: [{agentId: uuid("syd-03"), code: "label_mismatch", message: "The label gpu is missing."}],
    }],
};

/** Overrides for `serve` and for the `overrides` of a screen. */
export const FLEET: Readonly<Record<string, unknown>> = {
    scopes: (address: URL) => ({items: address.searchParams.has("deleted") ? [] : fleetScopes}),
    agents: {items: fleetAgents},
    capacity: fleetCapacity,
    targets: (address: URL) => ({items: choose(fleetTargets, address)}),
    releases: (address: URL) => ({items: choose(fleetReleases, address)}),
    deployments: {items: []},
    instances: (address: URL) => ({
        items: choose(fleetInstances, address)
            .filter(item => [null, item.agentId].includes(address.searchParams.get("agentId"))),
    }),
    "monitoring/overview": (address: URL) => monitor(choose(fleetMembers, address)),
    ...Object.fromEntries(fleetInstances.map(item => [`instances/${item.id}`, item])),
    ...Object.fromEntries(fleetReleases.map(item => [`releases/${item.id}`, item])),
};
