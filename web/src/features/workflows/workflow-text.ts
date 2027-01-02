import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import type {StatusTone} from "@/ui/status";

type StepKind = Schema<"WorkflowStepKind">;
type WorkflowStep = Schema<"WorkflowStep">;
type PowerAction = Schema<"WorkflowPowerAction">;

export interface StateText {
    readonly label: string;
    readonly tone: StatusTone;
}

export const RUN_STATES: Readonly<Record<Schema<"WorkflowRunState">, StateText>> = {
    queued: {label: "Waiting to start", tone: "waiting"},
    running: {label: "Running", tone: "moving"},
    succeeded: {label: "Succeeded", tone: "settled"},
    failed: {label: "Failed", tone: "failed"},
    cancelled: {label: "Cancelled", tone: "idle"},
    skipped: {label: "Skipped", tone: "unknown"},
};

export const RESULT_STATES: Readonly<Record<Schema<"WorkflowResultState">, StateText>> = {
    pending: {label: "Waiting", tone: "waiting"},
    running: {label: "Running", tone: "moving"},
    succeeded: {label: "Succeeded", tone: "settled"},
    failed: {label: "Failed", tone: "failed"},
    refused: {label: "Not permitted", tone: "failed"},
    skipped: {label: "Skipped", tone: "idle"},
    cancelled: {label: "Cancelled", tone: "idle"},
};

export const TRIGGERS: Readonly<Record<Schema<"WorkflowTrigger">, string>> = {
    manual: "By hand",
    schedule: "Schedule",
    retry: "Retry",
};

export const POWER_ACTIONS: Readonly<Record<PowerAction, string>> = {
    start: "Start",
    stop: "Stop",
    restart: "Restart",
};

export const STEP_KINDS: Readonly<Record<StepKind, string>> = {
    power: "Start, stop, or restart",
    command: "Send a console command",
    backup: "Create a backup",
    deploy: "Deploy a release",
    wait: "Wait",
};

/** Seconds as people say them, such as "5 minutes" or "1 minute 30 seconds". */
export function formatSeconds(seconds: number): string {
    const hours: number = Math.floor(seconds / 3600);
    const minutes: number = Math.floor(seconds % 3600 / 60);
    const rest: number = seconds % 60;

    const parts: readonly string[] = [
        hours === 0 ? "" : countNoun(hours, "hour"),
        minutes === 0 ? "" : countNoun(minutes, "minute"),
        rest === 0 ? "" : countNoun(rest, "second"),
    ].filter(part => part !== "");

    return parts.length === 0 ? "0 seconds" : parts.join(" ");
}

export function describeStep(step: WorkflowStep): string {
    switch (step.kind) {
        case "power":
            return step.action === undefined ? "Change power" : POWER_ACTIONS[step.action];
        case "command":
            return `Send "${step.command ?? ""}"`;
        case "backup":
            return step.label === undefined || step.label === "" ? "Back up" : `Back up as "${step.label}"`;
        case "deploy":
            return "Deploy a release";
        case "wait":
            return `Wait ${formatSeconds(step.seconds ?? 0)}`;
    }
}

const ALL = new Intl.ListFormat("en-AU", {type: "unit"});

export function describeSteps(steps: readonly WorkflowStep[]): string {
    return ALL.format(steps.map(describeStep));
}

const DAYS: readonly string[] = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

/** Describes the common shapes of a cron expression. Undefined means that only the expression itself is exact. */
export function describeCron(cron: string): string | undefined {
    const [minute = "", hour = "", date = "", month = "", day = "", ...rest] = cron.trim().split(/\s+/);

    if (rest.length > 0 || month !== "*" || !/^\d{1,2}$/.test(minute) || Number(minute) > 59) {
        return undefined;
    }

    const padded: string = minute.padStart(2, "0");

    if (hour === "*" && date === "*" && day === "*") {
        return Number(minute) === 0 ? "Every hour, on the hour" : `Every hour, at ${padded} minutes past`;
    }

    if (!/^\d{1,2}$/.test(hour) || Number(hour) > 23) {
        return undefined;
    }

    const time: string = `${hour.padStart(2, "0")}:${padded}`;

    if (date === "*" && day === "*") {
        return `Every day at ${time}`;
    }

    if (date === "*" && /^[0-7]$/.test(day)) {
        return `Every ${DAYS[Number(day) % 7] ?? ""} at ${time}`;
    }

    return day === "*" && /^([1-9]|[12]\d|3[01])$/.test(date) ? `Day ${date} of every month at ${time}` : undefined;
}
