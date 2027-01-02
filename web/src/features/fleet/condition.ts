import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

export interface Condition {
    readonly tone: StatusTone;
    readonly label: string;
}

const SEVERITY: Readonly<Record<StatusTone, number>> = {
    settled: 0,
    idle: 0,
    waiting: 1,
    moving: 1,
    unknown: 2,
    warning: 3,
    failed: 4,
};

/** Whether a tone means a person may have to act. Work in progress does not. */
export function needsAttention(tone: StatusTone): boolean {
    return SEVERITY[tone] >= 2;
}

/** How urgent a tone is, for lists that put the most urgent first. */
export function rankTone(tone: StatusTone): number {
    return SEVERITY[tone];
}

export function pickWorst(left: StatusTone | undefined, right: StatusTone): StatusTone {
    return left === undefined || SEVERITY[right] > SEVERITY[left] ? right : left;
}

function assessProcess({desired, observed, operationId, deviation, unenforced}: Schema<"Instance">): Condition {
    const busy: boolean = operationId !== undefined;

    if (desired.running && observed.state === "stopped") {
        return {tone: busy ? "moving" : "warning", label: busy ? "Starting" : "Stopped, should be running"};
    }

    if (!desired.running && observed.state === "running") {
        return {tone: busy ? "moving" : "warning", label: busy ? "Stopping" : "Running, should be stopped"};
    }

    if (desired.releaseId !== undefined && desired.releaseId !== observed.releaseId) {
        if (busy) {
            return {tone: "moving", label: "Changing release"};
        }

        return {
            tone: "warning",
            label: deviation === undefined ? "On another release" : "Changed while disconnected",
        };
    }

    if (observed.drifted.length > 0) {
        return {tone: "warning", label: "Files edited on the machine"};
    }

    if (unenforced !== undefined && observed.state !== "stopped") {
        return {tone: "warning", label: "Policy cannot be enforced"};
    }

    if (observed.state === "managed") {
        return {tone: "settled", label: "Files maintained"};
    }

    if (observed.state === "stopped") {
        return {tone: "idle", label: "Stopped"};
    }

    return observed.ready
        ? {tone: "settled", label: "Ready"}
        : {tone: busy ? "moving" : "warning", label: busy ? "Waiting for readiness" : "Running, not ready"};
}

/** Compares desired with observed state and names the most important difference. */
export function assessInstance(instance: Schema<"Instance">): Condition {
    if (instance.desired.removed) {
        return {tone: "moving", label: "Removing"};
    }

    if ((instance.holds?.length ?? 0) > 0) {
        return {tone: "warning", label: "On hold"};
    }

    switch (instance.observed.state) {
        case "pending":
            return {tone: "warning", label: "Waiting for a machine"};
        case "unknown":
            return {tone: "unknown", label: "No recent report"};
        case "failed":
            return {tone: "failed", label: "Failed"};
        case "damaged":
            return {tone: "failed", label: "Damaged"};
        case "starting":
            return {tone: "moving", label: "Starting"};
        case "running":
        case "stopped":
        case "managed":
            return assessProcess(instance);
    }
}

export type HealthFilter = "any" | "attention" | "running" | "stopped";

/** Whether an instance belongs to one of the states that the list of instances filters by. */
export function matchHealth(instance: Schema<"Instance">, filter: HealthFilter): boolean {
    switch (filter) {
        case "any":
            return true;
        case "attention":
            return needsAttention(assessInstance(instance).tone);
        case "running":
            return instance.observed.state === "running";
        case "stopped":
            return instance.observed.state === "stopped";
    }
}

interface Rollout {
    readonly kind?: Schema<"DeploymentKind">;
    readonly state: Schema<"DeploymentState">;
    readonly cancelling: boolean;
}

export function assessDeployment({kind, state, cancelling}: Rollout): Condition {
    const restart: boolean = kind === "restart";

    if (cancelling && (state === "pending" || state === "running")) {
        return {tone: "moving", label: "Cancelling"};
    }

    switch (state) {
        case "awaiting_approval":
            return {tone: "waiting", label: "Awaiting approval"};
        case "pending":
            return {tone: "waiting", label: "Queued"};
        case "running":
            return {tone: "moving", label: restart ? "Restarting" : "Rolling out"};
        case "succeeded":
            return {tone: "settled", label: restart ? "Restarted" : "Deployed"};
        case "failed":
            return {tone: "failed", label: "Failed"};
        case "cancelled":
            return {tone: "idle", label: "Cancelled"};
    }
}

export function assessOperation({state, cancelling, rolledBack}: Schema<"Operation">): Condition {
    if (cancelling && (state === "queued" || state === "leased")) {
        return {tone: "moving", label: "Cancelling"};
    }

    switch (state) {
        case "queued":
            return {tone: "waiting", label: "Queued"};
        case "leased":
            return {tone: "moving", label: "In progress"};
        case "succeeded":
            return {tone: "settled", label: "Done"};
        case "failed":
            return {tone: "failed", label: rolledBack ? "Failed, rolled back" : "Failed"};
        case "cancelled":
            return {tone: "idle", label: "Cancelled"};
    }
}

export function assessAgent({state, cordoned, providers}: Schema<"Agent">): Condition {
    switch (state) {
        case "offline":
            return {tone: "unknown", label: "Not reporting"};
        case "incompatible":
            return {tone: "failed", label: "Unsupported version"};
        case "revoked":
            return {tone: "idle", label: "Revoked"};
        case "online":
            break;
    }

    if (providers.some(provider => !provider.available)) {
        return {tone: "warning", label: "Provider unavailable"};
    }

    return cordoned ? {tone: "idle", label: "No new instances"} : {tone: "settled", label: "Online"};
}
