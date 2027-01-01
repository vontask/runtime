import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

import {formatBytes, permissionText} from "../extensions-text";

export const PLUGINS_EXPERIMENTAL_TEXT = "Plugins are experimental. The v0alpha1 extension interface carries no "
    + "compatibility guarantee, and a plugin may stop working after a Runtime update.";

export function stateLabel(state: Schema<"ExtensionActivationState">): string {
    switch (state) {
        case "active":
            return "Active";
        case "pending_approval":
            return "Waiting for approval";
        case "update_pending":
            return "Update waiting for approval";
        case "degraded":
            return "Degraded";
        case "disabled":
            return "Inactive";
    }
}

export function stateTone(state: Schema<"ExtensionActivationState">): StatusTone {
    switch (state) {
        case "active":
            return "settled";
        case "pending_approval":
        case "update_pending":
            return "waiting";
        case "degraded":
            return "warning";
        case "disabled":
            return "idle";
    }
}

export function stateDetail(activation: Schema<"ExtensionActivation">): string {
    switch (activation.state) {
        case "active":
            return "Running and serving its dashboard parts.";
        case "pending_approval":
            return `Nothing runs until ${countRequests(activation.pendingApprovals)} ${
                activation.pendingApprovals === 1 ? "is" : "are"
            } approved.`;
        case "update_pending":
            return `Version ${activation.version} keeps running until the update${
                activation.pendingVersion === undefined ? "" : ` to ${activation.pendingVersion}`
            } is approved.`;
        case "degraded":
            return activation.degradedReason ?? "Repeated failures stopped calls to this plugin.";
        case "disabled":
            return "Deactivated by a person. Its stored data and settings are kept.";
    }
}

export function countRequests(count: number): string {
    if (count === 1) {
        return "1 request";
    }

    return `${count} requests`;
}

export interface ApprovalDescription {
    readonly title: string;
    readonly detail: string;
}

interface ScheduleValue {
    readonly name?: unknown;
    readonly cron?: unknown;
    readonly timeZone?: unknown;
}

function parseSchedule(value: string): ScheduleValue | undefined {
    try {
        const parsed: unknown = JSON.parse(value);

        if (typeof parsed === "object" && parsed !== null) {
            return parsed;
        }
    } catch {
        // A value that is not JSON is shown as written.
    }

    return undefined;
}

export function approvalTitle(approval: Schema<"ExtensionApproval">): string {
    switch (approval.kind) {
        case "permission":
            return permissionText(approval.value).label;
        case "outbound_host":
            return `Connect to ${approval.value}`;
        case "event":
            return `Follow events matching ${approval.value}`;
        case "schedule": {
            const schedule: ScheduleValue | undefined = parseSchedule(approval.value);

            return typeof schedule?.name === "string" ? `Run the ${schedule.name} schedule` : "Run a schedule";
        }
        case "storage":
            return `Store up to ${formatBytes(Number(approval.value))}`;
    }
}

export function approvalDetail(approval: Schema<"ExtensionApproval">): string {
    switch (approval.kind) {
        case "permission":
            return permissionText(approval.value).description;
        case "outbound_host":
            return "Send requests to this host outside Runtime. Internal and reserved addresses stay refused.";
        case "event":
            return "Receive workspace events whose type matches this pattern, and act on them in the background.";
        case "schedule": {
            const schedule: ScheduleValue | undefined = parseSchedule(approval.value);

            if (typeof schedule?.cron === "string") {
                const zone: string = typeof schedule.timeZone === "string" ? ` in ${schedule.timeZone}` : "";

                return `Run automatically on the cron schedule ${schedule.cron}${zone}.`;
            }

            return "Run automatically on a schedule in the background.";
        }
        case "storage":
            return "Keep private data for this plugin in the workspace. It stays through updates and deactivation.";
    }
}

export function approvalKindLabel(kind: Schema<"ExtensionApprovalKind">): string {
    switch (kind) {
        case "permission":
            return "Permission";
        case "outbound_host":
            return "Outbound host";
        case "event":
            return "Event";
        case "schedule":
            return "Schedule";
        case "storage":
            return "Storage";
    }
}

export function approvalStateLabel(state: Schema<"ExtensionApprovalState">): string {
    switch (state) {
        case "pending":
            return "Waiting for a decision";
        case "approved":
            return "Approved";
        case "rejected":
            return "Rejected";
        case "withdrawn":
            return "Withdrawn";
    }
}

export function decisionLabel(decision: Schema<"ExtensionApprovalDecisionValue">): string {
    switch (decision) {
        case "approve":
            return "approved";
        case "reject":
            return "rejected";
        case "withdraw":
            return "withdrawn";
    }
}

export function requestSummary(manifest: Schema<"ExtensionManifest">): string {
    const requests: Schema<"ExtensionRequestsDeclaration"> | undefined = manifest.requests;

    if (requests === undefined) {
        return "Requests nothing";
    }

    const parts: string[] = [];
    const permissions: number = requests.permissions?.length ?? 0;
    const hosts: number = requests.outboundHosts?.length ?? 0;
    const events: number = requests.events?.length ?? 0;
    const schedules: number = requests.schedules?.length ?? 0;

    if (permissions > 0) {
        parts.push(plural(permissions, "permission"));
    }

    if (hosts > 0) {
        parts.push(plural(hosts, "outbound host"));
    }

    if (events > 0) {
        parts.push(plural(events, "event subscription"));
    }

    if (schedules > 0) {
        parts.push(plural(schedules, "schedule"));
    }

    parts.push(`storage up to ${formatBytes(requests.storage?.bytes ?? 1_048_576)}`);

    return parts.join(", ");
}

function plural(count: number, noun: string): string {
    return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

export function hasBackend(manifest: Schema<"ExtensionManifest">): boolean {
    return manifest.backend !== undefined && manifest.backend !== "";
}

export function dashboardSummary(manifest: Schema<"ExtensionManifest">): string {
    const points = manifest.dashboard?.extensionPoints ?? [];

    if (points.length === 0) {
        return "No dashboard parts";
    }

    return plural(points.length, "dashboard part");
}

export function pointTypeLabel(type: string): string {
    switch (type) {
        case "workspace.page":
            return "Workspace page";
        case "workspace.overview.widget":
            return "Workspace overview widget";
        case "group.page.panel":
            return "Group panel";
        case "application.page.panel":
            return "Application panel";
        case "instance.page.panel":
            return "Instance panel";
        default:
            return type;
    }
}
