import {api, ApiError, createKey, isCode, unwrap, type Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import type {StatusTone} from "@/ui/status";

import {explainSession} from "./session-text";

export type FileJob = Schema<"FileJob">;

/** How long a dialog waits for a job, so that a short one answers as if nothing had been started. */
const PATIENCE = 2500;

const POLL_PERIOD = 300;

export function isWorking({finishedAt}: Pick<FileJob, "finishedAt">): boolean {
    return finishedAt === undefined;
}

/** Selects jobs that ended after an instant and took so long that no dialog has told how they ended. */
export function isNotable({createdAt, finishedAt}: FileJob, since: number): boolean {
    if (finishedAt === undefined) {
        return false;
    }

    const end: number = Date.parse(finishedAt);

    return end > since && end - Date.parse(createdAt) > PATIENCE;
}

interface JobPlace {
    readonly workspaceId: string;
    readonly instanceId: string;
    readonly volume: string | undefined;
}

/**
 * Starts a job and returns it once it has ended, or after a moment while it still works. A job that fails within that
 * moment throws like a refused request.
 */
export async function runJob(place: JobPlace, body: Schema<"FileJobCreate">): Promise<FileJob> {
    const {workspaceId, instanceId, volume} = place;
    const address = "/workspaces/{workspaceId}/instances/{instanceId}/files/jobs";
    const params = {path: {workspaceId, instanceId}, query: {volume}, header: {"Idempotency-Key": createKey()}};
    const begin = (): Promise<FileJob> => unwrap(api.POST(address, {params, body}));

    let job: FileJob;

    try {
        job = await begin();
    } catch (error) {
        if (!isCode(error, "unreachable")) {
            throw error;
        }

        // The answer may have been lost after the job had begun. The key makes sure that it does not begin twice.
        job = await begin();
    }

    const deadline: number = Date.now() + PATIENCE;

    while (isWorking(job) && Date.now() < deadline) {
        await new Promise(resolve => setTimeout(resolve, POLL_PERIOD));

        try {
            job = await unwrap(api.GET("/workspaces/{workspaceId}/file-jobs/{fileJobId}", {
                params: {path: {workspaceId, fileJobId: job.id}},
            }));
        } catch {
            // The job goes on whether or not this page can see it.
            break;
        }
    }

    const failure: ApiError | undefined = readEnd(job);

    if (failure !== undefined) {
        throw failure;
    }

    return job;
}

/** Returns why a job ended without success, or undefined. */
function readEnd({state, code, message}: FileJob): ApiError | undefined {
    if (state === "cancelled" && code === undefined) {
        return new ApiError("job_cancelled", "Somebody cancelled this.", 409);
    }

    return state === "failed" || state === "cancelled"
        ? new ApiError(code ?? "session_failed", message ?? "The agent gave no reason.", 409)
        : undefined;
}

/** Names what a job works on, such as `world` or `3 entries`. */
export function nameJob({path, paths, result, source, concealed}: FileJob): string {
    if (concealed) {
        return "protected files";
    }

    if (paths !== undefined) {
        return paths.length === 1 ? paths[0] ?? "" : `${paths.length} entries`;
    }

    return source === undefined ? path ?? "" : result ?? (path === undefined || path === "" ? source : path);
}

const VERBS: Readonly<Record<FileJob["action"], string>> = {
    delete: "Delete",
    copy: "Copy",
    compress: "Compress",
    extract: "Extract",
    fetch: "Fetch",
};

/** Describes a job in full, such as `Copy world to backup`. */
export function titleJob(job: FileJob): string {
    const {action, target} = job;
    const place: string = target === undefined ? "" : ` ${action === "copy" ? "to" : "into"} ${target}`;

    return `${VERBS[action]} ${nameJob(job)}${place}`;
}

const WORKING: Readonly<Record<FileJob["action"], string>> = {
    delete: "Checking",
    copy: "Copying",
    compress: "Compressing",
    extract: "Unpacking",
    fetch: "Fetching",
};

export function describeStage(job: FileJob): readonly [StatusTone, string] {
    const {state, phase, action, cancelling, connected, partial} = job;

    switch (state) {
        case "succeeded":
            return ["settled", "Finished"];
        case "failed":
            return ["failed", partial ? "Failed, partly done" : "Failed"];
        case "cancelled":
            return partial ? ["warning", "Cancelled, partly done"] : ["idle", "Cancelled"];
        default:
    }

    if (!connected) {
        return ["unknown", cancelling ? "Cancels when the agent returns" : "Waiting for the agent"];
    }

    if (phase === "restoring") {
        return ["moving", "Putting the rest back"];
    }

    if (cancelling) {
        return ["moving", "Cancelling"];
    }

    if (state === "queued") {
        return ["waiting", "Waiting"];
    }

    switch (phase) {
        case "placing":
            return ["moving", "Putting in place"];
        case "erasing":
            return ["moving", "Deleting"];
        default:
            return ["moving", WORKING[action]];
    }
}

interface JobProgress {
    readonly text: string;
    readonly done: number;
    /** Undefined when nobody knows how much there is. */
    readonly size: number | undefined;
}

function countEntries(count: number): string {
    return count === 1 ? "1 entry" : `${count.toLocaleString("en-AU")} entries`;
}

/** Measures by content where that is what takes the time, and by entries otherwise. */
export function measureJob({action, items, bytes, totalItems, totalBytes}: FileJob): JobProgress {
    const entries: string = totalItems === undefined
        ? countEntries(items)
        : `${items.toLocaleString("en-AU")} of ${countEntries(totalItems)}`;

    const content: string = totalBytes === undefined
        ? formatBytes(bytes)
        : `${formatBytes(bytes)} of ${formatBytes(totalBytes)}`;

    const text: string = action === "fetch" ? content : bytes === 0 ? entries : `${entries}, ${content}`;

    return action !== "delete" && totalBytes !== undefined && totalBytes > 0
        ? {text, done: bytes, size: totalBytes}
        : {text, done: items, size: totalItems};
}

/** Explains the end of a job that did not succeed, and what remains of it. */
export function explainEnd(job: FileJob): string | undefined {
    const failure: ApiError | undefined = readEnd(job);

    if (failure === undefined) {
        return undefined;
    }

    const {title, detail} = explainSession(failure);

    const parts: readonly string[] = [
        ...(failure.code === "job_cancelled" ? [] : [`${title}. ${detail}`]),
        ...(job.partial && job.action === "delete" ? ["Some entries are gone, and the rest is back in place."] : []),
        ...(job.partial && job.action === "extract" ? ["Some of the files are in place."] : []),
    ];

    return parts.length === 0 ? undefined : parts.join(" ");
}
