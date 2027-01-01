import type {Schema} from "../../src/api/client";

import {uuid} from "./fixtures";

export const PLUGIN_DIGEST = "d".repeat(64);
export const ACTIVATION_ID = uuid("plugin-status");
export const APPROVAL_READ = uuid("approval-read");
export const APPROVAL_CONTROL = uuid("approval-control");

export const PLUGIN_MANIFEST: Schema<"ExtensionManifest"> = {
    api: "v0alpha1",
    id: "acme/server-status",
    name: "Server status",
    version: "1.2.0",
    kind: "plugin",
    runtime: ">=0.1.0 <0.2.0",
    publisher: {name: "Acme Pty Ltd", url: "https://example.com"},
    description: "Shows instance health on workspace and instance pages.",
    license: "MIT",
    backend: "backend/plugin.wasm",
    dashboard: {
        entry: "dashboard/index.html",
        extensionPoints: [
            {
                id: "overview",
                type: "workspace.overview.widget",
                title: "Server status",
                entry: "dashboard/overview.html",
                icon: "activity",
            },
            {
                id: "servers",
                type: "workspace.page",
                title: "Servers",
                entry: "dashboard/servers.html",
                navigation: "Servers",
            },
            {
                id: "group-status",
                type: "group.page.panel",
                title: "Group status",
                entry: "dashboard/group.html",
            },
            {
                id: "application-status",
                type: "application.page.panel",
                title: "Application status",
                entry: "dashboard/application.html",
            },
            {
                id: "instance-status",
                type: "instance.page.panel",
                title: "Instance status",
                entry: "dashboard/instance.html",
            },
        ],
    },
    requests: {
        permissions: ["instance.read", "instance.control"],
        outboundHosts: ["status.example.com"],
        events: ["deployment.*"],
        schedules: [{name: "refresh", cron: "*/5 * * * *", timeZone: "UTC"}],
        storage: {bytes: 1_048_576},
        memoryBytes: 134_217_728,
        deadlineSeconds: 30,
    },
    settings: {
        apiToken: {
            type: "string",
            label: "API token",
            description: "Token for the status API.",
            secret: true,
            required: true,
        },
        refreshSeconds: {
            type: "integer",
            label: "Refresh interval",
            description: "Seconds between refreshes.",
            default: 30,
            minimum: 5,
            maximum: 300,
        },
        notify: {
            type: "boolean",
            label: "Send alerts",
            description: "Tell the workspace when an instance stops.",
            default: true,
        },
        mode: {
            type: "string",
            label: "Report detail",
            description: "How much of each report to show.",
            enum: ["brief", "full"],
            default: "brief",
        },
    },
};

export type PluginActivation = Schema<"ExtensionActivation">;

export function activation(change: Partial<Schema<"ExtensionActivation">> = {}): PluginActivation {
    return {
        id: ACTIVATION_ID,
        scopeId: uuid("root"),
        packageId: "acme/server-status",
        version: "1.2.0",
        versionId: uuid("version-status-120"),
        digest: PLUGIN_DIGEST,
        state: "active",
        settings: {refreshSeconds: 30},
        revision: 3,
        failureCount: 0,
        manifest: PLUGIN_MANIFEST,
        approvedPermissions: ["instance.read", "instance.control"],
        pendingApprovals: 0,
        createdAt: "2026-11-28T02:00:00Z",
        updatedAt: "2026-11-29T02:00:00Z",
        ...change,
    };
}

export function activationPage(
    items: readonly Schema<"ExtensionActivation">[],
    extensionsEnabled = true,
): Schema<"ExtensionActivationPage"> {
    return {items: [...items], extensionsEnabled};
}

export function approval(change: Partial<Schema<"ExtensionApproval">> = {}): Schema<"ExtensionApproval"> {
    return {
        id: APPROVAL_READ,
        activationId: ACTIVATION_ID,
        kind: "permission",
        value: "instance.read",
        state: "pending",
        requestedVersion: "1.2.0",
        requestedVersionId: uuid("version-status-120"),
        requestedAt: "2026-11-28T02:00:00Z",
        ...change,
    };
}

export const ALL_APPROVALS: readonly Schema<"ExtensionApproval">[] = [
    approval(),
    approval({id: APPROVAL_CONTROL, value: "instance.control"}),
    approval({id: uuid("approval-host"), kind: "outbound_host", value: "status.example.com"}),
    approval({id: uuid("approval-event"), kind: "event", value: "deployment.*"}),
    approval({
        id: uuid("approval-schedule"),
        kind: "schedule",
        value: JSON.stringify({name: "refresh", cron: "*/5 * * * *", timeZone: "UTC"}),
    }),
    approval({id: uuid("approval-storage"), kind: "storage", value: "1048576"}),
];

export const APPROVED_REQUESTS: readonly Schema<"ExtensionApproval">[] = ALL_APPROVALS.map(item => ({
    ...item,
    state: "approved",
    decidedBy: {kind: "user", id: uuid("mira"), name: "Mira Okafor"},
    decidedAt: "2026-11-29T02:00:00Z",
}));

export const AVAILABLE_PLUGIN: Schema<"ExtensionAvailablePlugin"> = {
    packageId: "acme/server-status",
    versionId: uuid("version-status-120"),
    version: "1.2.0",
    name: "Server status",
    description: "Shows instance health on workspace and instance pages.",
    manifest: PLUGIN_MANIFEST,
    requests: {
        permissions: ["instance.read", "instance.control"],
        outboundHosts: ["status.example.com"],
        events: ["deployment.*"],
        schedules: [{name: "refresh", cron: "*/5 * * * *", timeZone: "UTC"}],
        storageBytes: 1_048_576,
        memoryBytes: 134_217_728,
        deadlineSeconds: 30,
    },
    compatible: true,
};

export const PLUGIN_SETTINGS: Schema<"ExtensionActivationSettings"> = {
    activationId: ACTIVATION_ID,
    revision: 3,
    values: {refreshSeconds: 30, notify: true, mode: "brief"},
    secretSet: {apiToken: true},
};

export const PLUGIN_LOGS: Schema<"ExtensionLogPage"> = {
    items: [
        {
            id: 3,
            invocationId: uuid("invocation-3"),
            at: "2026-11-29T02:04:00Z",
            level: "info",
            message: "Refreshed status for 12 instances.",
        },
        {
            id: 2,
            invocationId: uuid("invocation-2"),
            at: "2026-11-29T02:01:00Z",
            level: "warn",
            message: "Status API answered slowly; the report may be stale.",
        },
        {
            id: 1,
            at: "2026-11-29T02:00:00Z",
            level: "debug",
            message: "Schedule refresh started.",
        },
    ],
};

export const EXTENSION_STATE_ENABLED: Schema<"ExtensionState"> = {
    enabled: true,
    effectiveEnabled: true,
    environmentDisabled: false,
    signaturesRequired: false,
    revision: 1,
};

export const EXTENSION_STATE_DISABLED: Schema<"ExtensionState"> = {
    ...EXTENSION_STATE_ENABLED,
    enabled: false,
    effectiveEnabled: false,
    revision: 2,
};
