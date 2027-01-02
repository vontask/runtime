import {isCode, type Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

type Run = Schema<"UpdateRun">;
type RunState = Schema<"UpdateRunState">;
type Settings = Schema<"UpdateSettings">;
type Weekday = Schema<"UpdateWeekday">;

interface Label {
    readonly tone: StatusTone;
    readonly text: string;
}

export const RUN_STATES: Readonly<Record<RunState, Label>> = {
    waiting: {tone: "waiting", text: "Waiting"},
    running: {tone: "moving", text: "Running"},
    paused: {tone: "idle", text: "Paused"},
    stopped: {tone: "warning", text: "Stopped"},
    succeeded: {tone: "settled", text: "Succeeded"},
    failed: {tone: "failed", text: "Failed"},
    cancelled: {tone: "idle", text: "Cancelled"},
};

export const RESULT_STATES: Readonly<Record<Schema<"UpdateResultState">, Label>> = {
    pending: {tone: "waiting", text: "Waiting"},
    running: {tone: "moving", text: "Updating"},
    succeeded: {tone: "settled", text: "Updated"},
    restored: {tone: "warning", text: "Failed, previous version restored"},
    failed: {tone: "failed", text: "Failed"},
    skipped: {tone: "idle", text: "Skipped"},
    cancelled: {tone: "idle", text: "Cancelled"},
};

export const STAGES: Readonly<Record<Schema<"UpdateStage">, string>> = {
    waiting: "Waiting to begin",
    verifying: "Verifying the release",
    staging: "Downloading",
    draining: "Finishing running operations",
    stopping: "Stopping the previous version",
    snapshot: "Copying the database",
    migrating: "Migrating the database",
    checking: "Checking the new version",
    committed: "New version in place",
    restoring: "Restoring the previous version",
    agents: "Updating machines",
    ended: "Finished",
};

export const WEEKDAYS: readonly Weekday[] = [
    "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday",
];

export const SELECTIONS: Readonly<Record<Schema<"UpdateSelection">, string>> = {
    all: "Runtime server and machines",
    server: "Runtime server only",
    agents: "Machines only",
};

export const CHANNELS: Readonly<Record<Schema<"UpdateChannel">, string>> = {
    stable: "Stable",
    beta: "Beta",
    alpha: "Alpha",
};

export const POLICIES: Readonly<Record<Schema<"UpdatePolicy">, string>> = {
    off: "Off. Report new releases and install nothing",
    patch: "Patch releases of the installed minor version",
    minor: "Releases of the installed major version",
    all: "Every release of the channel",
};

export function titled(word: string): string {
    return word.charAt(0).toUpperCase() + word.slice(1);
}

export function hasEnded(state: RunState): boolean {
    return state === "succeeded" || state === "failed" || state === "cancelled";
}

export interface RunControls {
    readonly pause: boolean;
    readonly resume: boolean;
    readonly cancel: boolean;
}

export function runControls(state: RunState): RunControls {
    return {
        pause: state === "waiting" || state === "running",
        resume: state === "paused" || state === "stopped",
        cancel: !hasEnded(state),
    };
}

/** The server does not answer, or answers `updating`, while it is replaced. Neither means that the update failed. */
export function isReplacing(error: unknown): boolean {
    return isCode(error, "updating", "unreachable");
}

export function pollPeriod(run: Run | undefined, error: unknown): number {
    if (isReplacing(error)) {
        return 3000;
    }

    if (run === undefined || hasEnded(run.state)) {
        return 60_000;
    }

    return run.state === "running" ? 3000 : 10_000;
}

/** Whether the server has changed under a dashboard that was loaded before. */
export function isOutdated(loadedVersion: string | undefined, serverVersion: string | undefined): boolean {
    return loadedVersion !== undefined && serverVersion !== undefined && loadedVersion !== serverVersion;
}

export function wasReplacedSince(run: Run, loadedAt: number): boolean {
    const result = run.server;

    return result?.state === "succeeded" && result.finishedAt !== undefined && Date.parse(result.finishedAt) > loadedAt;
}

export function describeWindow({days, start, durationMinutes}: Schema<"UpdateWindow">): string {
    const names: string = days.length === WEEKDAYS.length
        ? "Every day"
        : WEEKDAYS.filter(day => days.includes(day)).map(titled).join(", ");

    const hours: number = Math.floor(durationMinutes / 60);
    const minutes: number = durationMinutes % 60;

    const length: string = [hours > 0 ? `${hours} h` : "", minutes > 0 ? `${minutes} min` : ""]
        .filter(Boolean)
        .join(" ");

    return `${names} from ${start} for ${length}`;
}

export interface WindowDraft {
    readonly days: readonly Weekday[];
    readonly start: string;
    readonly minutes: string;
}

export interface SettingsDraft {
    readonly revision: number;
    readonly channel: Schema<"UpdateChannel">;
    readonly automatic: Schema<"UpdatePolicy">;
    readonly pinned: string;
    readonly untilRelease: boolean;
    readonly timeZone: string;
    readonly windows: readonly WindowDraft[];
    readonly batchSize: string;
    readonly failureLimit: string;
    readonly settleSeconds: string;
    readonly snapshotDays: string;
}

export function draftSettings(settings: Settings): SettingsDraft {
    return {
        revision: settings.revision,
        channel: settings.channel,
        automatic: settings.automatic,
        pinned: settings.pin?.version ?? "",
        untilRelease: settings.pin?.untilChannelRelease ?? false,
        timeZone: settings.timeZone,
        windows: settings.windows.map(({days, start, durationMinutes}) => (
            {days, start, minutes: String(durationMinutes)}
        )),
        batchSize: String(settings.batchSize),
        failureLimit: String(settings.failureLimit),
        settleSeconds: String(settings.settleSeconds),
        snapshotDays: String(settings.snapshotDays),
    };
}

const VERSION = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(alpha|beta|rc)\.(0|[1-9]\d*))?$/;

export const LIMITS = {
    batchSize: [1, 100],
    failureLimit: [1, 1000],
    settleSeconds: [0, 3600],
    snapshotDays: [1, 90],
    minutes: [15, 1440],
} as const;

export function withinLimits(text: string, [low, high]: readonly [number, number]): boolean {
    const value: number = /^\d+$/.test(text.trim()) ? Number(text.trim()) : Number.NaN;

    return value >= low && value <= high;
}

export function isVersion(text: string): boolean {
    return VERSION.test(text);
}

/** The first thing that stops the draft from being saved, if anything does. */
export function findProblem(draft: SettingsDraft): string | undefined {
    const pinned: string = draft.pinned.trim();

    if (pinned !== "" && !isVersion(pinned)) {
        return "Enter the pinned version without a leading v, for example 1.4.2 or 1.5.0-beta.1.";
    }

    if (draft.timeZone.trim() === "") {
        return "Enter an IANA time zone, for example Australia/Sydney.";
    }

    const windowed: boolean = draft.windows.every(({days, start, minutes}) => days.length > 0
        && /^([01]\d|2[0-3]):[0-5]\d$/.test(start)
        && withinLimits(minutes, LIMITS.minutes));

    if (!windowed) {
        return "Each maintenance window needs at least one day, a start time, and a length of 15 to 1,440 minutes.";
    }

    const bounded: boolean = (["batchSize", "failureLimit", "settleSeconds", "snapshotDays"] as const)
        .every(key => withinLimits(draft[key], LIMITS[key]));

    return bounded
        ? undefined
        : "Use 1 to 100 machines a batch, 1 to 1,000 failures, 0 to 3,600 seconds, and 1 to 90 days.";
}

export function buildSettings(draft: SettingsDraft): Schema<"UpdateSettingsPut"> {
    const pinned: string = draft.pinned.trim();

    return {
        revision: draft.revision,
        channel: draft.channel,
        automatic: draft.automatic,
        ...(pinned === "" ? {} : {pin: {version: pinned, untilChannelRelease: draft.untilRelease}}),
        timeZone: draft.timeZone.trim(),
        windows: draft.windows.map(({days, start, minutes}) => (
            {days: WEEKDAYS.filter(day => days.includes(day)), start, durationMinutes: Number(minutes)}
        )),
        batchSize: Number(draft.batchSize),
        failureLimit: Number(draft.failureLimit),
        settleSeconds: Number(draft.settleSeconds),
        snapshotDays: Number(draft.snapshotDays),
    };
}
