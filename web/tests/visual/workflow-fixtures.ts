import type {Schema} from "../../src/api/client";
import {ago, uuid} from "./fixtures";

const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: "Mira Okafor"};

const nightlyId: string = uuid("workflow/nightly");
const failedId: string = uuid("workflow/patches");

function gameInstance(index: number): string {
    return uuid(`instance/north/production/${index}`);
}

export const workflows: Schema<"Workflow">[] = [
    {
        id: nightlyId,
        scopeId: uuid("games"),
        name: "Nightly restart and backup",
        description: "Saves every game server, restarts it, and takes a backup while nobody is playing.",
        enabled: true,
        batchSize: 25,
        failureLimit: 3,
        steps: [
            {kind: "command", command: "save-all flush", timeoutSeconds: 60},
            {kind: "power", action: "restart", timeoutSeconds: 300, retries: 1},
            {kind: "backup", label: "nightly", timeoutSeconds: 1800, retries: 1},
            {kind: "wait", seconds: 5, timeoutSeconds: 10},
        ],
        targets: [
            {kind: "scope", id: uuid("games"), name: "games"},
            {kind: "instance", id: gameInstance(0), name: "northreach-production-1"},
        ],
        author: mira,
        createdAt: ago(60 * 24 * 14),
        updatedAt: ago(60 * 24 * 2),
    },
    {
        id: failedId,
        scopeId: uuid("bots"),
        name: "Patch day rollout",
        description: "Deploys the moderation release, then stops for a person to check the logs.",
        enabled: false,
        batchSize: 10,
        failureLimit: 1,
        steps: [
            {kind: "deploy", releaseId: uuid("release/moderation/production/47"), timeoutSeconds: 900},
            {kind: "command", command: "status", timeoutSeconds: 30},
        ],
        targets: [{kind: "scope", id: uuid("bots"), name: "bots"}],
        author: mira,
        createdAt: ago(60 * 24 * 30),
        updatedAt: ago(60 * 24 * 9),
    },
];

export const schedules: readonly Schema<"WorkflowSchedule">[] = [
    {
        id: uuid("schedule/nightly"),
        workflowId: nightlyId,
        cron: "0 3 * * *",
        timeZone: "Australia/Brisbane",
        enabled: true,
        missedRun: "skip",
        overlap: "skip",
        nextRunAt: "2026-11-30T17:00:00Z",
        lastRunAt: ago(60 * 12),
        lastRunId: uuid("run/nightly/succeeded"),
        author: mira,
        createdAt: ago(60 * 24 * 14),
        updatedAt: ago(60 * 24 * 14),
    },
    {
        id: uuid("schedule/weekly"),
        workflowId: nightlyId,
        cron: "0 4 * * 0",
        timeZone: "Europe/Berlin",
        enabled: false,
        missedRun: "run_once",
        overlap: "cancel",
        nextRunAt: "2026-12-06T03:00:00Z",
        author: mira,
        createdAt: ago(60 * 24 * 9),
        updatedAt: ago(60 * 24 * 9),
    },
];

export const nextRuns: Schema<"WorkflowNextRuns"> = {
    items: [
        "2026-11-30T17:00:00Z",
        "2026-12-01T17:00:00Z",
        "2026-12-02T17:00:00Z",
        "2026-12-03T17:00:00Z",
        "2026-12-04T17:00:00Z",
    ],
};

const target = (index: number, extra?: Partial<Schema<"WorkflowRunTarget">>): Schema<"WorkflowRunTarget"> => ({
    instanceId: gameInstance(index),
    applicationId: uuid("northreach"),
    environmentId: uuid("production"),
    name: `northreach-production-${index + 1}`,
    origins: index === 0
        ? [
            {kind: "scope", id: uuid("games"), name: "games"},
            {kind: "instance", id: gameInstance(0), name: "northreach-production-1"},
        ]
        : [{kind: "scope", id: uuid("games"), name: "games"}],
    ...extra,
});

export const runs: Schema<"WorkflowRun">[] = [
    {
        id: uuid("run/nightly/running"),
        workflowId: nightlyId,
        trigger: "schedule",
        state: "running",
        cancelling: false,
        scheduleId: uuid("schedule/nightly"),
        scheduledFor: ago(3),
        author: mira,
        total: 3,
        batchSize: 25,
        failureLimit: 3,
        createdAt: ago(3),
        startedAt: ago(2),
    },
    {
        id: uuid("run/nightly/succeeded"),
        workflowId: nightlyId,
        trigger: "manual",
        state: "succeeded",
        cancelling: false,
        author: mira,
        total: 3,
        batchSize: 25,
        failureLimit: 3,
        createdAt: ago(60 * 12),
        startedAt: ago(60 * 12),
        finishedAt: ago(60 * 12 - 2),
    },
    {
        id: uuid("run/patches/failed"),
        workflowId: failedId,
        trigger: "schedule",
        state: "failed",
        cancelling: false,
        code: "failure_limit",
        message: "The failure limit of 1 was reached.",
        scheduleId: uuid("schedule/nightly"),
        author: mira,
        total: 4,
        batchSize: 10,
        failureLimit: 1,
        createdAt: ago(60 * 26),
        startedAt: ago(60 * 26),
        finishedAt: ago(60 * 26 - 1),
    },
];

export const run: Schema<"WorkflowRun"> = {
    ...runs[0]!,
    steps: [
        {position: 0, kind: "command", state: "succeeded", attempt: 1, startedAt: ago(2), finishedAt: ago(2)},
        {
            position: 1, kind: "power", state: "running", attempt: 1, startedAt: ago(2),
        },
        {position: 2, kind: "backup", state: "pending", attempt: 0},
        {position: 3, kind: "wait", state: "pending", attempt: 0},
    ],
    targets: [target(0), target(1), target(2)],
    results: [
        {
            position: 0, instanceId: gameInstance(0), state: "succeeded", attempt: 1,
            startedAt: ago(2), finishedAt: ago(1),
        },
        {
            position: 0, instanceId: gameInstance(1), state: "succeeded", attempt: 1,
            operationId: uuid("operation/1"), startedAt: ago(2), finishedAt: ago(1),
        },
        {
            position: 0, instanceId: gameInstance(2), state: "succeeded", attempt: 1,
            startedAt: ago(2), finishedAt: ago(1),
        },
        {
            position: 1, instanceId: gameInstance(0), state: "succeeded", attempt: 2,
            operationId: uuid("operation/1"), startedAt: ago(1), finishedAt: ago(1),
        },
        {position: 1, instanceId: gameInstance(1), state: "running", attempt: 1, startedAt: ago(1)},
        {position: 1, instanceId: gameInstance(2), state: "pending", attempt: 0},
        {position: 2, instanceId: gameInstance(0), state: "pending", attempt: 0},
        {position: 2, instanceId: gameInstance(1), state: "pending", attempt: 0},
        {position: 2, instanceId: gameInstance(2), state: "pending", attempt: 0},
        {position: 3, instanceId: gameInstance(0), state: "pending", attempt: 0},
        {position: 3, instanceId: gameInstance(1), state: "pending", attempt: 0},
        {position: 3, instanceId: gameInstance(2), state: "pending", attempt: 0},
    ],
};

export const failedRun: Schema<"WorkflowRun"> = {
    ...runs[2]!,
    steps: [
        {
            position: 0, kind: "deploy", state: "failed", attempt: 1, code: "step_failed",
            message: "2 instances did not succeed.", startedAt: ago(60 * 26), finishedAt: ago(60 * 26 - 1),
        },
        {
            position: 1, kind: "command", state: "skipped", attempt: 0, code: "previous_step_failed",
            message: "An earlier step failed.",
        },
    ],
    targets: [
        {
            instanceId: gameInstance(0), applicationId: uuid("northreach"), environmentId: uuid("production"),
            name: "northreach-production-1", origins: [{kind: "scope", id: uuid("games"), name: "games"}],
        },
        {
            instanceId: gameInstance(1), applicationId: uuid("northreach"), environmentId: uuid("production"),
            name: "northreach-production-2", origins: [{kind: "scope", id: uuid("games"), name: "games"}],
        },
        {
            instanceId: gameInstance(2), applicationId: uuid("northreach"), environmentId: uuid("production"),
            name: "northreach-production-3", origins: [{kind: "scope", id: uuid("games"), name: "games"}],
        },
        {
            instanceId: uuid("instance/arena/production/1"), applicationId: uuid("arena"),
            environmentId: uuid("production"), name: "arena-production-1",
            origins: [{kind: "scope", id: uuid("games"), name: "games"}],
        },
    ],
    results: [
        {
            position: 0, instanceId: gameInstance(0), state: "succeeded", attempt: 1,
            deploymentId: uuid("deployment/north"), startedAt: ago(60 * 26), finishedAt: ago(60 * 26 - 1),
        },
        {
            position: 0, instanceId: gameInstance(1), state: "failed", attempt: 1, code: "approval_required",
            message: "The deployment needs approval before it can run.",
            startedAt: ago(60 * 26), finishedAt: ago(60 * 26 - 1),
        },
        {
            position: 0, instanceId: gameInstance(2), state: "refused", attempt: 1, code: "forbidden",
            message: "You need the deployment.create permission here.",
            startedAt: ago(60 * 26), finishedAt: ago(60 * 26 - 1),
        },
        {
            position: 0, instanceId: uuid("instance/arena/production/1"), state: "skipped", attempt: 0,
            code: "failure_limit", message: "The failure limit of 1 was reached.",
            startedAt: ago(60 * 26), finishedAt: ago(60 * 26 - 1),
        },
        ...[gameInstance(0), gameInstance(1), gameInstance(2), uuid("instance/arena/production/1")].map(
            (instanceId): Schema<"WorkflowInstanceResult"> => ({
                position: 1, instanceId, state: "skipped", attempt: 0, code: "previous_step_failed",
                message: "An earlier step failed.",
            }),
        ),
    ],
};
