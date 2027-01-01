import type {Schema} from "../../src/api/client";
import {ago, contents, instances, scopes, targets, uuid} from "./fixtures";
import {refuse, type Overrides} from "./serve";

/** Live changes, discovered files, and their policies in the workspace of the other fixtures. */

type LiveChange = Schema<"LoopChange">;

const jonas: Schema<"Actor"> = {kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"};
const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: "Mira Okafor"};
const system: Schema<"Actor"> = {kind: "system", name: "Loop"};

const production = uuid("production");
const SERVER = contents["config/server.yaml"] ?? "";
const CLAIMS = contents["plugins/claims.json"] ?? "";

function place(slug: string): string {
    return scopes.find(scope => scope.slug === slug)?.id ?? "";
}

function digest(letter: string): string {
    return letter.repeat(64);
}

type LiveEdit = Partial<LiveChange> & Pick<LiveChange, "path" | "state">;

/** A change on the numbered instance of an application in production. */
function change(name: string, app: string, index: number, update: LiveEdit): LiveChange {
    const instance = instances.find(item => item.name === `${app}-production-${index}`)!;

    return {
        id: uuid(`loop/${name}`),
        applicationId: place(app),
        environmentId: production,
        instanceId: instance.id,
        instanceName: instance.name,
        releaseId: instance.observed.releaseId ?? "",
        form: "patch",
        digest: digest("a"),
        size: 1_284,
        count: 1,
        firstAt: ago(38),
        latestAt: ago(12),
        origin: {kind: "unknown"},
        policy: {policyId: uuid("policy/loop"), version: 3, mode: "proposal", drift: "tolerate"},
        updatedAt: ago(11),
        ...update,
    };
}

function patched(
    before: string,
    operations: readonly Schema<"PatchOperation">[],
    replacements: Readonly<Record<string, string>>,
    conflicts: readonly string[] = [],
): Schema<"LoopDetail"> {
    const after = Object.entries(replacements).reduce((text, [from, to]) => text.replace(from, to), before);

    return {
        format: before.startsWith("{") ? "json" : "yaml",
        // The contract leaves the shape of a patch open, which the generated type cannot say.
        patch: {operations} as never,
        before,
        after,
        destination: {scopeId: place("northreach"), environmentId: production},
        violations: [],
        conflicts: conflicts.map(path => ({path})),
    };
}

/** What the application sets itself in production, so that a change can give a key back to the group. */
export const ownEntry: Schema<"Entry"> = {
    id: uuid("entry/loop"),
    scopeId: place("northreach"),
    environmentId: production,
    kind: "patch",
    path: "config/server.yaml",
    mandatory: false,
    include: [],
    exclude: [],
    deleted: false,
    revision: 48,
    patch: {operations: [{op: "set", path: ["storage", "autosave-seconds"], value: 60, expect: 300}]},
};

/** Sets a key, removes one, and gives one back to the group, which are the three things a change can do. */
export const edited = change("edited", "northreach", 1, {
    path: "config/server.yaml",
    state: "held",
    reason: "destructive",
    count: 3,
    origin: {kind: "session", actor: jonas, sessionId: uuid("session")},
    instances: [instances[1]!.id],
    detail: patched(SERVER.replace("autosave-seconds: 300", "autosave-seconds: 60"), [
        {op: "set", path: ["network", "compression-threshold"], value: 512},
        {op: "remove", path: ["network", "proxy-protocol"]},
        {op: "set", path: ["storage", "autosave-seconds"], value: 300},
    ], {
        "compression-threshold: 256": "compression-threshold: 512",
        "  proxy-protocol: true\n": "",
        "autosave-seconds: 60": "autosave-seconds: 300",
    }),
});

const divergent = {path: "plugins/claims.json", state: "conflict", reason: "instances_diverge"} as const;

export const diverged = change("diverged", "arena", 1, {
    ...divergent,
    detail: patched(CLAIMS, [
        {op: "set", path: ["limits", "claims"], value: 16},
    ], {"\"claims\": 12": "\"claims\": 16"}),
});

export const rival = change("rival", "arena", 3, {
    ...divergent,
    digest: digest("b"),
    origin: {kind: "session", actor: jonas, sessionId: uuid("session")},
    latestAt: ago(26),
    detail: patched(CLAIMS, [
        {op: "set", path: ["limits", "claims"], value: 20},
        {op: "set", path: ["limits", "homes"], value: 8},
    ], {"\"claims\": 12": "\"claims\": 20", "\"homes\": 5": "\"homes\": 8"}),
});

export const overtaken = change("overtaken", "southmere", 1, {
    path: "config/server.yaml",
    state: "conflict",
    reason: "source_changed",
    detail: patched(SERVER, [
        {op: "set", path: ["storage", "autosave-seconds"], value: 120},
        {op: "set", path: ["storage", "backups", "keep"], value: 30},
    ], {"autosave-seconds: 300": "autosave-seconds: 120", "keep: 14": "keep: 30"}, ["storage.autosave-seconds"]),
});

export const guarded = change("guarded", "northreach", 2, {
    path: "plugins/bridge/config.yaml",
    state: "held",
    reason: "credential",
    findings: [
        {kind: "name", confidence: "likely", key: ["database", "password"], reference: "bridge.database.password"},
        {kind: "address", confidence: "certain", key: ["notify", "webhook"], reference: "bridge.notify.webhook"},
        {kind: "random", confidence: "possible", key: ["session", "salt"]},
    ],
    detail: patched(
        "database:\n  host: db-01.internal\n  password: ${bridge.database.password}\nnotify:\n  webhook: \"\"\n",
        [{op: "set", path: ["database", "host"], value: "db-02.internal"}],
        {"db-01": "db-02"},
    ),
});

const missing = change("missing", "lobby", 1, {
    path: "motd.txt",
    state: "held",
    reason: "missing_file",
    form: "missing",
    dueAt: ago(-95),
    action: "restore",
    latestAt: ago(140),
});

export const secretive = change("secretive", "status-api", 1, {
    path: "config/settings.toml",
    state: "withheld",
    reason: "secret_changed",
    form: "withheld",
    withheld: [{reason: "secret_changed", key: ["auth", "signing-key"]}, {reason: "too_large", key: []}],
    latestAt: ago(200),
});

export const rebuilt = change("rebuilt", "lobby", 1, {
    path: "plugins/portals.jar",
    state: "held",
    reason: "upload_pending",
    form: "asset",
    size: 4_718_592,
    upload: {state: "wanted"},
    latestAt: ago(3),
});

export const upgraded = change("upgraded", "arena", 1, {
    path: "plugins/regions-7.0.9.jar",
    state: "proposed",
    form: "missing",
    digest: undefined,
    size: undefined,
    successor: {path: "plugins/regions-7.0.10.jar", digest: digest("c"), size: 3_250_585},
    upload: {state: "stored", assetId: uuid("asset/regions"), version: 4},
    proposalId: uuid("proposal"),
    latestAt: ago(25),
});

export const failing = change("failing", "lobby", 2, {
    path: "plugins/holograms.jar",
    state: "held",
    reason: "upload_failed",
    message: "The file changed on the machine before it was uploaded.",
    form: "asset",
    size: 812_004,
    upload: {state: "failed", code: "source_changed"},
    latestAt: ago(47),
});

const noisy = change("noisy", "arena", 2, {
    path: "data/standings.yaml",
    state: "suppressed",
    reason: "oscillation",
    count: 214,
    latestAt: ago(1),
});

const proposed = change("proposed", "southmere", 2, {
    path: "motd.txt",
    state: "proposed",
    form: "content",
    proposalId: uuid("proposal"),
    latestAt: ago(55),
});

const observed = change("observed", "website", 1, {path: "nginx/site.conf", state: "observed", form: "content"});

const published = change("published", "website", 2, {
    path: "nginx/headers.conf",
    state: "published",
    form: "content",
    revision: 47,
    decidedBy: mira,
    decidedAt: ago(320),
    latestAt: ago(330),
});

export const liveChanges: readonly LiveChange[] = [
    diverged, rival, overtaken, edited, guarded, rebuilt, failing, missing, secretive, noisy, proposed, upgraded,
    observed, published,
];

/** What can be decided about each credential of the two changes that hold some. */
const guardedCredentials: Schema<"LoopCredentialList"> = {
    changeId: guarded.id,
    digest: digest("a"),
    items: [
        {
            key: ["database", "password"],
            reason: "credential",
            confidence: "likely",
            decisions: ["adopt", "map", "except"],
            name: "bridge.database.password",
            place: {scopeId: place("northreach"), environmentId: production},
            hiddenUses: 0,
            latest: {
                decision: "adopt",
                action: "publish",
                state: "refused",
                reason: "The bridge moved to another database.",
                author: jonas,
                decidedAt: ago(30),
                code: "agent_unanswered",
                message: "The agent did not deliver the credential in time. Check that it is connected.",
            },
        },
        {
            key: ["notify", "webhook"],
            reason: "credential",
            confidence: "certain",
            decisions: ["adopt", "map", "except"],
            name: "bridge.notify.webhook",
            place: {scopeId: place("northreach"), environmentId: production},
            hiddenUses: 0,
        },
        {
            key: ["session", "salt"],
            reason: "credential",
            confidence: "possible",
            decisions: ["adopt", "map", "except"],
            name: "bridge.session.salt",
            place: {scopeId: place("northreach"), environmentId: production},
            hiddenUses: 0,
            latest: {
                decision: "adopt",
                action: "publish",
                state: "waiting",
                reason: "The bridge needs it on every instance.",
                author: mira,
                decidedAt: ago(1),
            },
        },
    ],
};

const secretiveCredentials: Schema<"LoopCredentialList"> = {
    changeId: secretive.id,
    digest: digest("a"),
    items: [{
        key: ["auth", "signing-key"],
        reason: "secret_changed",
        decisions: ["rotate", "map"],
        name: "status.signing-key",
        place: {scopeId: place("status-api"), environmentId: production},
        secret: {
            variable: "SIGNING_KEY",
            secretId: uuid("secret/session"),
            name: "session-key",
            scopeId: place("web"),
        },
        uses: [{scopeId: place("website"), variable: "SESSION_KEY"}],
        hiddenUses: 2,
        confirmation: digest("d"),
    }],
};

/** One credential is stored while the other is refused, as it happens when a file changes meanwhile. */
export const credentialAnswer: Schema<"LoopCredentialResult"> = {
    items: [
        {changeId: guarded.id, key: ["database", "password"], accepted: true, state: "waiting"},
        {
            changeId: guarded.id,
            key: ["notify", "webhook"],
            accepted: false,
            code: "content_changed",
            message: "The file is not the one you looked at any more. Look at it again.",
        },
    ],
};

export const liveEvents: readonly Schema<"LoopEvent">[] = [
    {state: "held", reason: "destructive", actor: system, at: ago(11)},
    {state: "pending", reason: "settling", actor: system, at: ago(12)},
    {state: "superseded", reason: "newer_content", actor: system, at: ago(38)},
].map((event, index) => ({
    ...event,
    id: uuid(`loop/event/${index}`),
    changeId: edited.id,
    applicationId: edited.applicationId,
    environmentId: edited.environmentId,
}));

function watched(app: string, update: Partial<Schema<"LoopTarget">> = {}): Schema<"LoopTarget"> {
    const target = targets.find(item => item.applicationId === place(app) && item.environmentId === production)!;

    return {
        applicationId: target.applicationId,
        environmentId: production,
        mode: "proposal",
        drift: "tolerate",
        apply: "manual",
        counts: {},
        instances: target.replicas,
        agents: {current: target.replicas, stale: 0, missing: 0},
        diagnostics: [],
        ...update,
    };
}

export const suspension: Schema<"LoopSuspension"> = {
    since: ago(64),
    code: "loss",
    missing: 18,
    managed: 21,
    instanceId: instances.find(item => item.name === "southmere-production-1")!.id,
    message: "18 of 21 managed files are missing on southmere-production-1.",
};

export const loopTargets: readonly Schema<"LoopTarget">[] = [
    watched("southmere", {suspension, counts: {conflict: 1, proposed: 1}, latestAt: ago(12)}),
    watched("northreach", {
        mode: "direct",
        apply: "live",
        counts: {held: 2},
        latestAt: ago(12),
        agents: {current: 2, stale: 1, missing: 0},
    }),
    watched("arena", {
        counts: {conflict: 2, suppressed: 1},
        latestAt: ago(1),
        diagnostics: [
            {
                code: "churn",
                instanceId: instances.find(item => item.name === "arena-production-2")!.id,
                path: "data/standings.yaml",
                message: "This file changes often, so Loop publishes its latest content only now and then. "
                    + "Keys that change most: updated-at.",
            },
            {
                code: "state_invalid",
                instanceId: instances.find(item => item.name === "arena-production-4")!.id,
                message: "",
            },
        ],
    }),
    watched("lobby", {mode: "observe", apply: "live", counts: {held: 1}, latestAt: ago(140)}),
    watched("website", {mode: "observe", counts: {observed: 1}, latestAt: ago(12)}),
    watched("status-api", {
        mode: "authoritative",
        counts: {withheld: 1},
        latestAt: ago(200),
        agents: {current: 0, stale: 0, missing: 1},
    }),
];

/** Shows how published configuration reaches the applications whose policy applies it live. */
export const liveTargets: readonly Schema<"Target">[] = targets.map((target): Schema<"Target"> => {
    if (target.environmentId !== production) {
        return target;
    }

    if (target.applicationId === place("northreach")) {
        return {
            ...target,
            live: {
                state: "blocked",
                revision: 48,
                code: "path_manual",
                message: "The revision also changes a file whose policy leaves deployment to people.",
                path: "config/server.yaml",
                updatedAt: ago(3),
            },
        };
    }

    return target.applicationId === place("lobby")
        ? {...target, live: {state: "current", revision: 48, updatedAt: ago(40)}}
        : target;
});

const COMPLETE: Schema<"LoopSettings"> = {
    mode: "proposal",
    drift: "tolerate",
    toleranceMinutes: 120,
    followUp: "escalate",
    destination: "environment",
    apply: "manual",
    settleSeconds: 3,
    volatile: [{path: "data/*.yaml", key: ["updated-at"], reason: "The application writes the time of its last save."}],
    churn: {changes: 5, windowMinutes: 60, quietMinutes: 30},
    loss: {files: 5, percent: 50},
    freshnessHours: 24,
    noncompliance: {action: "escalate", afterMinutes: 60},
    representation: "patch",
    credentials: "protect",
    assets: false,
    discovery: {
        rules: [
            {pattern: "**/*.{yaml,json}", content: true},
            {pattern: "logs/**", exclude: true},
            {pattern: "plugins/**", content: true},
        ],
    },
};

function policy(
    name: string,
    kind: "loop" | "detection",
    where: Pick<Schema<"Policy">, "scopeId" | "environmentId" | "path">,
    settings: Partial<Schema<"PolicySettings">>,
    version = 1,
): Schema<"Policy"> {
    return {
        id: uuid(`policy/${name}`),
        kind,
        ...where,
        version,
        settings: {mandatory: false, approvals: 0, separateAuthors: false, separatePublisher: false, ...settings},
        author: mira,
        createdAt: ago(60 * 24 * 20),
        updatedAt: ago(60 * 24 * 2),
    };
}

export const loopPolicy = policy("loop", "loop", {scopeId: place("root")}, {loop: COMPLETE}, 3);

const directPolicy = policy("loop/north", "loop", {scopeId: place("northreach"), environmentId: production}, {
    loop: {
        ...COMPLETE,
        mode: "direct",
        apply: "live",
        credentials: "adopt",
        discovery: {rules: [{pattern: "plugins/**/cache/**", exclude: true}]},
    },
});

export const detectionPolicy = policy("detection", "detection", {scopeId: place("games")}, {
    detection: {
        intake: "protect",
        rules: [
            {
                pattern: "plugins/bridge/*.yaml",
                key: ["notify", "webhook"],
                treatment: "secret",
                variable: "bridge.webhook",
                reason: "Whoever knows this address can post messages.",
            },
            {
                pattern: "config/server.yaml",
                key: ["server", "access-key-name"],
                treatment: "ordinary",
                reason: "This is the name of a key and not the key.",
            },
        ],
    },
});

export const loopPolicies: readonly Schema<"Policy">[] = [loopPolicy, directPolicy, detectionPolicy];

export function effectiveLoop(address: URL): Schema<"EffectivePolicy"> {
    const kind = address.searchParams.get("kind");

    if (kind === "loop") {
        return {
            sources: [
                {policy: directPolicy, applies: true, reason: "most_specific"},
                {policy: loopPolicy, applies: false, reason: "replaced"},
            ],
            loop: {
                ...directPolicy.settings.loop,
                discovery: {
                    rules: [
                        ...loopPolicy.settings.loop?.discovery?.rules ?? [],
                        ...directPolicy.settings.loop?.discovery?.rules ?? [],
                    ],
                },
            },
        };
    }

    return kind === "detection"
        ? {
            sources: [{policy: detectionPolicy, applies: true, reason: "added"}],
            detection: detectionPolicy.settings.detection!,
        }
        : {sources: []};
}

type FoundFile = Schema<"DiscoveredFile">;

function found(app: string, index: number, path: string, update: Partial<FoundFile> = {}): FoundFile {
    const instance = instances.find(item => item.name === `${app}-production-${index}`)!;

    return {
        id: uuid(`discovery/${app}/${index}/${path}`),
        applicationId: instance.applicationId,
        environmentId: production,
        instanceId: instance.id,
        instanceName: instance.name,
        path,
        size: 2_418,
        digest: digest("c"),
        modifiedAt: ago(60 * 24 * 3),
        firstAt: ago(60 * 24 * 2),
        latestAt: ago(90),
        state: "candidate",
        content: true,
        expiresAt: ago(-60 * 24 * 5),
        instances: 1,
        ...update,
    };
}

export const bridgeFile = found("northreach", 1, "plugins/bridge/config.yaml", {instances: 3});

export const binaryFile = found("lobby", 1, "plugins/portals.jar", {
    size: 6_204_118,
    content: false,
    withheld: "binary",
});

export const plainFile = found("arena", 1, "plugins/kits/starter.yaml", {instances: 4, size: 884});

export const keyFile = found("northreach", 1, "plugins/bridge/id_ed25519", {
    size: 411,
    content: false,
    withheld: "credentials",
});

export const heldFile = found("arena", 1, "plugins/kits/seasonal.yaml", {
    adoption: {
        state: "held",
        code: "content_differs",
        message: "Instances hold different content for this path. Somebody has to choose one.",
    },
});

export const foundFiles: readonly FoundFile[] = [
    bridgeFile,
    plainFile,
    keyFile,
    binaryFile,
    found("lobby", 1, "plugins/arena-tools.jar", {
        size: 2_818_046,
        content: false,
        withheld: "binary",
        upload: {state: "wanted"},
    }),
    found("arena", 1, "plugins/kits/rookie.yaml", {
        adoption: {
            state: "waiting",
            code: "settling",
            message: "The file changed just before the search. Loop waits until it stays the same.",
        },
    }),
    heldFile,
    found("arena", 2, "plugins/kits/legacy.yaml", {
        adoption: {state: "rejected", code: "proposal_rejected", message: "The proposal with this file was rejected."},
    }),
    found("lobby", 1, "worlds/lobby", {size: 812_400_128, content: false, withheld: "world"}),
    found("southmere", 1, "plugins/claims/claims.db", {size: 4_194_304, content: false, withheld: "database"}),
    found("website", 1, "nginx/redirects.conf", {content: false}),
    found("website", 2, "nginx/old.conf", {state: "dismissed"}),
    found("arena", 2, "plugins/kits/veteran.yaml", {
        state: "imported",
        draftId: uuid("draft"),
        adoption: {state: "proposed"},
    }),
];

export const bridgeContent: Schema<"DiscoveredContent"> = {
    content: "database:\n  host: db-02.internal\n  port: 5432\n"
        + "  user: bridge\n  password: ${bridge.database.password}\n"
        + "notify:\n  webhook: ${bridge.notify.webhook}\n",
    digest: digest("c"),
    expiresAt: ago(-60 * 24 * 5),
    findings: [
        {kind: "name", confidence: "likely", key: ["database", "password"], reference: "bridge.database.password"},
        {kind: "address", confidence: "certain", key: ["notify", "webhook"], reference: "bridge.notify.webhook"},
    ],
};

export const plainContent: Schema<"DiscoveredContent"> = {
    content: "starter:\n  cooldown-minutes: 1440\n  items:\n    - bread\n    - stone_sword\n",
    digest: digest("c"),
    expiresAt: ago(-60 * 24 * 5),
    findings: [],
};

function searched(name: string, update: Partial<Schema<"DiscoveryInventory">>): Schema<"DiscoveryInventory"> {
    const instance = instances.find(item => item.name === name)!;

    return {
        instanceId: instance.id,
        instanceName: name,
        applicationId: instance.applicationId,
        environmentId: instance.environmentId,
        at: ago(90),
        complete: true,
        files: 6,
        folders: [],
        ...update,
    };
}

export const inventories: readonly Schema<"DiscoveryInventory">[] = [
    searched("arena-production-2", {
        complete: false,
        limit: "files",
        files: 5_000,
        folders: [
            {path: "cache/tiles", files: 4_310, bytes: 184_549_376},
            {path: "plugins/kits", files: 402, bytes: 1_204_224},
            {path: "", files: 12, bytes: 48_128},
        ],
    }),
    searched("northreach-production-1", {
        files: 42,
        folders: [{path: "plugins/bridge", files: 30, bytes: 220_160}],
    }),
    searched("lobby-production-1", {requestedAt: ago(1), files: 9}),
    {
        ...searched("status-api-production-1", {complete: false, files: 0, requestedAt: ago(14)}),
        at: undefined,
    },
];

function chooseChanges(address: URL): unknown {
    const states = address.searchParams.getAll("state");
    const instance = address.searchParams.get("instanceId");
    const path = address.searchParams.get("path");

    return {
        items: liveChanges.filter(item => (states.length === 0 || states.includes(item.state))
            && (instance === null || item.instanceId === instance)
            && (path === null || item.path.includes(path))
            && inScope(item, address)),
    };
}

function inScope(item: {readonly applicationId: string}, address: URL): boolean {
    const scope = address.searchParams.get("scopeId");

    return scope === null || item.applicationId === scope;
}

/** A workspace with a Loop policy, whose instances changed in every way the dashboard tells apart. */
export const LOOPED: Overrides = {
    policies: {items: loopPolicies},
    "effective-policy": effectiveLoop,
    targets: (address: URL) => ({
        items: liveTargets.filter(item => (address.searchParams.get("applicationId") ?? item.applicationId)
            === item.applicationId && (address.searchParams.get("environmentId") ?? item.environmentId)
            === item.environmentId),
    }),
    "loop/changes": chooseChanges,
    ...Object.fromEntries(liveChanges.map(item => [`loop/changes/${item.id}`, item])),
    [`loop/changes/${guarded.id}/credentials`]: guardedCredentials,
    [`loop/changes/${secretive.id}/credentials`]: secretiveCredentials,
    "loop/credentials/decisions": credentialAnswer,
    "loop/targets": (address: URL) => ({
        items: loopTargets.filter(item => inScope(item, address)
            && (address.searchParams.get("suspended") !== "true" || item.suspension !== undefined)),
    }),
    "loop/events": {items: liveEvents},
    "discovery/files": (address: URL) => ({
        items: foundFiles.filter(item => inScope(item, address)
            && (address.searchParams.getAll("state").length === 0
                || address.searchParams.getAll("state").includes(item.state))),
    }),
    "discovery/inventories": {items: inventories},
    [`discovery/files/${bridgeFile.id}/content`]: bridgeContent,
    [`discovery/files/${plainFile.id}/content`]: plainContent,
    [`discovery/files/${heldFile.id}/content`]: plainContent,
};

const FAILURE = refuse(500, "internal", "The server could not answer.");

export const BROKEN: Overrides = {
    ...LOOPED,
    "loop/changes": FAILURE,
    "loop/targets": FAILURE,
    "discovery/files": FAILURE,
    "discovery/inventories": FAILURE,
};
