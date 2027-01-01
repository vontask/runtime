import type {Schema} from "../../src/api/client";

import {ago, uuid} from "./fixtures";

const notesUrl = "https://github.com/vontask/runtime/releases/tag/v0.5.0";

const release: Schema<"UpdateRelease"> = {
    version: "0.5.0",
    channel: "stable",
    state: "applicable",
    publishedAt: ago(60 * 24 * 2),
    notesUrl,
};

const counts: Schema<"UpdateResultCounts"> = {
    total: 3,
    pending: 1,
    running: 1,
    succeeded: 1,
    restored: 0,
    failed: 0,
    skipped: 0,
    cancelled: 0,
};

export const activeRun: Schema<"UpdateRun"> = {
    id: uuid("update/active"),
    state: "running",
    stage: "agents",
    selection: "all",
    fromVersion: "0.4.0",
    toVersion: "0.5.0",
    automatic: false,
    snapshot: "automatic",
    batchSize: 1,
    failureLimit: 1,
    server: {component: "server", state: "succeeded", toVersion: "0.5.0", stage: "committed"},
    agents: counts,
    author: {kind: "user", id: uuid("mira"), name: "Mira Okafor"},
    createdAt: ago(8),
};

const remedy: Schema<"UpdateRemedy"> = {
    automatic: false,
    message: "The migration failed and the backup was external, so the server stays stopped.",
    instructions: [
        {text: "Restore the backup that you took before the update."},
        {text: "Start the previous version.", command: "docker compose up --detach server"},
    ],
};

export const failedUpdate: Schema<"UpdateRun"> = {
    ...activeRun,
    id: uuid("update/failed"),
    state: "failed",
    stage: "ended",
    snapshot: "external",
    server: {component: "server", state: "failed", toVersion: "0.5.0", remedy},
    agents: {...counts, pending: 0, running: 0, succeeded: 0, cancelled: 3},
    message: "The control plane could not be updated.",
};

export const stoppedUpdate: Schema<"UpdateRun"> = {
    ...activeRun,
    id: uuid("update/stopped"),
    state: "stopped",
    agents: {...counts, pending: 1, running: 0, succeeded: 1, restored: 1},
    message: "The failure limit of 1 was reached.",
};

const results: readonly Schema<"UpdateResult">[] = [
    {
        component: "agent",
        agentId: uuid("syd-02"),
        name: "syd-02",
        state: "restored",
        toVersion: "0.5.0",
        message: "The new agent did not report within the time limit.",
        remedy: {
            automatic: true,
            message: "The previous version runs again.",
            instructions: [],
        },
    },
    {component: "agent", agentId: uuid("syd-01"), name: "syd-01", state: "succeeded", toVersion: "0.5.0"},
    {component: "agent", agentId: uuid("fra-01"), name: "fra-01", state: "pending", toVersion: "0.5.0"},
];

const steps: readonly Schema<"UpdateStep">[] = [
    {id: "1", component: "server", stage: "verifying", outcome: "succeeded", message: "Verified.", at: ago(8)},
    {id: "2", component: "server", stage: "snapshot", outcome: "succeeded", message: "Copied 1.2 GB.", at: ago(7)},
    {id: "3", component: "server", stage: "checking", outcome: "succeeded", message: "Healthy.", at: ago(6)},
];

export const updateOverview: Schema<"UpdateOverview"> = {
    version: "0.4.0",
    development: false,
    installedChannel: "stable",
    channel: "stable",
    updater: {state: "ready", kind: "docker", version: "0.4.0"},
    available: release,
    agents: {
        total: 3,
        current: 2,
        behind: 1,
        ahead: 0,
        unknown: 0,
        incompatible: 0,
        offline: 1,
        unmanaged: 0,
        versions: [{version: "0.4.0", agents: 2}],
    },
    lastRun: failedUpdate,
    checkedAt: ago(30),
    notices: [],
};

const settings: Schema<"UpdateSettings"> = {
    revision: 3,
    channel: "stable",
    automatic: "patch",
    timeZone: "Australia/Sydney",
    windows: [{days: ["saturday", "sunday"], start: "03:00", durationMinutes: 120}],
    batchSize: 1,
    failureLimit: 1,
    settleSeconds: 60,
    snapshotDays: 7,
};

const agents: readonly Schema<"UpdateAgent">[] = [
    {
        agentId: uuid("syd-01"),
        name: "syd-01",
        workspaceId: uuid("workspace"),
        workspaceName: "Tidewater",
        state: "online",
        standing: "current",
        version: "0.4.0",
        updater: {state: "ready"},
    },
    {
        agentId: uuid("fra-01"),
        name: "fra-01",
        workspaceId: uuid("workspace"),
        workspaceName: "Tidewater",
        state: "offline",
        standing: "behind",
        version: "0.3.2",
        updater: {state: "missing"},
    },
];

export const updatePlan: Schema<"UpdatePlan"> = {
    digest: "a".repeat(64),
    fromVersion: "0.4.0",
    toVersion: "0.5.0",
    selection: "all",
    snapshot: "automatic",
    serverChanges: true,
    agents: 2,
    skippedAgents: 1,
    batches: 2,
    pendingMigrations: 3,
    databaseBytes: 1_200_000_000,
    blockers: [{code: "agents_incompatible", message: "Update or revoke the agents with an old protocol.", count: 1}],
    warnings: [{code: "agents_offline", message: "Offline agents are skipped.", count: 1}],
    assurances: [
        {stage: "migrating", automatic: true, message: "The database returns to its copy."},
        {stage: "committed", automatic: false, message: "A fault found later needs a newer release."},
    ],
};

export const UPDATE_ENDPOINTS: Readonly<Record<string, unknown>> = {
    updates: updateOverview,
    "updates/settings": settings,
    "updates/agents": {items: agents},
    "updates/runs": {items: [failedUpdate]},
    "updates/releases/0.5.0": {
        release,
        artifacts: [],
        protocolMinimum: 3,
        protocolMaximum: 4,
        minimumSource: "0.4.0",
        pendingMigrations: 3,
    } satisfies Schema<"UpdateReleaseDetail">,
    ...Object.fromEntries([activeRun, failedUpdate, stoppedUpdate].flatMap((run): [string, unknown][] => [
        [`updates/runs/${run.id}`, run],
        [`updates/runs/${run.id}/agents`, {items: run === failedUpdate ? [] : results}],
        [`updates/runs/${run.id}/steps`, {items: steps}],
    ])),
};
