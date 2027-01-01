import {describe, expect, it} from "vitest";

import type {Schema} from "../../src/api/client";
import {
    approvalDetail,
    approvalTitle,
    requestSummary,
    stateLabel,
} from "../../src/features/extensions/activations/activation-text";
import {
    buildPlacements,
    frameContext,
    managementPath,
} from "../../src/features/extensions/placement/placement-queries";

const DIGEST = "a".repeat(64);

function manifestWith(points: readonly Schema<"ExtensionExtensionPoint">[]): Schema<"ExtensionManifest"> {
    return {
        api: "v0alpha1",
        id: "acme/status",
        name: "Status",
        version: "1.0.0",
        kind: "plugin",
        runtime: ">=0.1.0 <0.2.0",
        publisher: {name: "Acme"},
        description: "Shows status.",
        dashboard: {extensionPoints: [...points]},
        requests: {permissions: ["instance.read"], outboundHosts: ["status.example.com"], events: ["deployment.*"]},
    };
}

function activation(change: Partial<Schema<"ExtensionActivation">>): Schema<"ExtensionActivation"> {
    return {
        id: "activation-1",
        scopeId: "scope-1",
        packageId: "acme/status",
        version: "1.0.0",
        versionId: "version-1",
        digest: DIGEST,
        state: "active",
        settings: {},
        revision: 1,
        failureCount: 0,
        manifest: manifestWith([]),
        approvedPermissions: ["instance.read"],
        pendingApprovals: 0,
        createdAt: "2026-11-30T00:00:00Z",
        updatedAt: "2026-11-30T00:00:00Z",
        ...change,
    };
}

describe("plugin placements", () => {
    it("places only active activations with a frame for the requested point type", () => {
        const points: readonly Schema<"ExtensionExtensionPoint">[] = [
            {id: "widget", type: "workspace.overview.widget", title: "Widget", entry: "dashboard/widget.html"},
            {id: "page", type: "workspace.page", title: "Page", entry: "dashboard/page.html", navigation: "Status"},
        ];

        const active = activation({manifest: manifestWith(points)});

        const degraded = activation({
            id: "activation-2", state: "degraded", manifest: manifestWith(points),
        });

        const pending = activation({
            id: "activation-3", state: "pending_approval", manifest: manifestWith(points),
        });

        const invalidDigest = activation({id: "activation-4", digest: "not-a-digest", manifest: manifestWith(points)});

        const widgets = buildPlacements(
            [active, degraded, pending, invalidDigest],
            "workspace.overview.widget",
        );

        expect(widgets).toHaveLength(1);
        expect(widgets[0]?.activation.id).toBe("activation-1");
        expect(widgets[0]?.src).toBe(`/extensions/${DIGEST}/dashboard/widget.html`);
        expect(buildPlacements([active], "instance.page.panel")).toEqual([]);
    });

    it("refuses entries that could escape the package path", () => {
        const bad: readonly Schema<"ExtensionExtensionPoint">[] = [
            {id: "up", type: "workspace.page", title: "Up", entry: "../secret.html"},
            {id: "absolute", type: "workspace.page", title: "Absolute", entry: "/etc/passwd"},
            {id: "empty", type: "workspace.page", title: "Empty", entry: ""},
        ];

        const placements = buildPlacements(
            [activation({manifest: manifestWith(bad)})],
            "workspace.page",
        );

        expect(placements).toEqual([]);
    });

    it("builds an extension context from approved permissions without any session or token", () => {
        const point: Schema<"ExtensionExtensionPoint"> = {
            id: "widget",
            type: "workspace.overview.widget",
            title: "Widget",
            entry: "dashboard/widget.html",
        };

        const manifest = manifestWith([point]);

        const placement = buildPlacements([activation({
            manifest: {
                ...manifest,
                requests: {permissions: ["instance.read", "instance.control"]},
            },
            approvedPermissions: ["instance.read"],
        })], "workspace.overview.widget")[0]!;

        const context = frameContext("workspace-1", placement, {
            scope: {kind: "application", id: "app-1", name: "Website"},
            instance: {id: "instance-1", name: "Production"},
        });

        expect(context).toEqual({
            workspaceId: "workspace-1",
            scope: {kind: "application", id: "app-1", name: "Website"},
            instance: {id: "instance-1", name: "Production"},
            activationId: "activation-1",
            packageId: "acme/status",
            version: "1.0.0",
            permissions: ["instance.read"],
            locale: "en-AU",
        });

        expect(JSON.stringify(context)).not.toContain("session");
        expect(JSON.stringify(context)).not.toContain("token");
        expect(managementPath("tidewater", "activation-1")).toBe("/tidewater/extensions/activation-1");
    });
});

describe("plugin explanation text", () => {
    it("describes each approval kind in plain language", () => {
        const base = {
            id: "approval-1",
            activationId: "activation-1",
            state: "pending" as const,
            requestedVersion: "1.0.0",
            requestedVersionId: "version-1",
            requestedAt: "2026-11-30T00:00:00Z",
        };

        expect(approvalTitle({...base, kind: "permission", value: "instance.read"})).toBe("Read instances");
        expect(approvalDetail({...base, kind: "permission", value: "instance.read"})).toContain("See instances");

        expect(approvalTitle({...base, kind: "outbound_host", value: "status.example.com"}))
            .toBe("Connect to status.example.com");

        expect(approvalTitle({...base, kind: "event", value: "deployment.*"})).toContain("deployment.*");

        expect(approvalTitle({
            ...base,
            kind: "schedule",
            value: JSON.stringify({name: "refresh", cron: "*/5 * * * *", timeZone: "UTC"}),
        })).toBe("Run the refresh schedule");

        expect(approvalDetail({
            ...base,
            kind: "schedule",
            value: JSON.stringify({name: "refresh", cron: "*/5 * * * *", timeZone: "UTC"}),
        })).toContain("*/5 * * * * in UTC");

        expect(approvalTitle({...base, kind: "schedule", value: "not json"})).toBe("Run a schedule");
        expect(approvalTitle({...base, kind: "storage", value: "1048576"})).toBe("Store up to 1.0 MiB");
    });

    it("labels states and summarises requests", () => {
        expect(stateLabel("pending_approval")).toBe("Waiting for approval");
        expect(stateLabel("update_pending")).toBe("Update waiting for approval");
        expect(stateLabel("disabled")).toBe("Inactive");

        const summary = requestSummary(manifestWith([]));

        expect(summary).toContain("1 permission");
        expect(summary).toContain("1 outbound host");
        expect(summary).toContain("1 event subscription");
    });
});
