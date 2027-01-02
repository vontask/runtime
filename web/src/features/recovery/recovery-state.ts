import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

type Run = Schema<"RecoveryRun">;
type Settings = Schema<"RecoverySettings">;

interface Label {
    readonly tone: StatusTone;
    readonly text: string;
}

export const MODES: Readonly<Record<Settings["mode"], string>> = {
    managed: "Runtime makes backups on a schedule",
    external: "Another tool makes backups and reports them",
    disabled: "Off",
};

export const STATES: Readonly<Record<Run["state"], Label>> = {
    queued: {tone: "waiting", text: "Waiting"},
    running: {tone: "moving", text: "Running"},
    succeeded: {tone: "settled", text: "Succeeded"},
    failed: {tone: "failed", text: "Failed"},
};

export const PLACES: Readonly<Record<Run["destination"], string>> = {
    local: "Directory",
    s3: "Bucket",
    command: "Command line",
    external: "Another tool",
};

export const CAUSES: Readonly<Record<Run["cause"], string>> = {
    schedule: "Schedule",
    manual: "Started by hand",
    command: "Command line",
    report: "Report",
};

/** The form keeps numbers as text, so that a field can be empty while somebody types. */
export interface SettingsDraft {
    readonly revision: number;
    readonly mode: Settings["mode"];
    readonly schedule: string;
    readonly timeZone: string;
    readonly keep: string;
    readonly overdueHours: string;
}

export function draftSettings(settings: Settings): SettingsDraft {
    const {revision, mode, schedule, timeZone, keep, overdueHours} = settings;

    return {revision, mode, schedule, timeZone, keep: String(keep), overdueHours: String(overdueHours)};
}

export function buildSettings(draft: SettingsDraft): Schema<"RecoverySettingsPut"> {
    return {
        ...draft,
        schedule: draft.schedule.trim(),
        timeZone: draft.timeZone.trim(),
        keep: Number(draft.keep),
        overdueHours: Number(draft.overdueHours),
    };
}

function isWithin(text: string, maximum: number): boolean {
    return /^\d+$/.test(text.trim()) && Number(text) >= 1 && Number(text) <= maximum;
}

export function findProblem(draft: SettingsDraft): string | undefined {
    if (draft.schedule.trim().split(/\s+/).length !== 5) {
        return "The schedule needs five fields, such as 0 3 * * 0 for every Sunday at 03:00.";
    }

    if (draft.timeZone.trim() === "") {
        return "Enter a time zone, such as Australia/Sydney.";
    }

    if (!isWithin(draft.keep, 365)) {
        return "Keep between 1 and 365 backups.";
    }

    if (!isWithin(draft.overdueHours, 8784)) {
        return "The warning needs between 1 and 8784 hours.";
    }

    return undefined;
}

export function isActive(run: Run | undefined): boolean {
    return run?.state === "queued" || run?.state === "running";
}

type Destination = Schema<"RecoveryOverview">["destinations"][number];

const HOUR = 3_600_000;

/** Whether the copy at one destination can be relied on at the given time. */
export function assessCopy({lastRun, lastSuccessAt}: Destination, overdueHours: number, now: number): Label {
    if (lastRun !== undefined && isActive(lastRun)) {
        return STATES[lastRun.state];
    }

    if (lastRun?.state === "failed") {
        return {tone: "failed", text: "Last attempt failed"};
    }

    if (lastSuccessAt === undefined) {
        return {tone: "warning", text: "No copy yet"};
    }

    return now - Date.parse(lastSuccessAt) > overdueHours * HOUR
        ? {tone: "warning", text: "Overdue"}
        : {tone: "settled", text: "Healthy"};
}

/** One answer for the whole installation, worst first. */
export function assessBackups(overview: Schema<"RecoveryOverview">): Label {
    const {settings: {mode}, destinations, overdue} = overview;

    if (mode === "disabled") {
        return {tone: "idle", text: "Off"};
    }

    if (destinations.some(({lastRun}) => lastRun?.state === "failed")) {
        return {tone: "failed", text: "A destination is failing"};
    }

    if (overdue) {
        return {tone: "warning", text: "Overdue"};
    }

    return destinations.some(({lastSuccessAt}) => lastSuccessAt !== undefined)
        ? {tone: "settled", text: "Healthy"}
        : {tone: "warning", text: "No backup yet"};
}

export function describeHours(hours: number): string {
    const days: number = hours / 24;

    if (Number.isInteger(days)) {
        return days === 1 ? "1 day" : `${days} days`;
    }

    return hours === 1 ? "1 hour" : `${hours} hours`;
}

const TARGETS: Readonly<Record<Run["destination"], string>> = {
    local: "the directory",
    s3: "the bucket",
    command: "the command line",
    external: "the other tool",
};

/** Says which destination failed and why, in place of the server's general notice. */
export function explainNotices(overview: Schema<"RecoveryOverview">): Schema<"RecoveryOverview">["notices"] {
    const failures: string = overview.destinations
        .flatMap(({name, lastRun}) => lastRun?.state === "failed"
            ? [`The last backup to ${TARGETS[name]} failed. ${lastRun.message ?? ""}`.trim()]
            : [])
        .join(" ");

    return overview.notices.map(notice => notice.code === "backup_failed" && failures !== ""
        ? {...notice, message: failures}
        : notice);
}
