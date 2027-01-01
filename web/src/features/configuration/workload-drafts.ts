import {formatCores} from "@/features/fleet/capacity-bar";

import {
    readProcedure,
    readStop,
    writeProcedure,
    writeStop,
    writeWait,
    type ProcedureDraft,
    type StopDraft,
} from "./procedure-drafts";
import {isFields, mergeFields, type Fields} from "./workload-layers";
import {
    parseCores,
    parseCount,
    parsePeriod,
    parseSize,
    readText,
    writeCores,
    writeCount,
    writePeriod,
    writeSize,
    type Parsed,
} from "./workload-values";

/*
 * What the workload form holds while somebody types. Each part is read from one field of a layer and written back to
 * it. Everything the form does not know stays in the layer as it was.
 */

/** The outcome of writing a part. Messages are keyed by the input they belong to. */
export interface Written {
    /** Undefined leaves the field out of the layer. */
    readonly value: unknown;
    readonly problems: Readonly<Record<string, string>>;
}

export type LimitName = "memoryBytes" | "cpuMillis" | "diskBytes" | "processes" | "swapBytes" | "ioWeight";

/** Text is a limit, empty text inherits, and null removes what is inherited. */
export type LimitsDraft = Readonly<Record<LimitName, string | null>>;

interface Format {
    readonly parse: (text: string) => Parsed;
    readonly write: (value: number) => string;
}

const SIZE: Format = {parse: parseSize, write: writeSize};
const CORES: Format = {parse: parseCores, write: writeCores};
const COUNT: Format = {parse: parseCount, write: writeCount};

export const LIMIT_FORMATS: Readonly<Record<LimitName, Format>> = {
    memoryBytes: SIZE,
    cpuMillis: CORES,
    diskBytes: SIZE,
    processes: COUNT,
    swapBytes: SIZE,
    ioWeight: COUNT,
};

export const LIMIT_NAMES = Object.keys(LIMIT_FORMATS) as readonly LimitName[];

export function readLimits(value: unknown): LimitsDraft {
    const fields: Fields = isFields(value) ? value : {};

    return Object.fromEntries(LIMIT_NAMES.map(name => [
        name,
        value === null || fields[name] === null ? null : readText(fields[name], LIMIT_FORMATS[name].write),
    ])) as LimitsDraft;
}

const LEAST_MEMORY = 6 * 1024 ** 2;
const MOST_PROCESSES = 1024 ** 2;

function readNumber(value: unknown, name: string): number {
    const field: unknown = isFields(value) ? value[name] : undefined;

    return typeof field === "number" ? field : 0;
}

/** Says why the server would refuse a limit. `resolved` is the workload with this limit in place. */
function checkLimit(name: LimitName, limit: number, resolved: Fields): string | undefined {
    const {resources, limits} = resolved;

    if (limit === 0) {
        return "Enter more than zero, or remove the limit.";
    }

    switch (name) {
        case "memoryBytes": {
            const reserved: number = readNumber(resources, name);

            if (limit < LEAST_MEMORY) {
                return "The smallest possible limit is 6 MiB.";
            }

            return limit < reserved
                ? `The application reserves ${writeSize(reserved)}, so the limit cannot be lower.`
                : undefined;
        }

        case "cpuMillis": {
            const reserved: number = readNumber(resources, name);

            if (limit < 10) {
                return "The smallest possible limit is 0.01 cores.";
            }

            return limit < reserved
                ? `The application reserves ${formatCores(reserved)}, so the limit cannot be lower.`
                : undefined;
        }

        case "swapBytes":
            return readNumber(limits, "memoryBytes") === 0 ? "Swap needs a memory limit as well." : undefined;
        case "processes":
            return limit > MOST_PROCESSES ? "The largest possible limit is 1048576." : undefined;
        case "ioWeight":
            return limit < 10 || limit > 1000 ? "Enter a number from 10 to 1000." : undefined;
        case "diskBytes":
            return undefined;
    }
}

export function writeLimits(draft: LimitsDraft, stored: unknown, inherited: Fields): Written {
    const known: ReadonlySet<string> = new Set(LIMIT_NAMES);
    const kept = Object.entries(isFields(stored) ? stored : {}).filter(([name]) => !known.has(name));
    const problems: Record<string, string> = {};
    const values = new Map<string, unknown>(kept);

    for (const name of LIMIT_NAMES) {
        const text: string | null = draft[name];

        if (text === null) {
            values.set(name, null);
        } else if (text.trim() !== "") {
            const parsed: Parsed = LIMIT_FORMATS[name].parse(text);

            if (typeof parsed === "string") {
                problems[name] = parsed;
            } else {
                values.set(name, parsed);
            }
        }
    }

    const limits: Fields = Object.fromEntries(values);
    const resolved: Fields = mergeFields(inherited, {limits});

    for (const name of LIMIT_NAMES) {
        const limit: unknown = limits[name];
        const problem: string | undefined = typeof limit === "number" ? checkLimit(name, limit, resolved) : undefined;

        if (problem !== undefined) {
            problems[name] = problem;
        }
    }

    return {value: values.size === 0 ? undefined : limits, problems};
}

export interface VolumeRow {
    readonly key: number;
    readonly name: string;
    readonly mount: string;
    /** Empty text sets no limit. */
    readonly size: string;
    /** Fields that the form does not show. */
    readonly rest: Fields;
}

/** Undefined inherits. A layer that names volumes replaces the whole inherited list. */
export type VolumesDraft = readonly VolumeRow[] | undefined;

export const VOLUME_LIMIT = 16;

let sequence = 0;

export function createRow(): VolumeRow {
    return {key: ++sequence, name: "", mount: "", size: "", rest: {}};
}

export function readVolumes(value: unknown): VolumesDraft {
    if (value === undefined) {
        return undefined;
    }

    return (Array.isArray(value) ? value : []).filter(isFields).map(({name, mount, sizeBytes, ...rest}) => ({
        ...createRow(),
        name: typeof name === "string" ? name : "",
        mount: typeof mount === "string" ? mount : "",
        size: sizeBytes === 0 ? "" : readText(sizeBytes, writeSize),
        rest,
    }));
}

function surroundsPath(outer: string, inner: string): boolean {
    return `${inner}/`.startsWith(`${outer}/`);
}

function checkName(name: string, others: readonly string[]): string | undefined {
    if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(name)) {
        return "Use up to 63 lowercase letters, digits, and hyphens, starting and ending with a letter or digit.";
    }

    return others.includes(name) ? "Another volume has this name." : undefined;
}

function checkMount(mount: string, others: readonly string[], files: unknown): string | undefined {
    const parts: readonly string[] = mount.split("/").slice(1);

    // eslint-disable-next-line no-control-regex -- The server refuses control characters.
    if (!mount.startsWith("/") || /[\\:\0-\x1f\x7f]/.test(mount)) {
        return "Enter an absolute path inside the application, such as /data/world.";
    }

    if (mount === "/" || parts.some(part => part === "" || part === "." || part === "..")) {
        return "Enter a path below the root, without empty parts, a dot, or a slash at the end.";
    }

    if (others.some(other => surroundsPath(other, mount) || surroundsPath(mount, other))) {
        return "Another volume already covers this path or part of it.";
    }

    return typeof files === "string" && surroundsPath(mount, files)
        ? `The application's files appear at ${files}, so a volume cannot cover that folder.`
        : undefined;
}

export function writeVolumes(draft: VolumesDraft, inherited: Fields): Written {
    if (draft === undefined) {
        return {value: undefined, problems: {}};
    }

    const problems: Record<string, string> = {};

    const value = draft.map(({key, name, mount, size, rest}, index) => {
        const earlier: readonly VolumeRow[] = draft.slice(0, index);
        const bytes: Parsed | undefined = size.trim() === "" ? undefined : parseSize(size);

        const nameProblem = checkName(name.trim(), earlier.map(row => row.name.trim()));
        const mountProblem = checkMount(mount.trim(), earlier.map(row => row.mount.trim()), inherited["mount"]);
        const sizeProblem = bytes === 0 ? "Enter more than zero, or leave it empty for no limit." : bytes;

        if (nameProblem !== undefined) {
            problems[`${key}.name`] = nameProblem;
        }

        if (mountProblem !== undefined) {
            problems[`${key}.mount`] = mountProblem;
        }

        if (typeof sizeProblem === "string") {
            problems[`${key}.size`] = sizeProblem;
        }

        return {
            ...rest,
            name: name.trim(),
            mount: mount.trim(),
            ...(typeof bytes === "number" ? {sizeBytes: bytes} : {}),
        };
    });

    return {value, problems};
}

export type CrashMode = "inherit" | "always" | "limited";

export interface CrashDraft {
    readonly mode: CrashMode;
    readonly restarts: string;
    /** Empty text uses the default period. */
    readonly period: string;
    readonly ignoreClean: boolean;
}

export const DEFAULT_PERIOD = 600;

const MOST_RESTARTS = 100;
const LONGEST_PERIOD = 86_400;

/** Shows the policy that applies, so that a layer which changes one part of it starts from the rest. */
export function readCrash(value: unknown, inherited: unknown): CrashDraft {
    const policy: Fields = mergeFields(inherited, isFields(value) ? value : {});
    const {restarts = 5, periodSeconds = 0, ignoreClean} = policy;

    // Without anything to remove, a removed policy means the same as none.
    const removed: CrashMode = isFields(inherited) ? "always" : "inherit";
    const mode: CrashMode = value === undefined ? "inherit" : value === null ? removed : "limited";

    return {
        mode,
        restarts: readText(restarts, writeCount),
        period: periodSeconds === 0 ? "" : readText(periodSeconds, writePeriod),
        ignoreClean: ignoreClean === true,
    };
}

export function writeCrash(draft: CrashDraft, stored: unknown, inherited: unknown): Written {
    if (draft.mode !== "limited") {
        return {value: draft.mode === "always" ? null : undefined, problems: {}};
    }

    const {periodSeconds: _period, ignoreClean: _clean, ...kept} = isFields(stored) ? stored : {};
    const base: Fields = isFields(inherited) ? inherited : {};
    const problems: Record<string, string> = {};
    const restarts: Parsed = parseCount(draft.restarts);
    const blank: boolean = draft.period.trim() === "";
    const period: Parsed = blank ? DEFAULT_PERIOD : parsePeriod(draft.period);

    if (typeof restarts === "string" || restarts > MOST_RESTARTS) {
        problems["restarts"] = `Enter a whole number from 0 to ${MOST_RESTARTS}.`;
    }

    if (typeof period === "string") {
        problems["period"] = period;
    } else if (period === 0 || period > LONGEST_PERIOD) {
        problems["period"] = "Enter a period of up to 24 h.";
    }

    // The defaults are written only where they have to replace something inherited.
    return {
        value: {
            ...kept,
            restarts,
            ...(blank && base["periodSeconds"] === undefined ? {} : {periodSeconds: period}),
            ...(draft.ignoreClean || base["ignoreClean"] === true ? {ignoreClean: draft.ignoreClean} : {}),
        },
        problems,
    };
}

export type PanelMode = "inherit" | "supplied" | "absent";

export function readPanel(value: unknown): PanelMode {
    return typeof value === "boolean" ? (value ? "supplied" : "absent") : "inherit";
}

function writePanel(draft: PanelMode): Written {
    return {value: draft === "inherit" ? undefined : draft === "supplied", problems: {}};
}

/** Everything the form edits. A new section adds its part here, in `readDrafts`, and in `writeDrafts`. */
export interface WorkloadDrafts {
    readonly limits: LimitsDraft;
    readonly volumes: VolumesDraft;
    readonly crash: CrashDraft;
    readonly install: ProcedureDraft;
    readonly upgrade: ProcedureDraft;
    readonly stop: StopDraft;
    /** Empty text inherits the time to stop. */
    readonly stopSeconds: string;
    readonly panelVariables: PanelMode;
}

export function readDrafts(layer: Fields, inherited: Fields): WorkloadDrafts {
    return {
        limits: readLimits(layer["limits"]),
        volumes: readVolumes(layer["volumes"]),
        crash: readCrash(layer["crash"], inherited["crash"]),
        install: readProcedure(layer["install"], inherited["install"]),
        upgrade: readProcedure(layer["upgrade"], inherited["upgrade"]),
        stop: readStop(layer["stop"], inherited["stop"]),
        stopSeconds: readText(layer["stopSeconds"], writePeriod),
        panelVariables: readPanel(layer["panelVariables"]),
    };
}

export type DraftProblems = Readonly<Record<keyof WorkloadDrafts, Written["problems"]>>;

export interface WrittenLayer {
    readonly layer: Fields;
    readonly problems: DraftProblems;
    readonly valid: boolean;
}

export function writeDrafts(layer: Fields, drafts: WorkloadDrafts, inherited: Fields): WrittenLayer {
    // Limits and volumes are judged by the rest of the workload as this layer leaves it.
    const {limits, volumes: _volumes, ...others} = layer;
    const context: Fields = mergeFields(inherited, others);

    const parts: Readonly<Record<keyof WorkloadDrafts, Written>> = {
        limits: writeLimits(drafts.limits, limits, context),
        volumes: writeVolumes(drafts.volumes, context),
        crash: writeCrash(drafts.crash, layer["crash"], inherited["crash"]),
        install: writeProcedure("install", drafts.install, {
            stored: layer["install"],
            inherited: inherited["install"],
            workload: context,
        }),
        upgrade: writeProcedure("upgrade", drafts.upgrade, {
            stored: layer["upgrade"],
            inherited: inherited["upgrade"],
            workload: context,
        }),
        stop: writeStop(drafts.stop, inherited["stop"]),
        stopSeconds: writeWait(drafts.stopSeconds),
        panelVariables: writePanel(drafts.panelVariables),
    };

    const values = new Map<string, unknown>(Object.entries(layer));

    for (const [name, {value}] of Object.entries(parts)) {
        if (value === undefined) {
            values.delete(name);
        } else {
            values.set(name, value);
        }
    }

    return {
        layer: Object.fromEntries(values),
        problems: {
            limits: parts.limits.problems,
            volumes: parts.volumes.problems,
            crash: parts.crash.problems,
            install: parts.install.problems,
            upgrade: parts.upgrade.problems,
            stop: parts.stop.problems,
            stopSeconds: parts.stopSeconds.problems,
            panelVariables: parts.panelVariables.problems,
        },
        valid: Object.values(parts).every(({problems}) => Object.keys(problems).length === 0),
    };
}
