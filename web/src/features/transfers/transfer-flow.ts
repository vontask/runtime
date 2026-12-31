import {hexToBytes} from "@noble/hashes/utils.js";

import {api, ApiError, isCode, unwrap, type Schema} from "@/api/client";
import {digestFile} from "@/features/assets/asset-upload";

import {sendBody} from "./send-body";

type Transfer = Schema<"Transfer">;
type Parts = Schema<"TransferParts">;

export interface TransferAddress {
    readonly workspaceId: string;
    readonly transferId: string;
}

/** A server handles this many parts of one transfer at once by default. */
const PART_WORKERS = 4;

const POLL_DELAY = 500;

const POLL_CEILING = 4000;

/** How long nothing may move before the page stops trying. The transfer itself stays. */
const PATIENCE = 10 * 60_000;

/** The machine reports a part a little after the server has accepted it. Only then is it worth sending again. */
const OVERSIGHT = 60_000;

/** Refusals that end by themselves. The next look at the transfer says whether to go on. */
const PASSING: readonly string[] = [
    "unreachable", "agent_unreachable", "part_mismatch", "part_unwanted", "rate_limited", "relay_elsewhere",
    "storage_unavailable", "transfer_busy", "transfer_ended", "transfer_incomplete", "transfer_limit",
    "transfer_paused", "transfer_placing",
];

function delay(period: number, signal: AbortSignal): Promise<void> {
    return new Promise((resolve, reject) => {
        const timer = setTimeout(finish, period);

        function finish(): void {
            signal.removeEventListener("abort", stop);

            resolve();
        }

        function stop(): void {
            clearTimeout(timer);
            reject(signal.reason as Error);
        }

        signal.throwIfAborted();
        signal.addEventListener("abort", stop, {once: true});
    });
}

/** Returns undefined after a failure that will pass. */
async function tolerate<Result>(request: Promise<Result>): Promise<Result | undefined> {
    try {
        return await request;
    } catch (exception) {
        if (isCode(exception, ...PASSING)) {
            return undefined;
        }

        throw exception;
    }
}

function read({workspaceId, transferId}: TransferAddress, signal: AbortSignal): Promise<Transfer> {
    return unwrap(api.GET("/workspaces/{workspaceId}/transfers/{transferId}", {
        signal,
        params: {path: {workspaceId, transferId}},
    }));
}

/** Throws unless the transfer can still move. */
function requireLive({state, code = state}: Transfer): void {
    switch (state) {
        case "paused":
            throw new ApiError("transfer_paused", "The transfer is paused.", 409);
        case "failed":
        case "cancelled":
        case "expired":
            throw new ApiError(code, `The transfer has ended: ${code}.`, 409);
        default:
    }
}

/** Finds where the parts begin of which some bytes have not been received. */
export function findMissing(size: number, partSize: number, {received}: Parts): readonly number[] {
    const missing: number[] = [];
    const runs = received.values();

    let run = runs.next().value;

    for (let offset = 0; offset < size; offset += partSize) {
        const end: number = Math.min(offset + partSize, size);

        while (run !== undefined && run.offset + run.size < end) {
            run = runs.next().value;
        }

        if (run === undefined || run.offset > offset) {
            missing.push(offset);
        }
    }

    return missing;
}

/** Writes a SHA-256 digest as `Content-Digest` expects it. */
export function writeDigest(digest: string): string {
    return `sha-256=:${btoa(String.fromCharCode(...hexToBytes(digest)))}:`;
}

const METER_WINDOW = 5000;

/** Measures bytes for each second over the last few seconds. */
export function createMeter(): (done: number) => number {
    let samples: readonly {readonly at: number; readonly done: number}[] = [];

    return done => {
        const now: number = performance.now();
        const recent = samples.filter(({at}) => now - at < METER_WINDOW);
        const [first] = recent;

        samples = [...recent, {at: now, done}];

        // A repeated part sets the progress back for a moment.
        return first === undefined || first.at === now
            ? 0
            : Math.max(0, (done - first.done) / (now - first.at) * 1000);
    };
}

interface PartsRequest {
    readonly address: TransferAddress;
    readonly file: Blob;
    readonly partSize: number;
    readonly offsets: readonly number[];
    readonly accept: (offset: number) => void;
    readonly report: (done: number) => void;
    readonly signal: AbortSignal;
}

/** Sends parts side by side. The first failure stops all of them. */
async function sendParts({address, file, partSize, offsets, accept, report, signal}: PartsRequest): Promise<void> {
    const {workspaceId, transferId} = address;
    const controller = new AbortController();
    const combined: AbortSignal = AbortSignal.any([signal, controller.signal]);
    const queue: number[] = [...offsets];
    const progress = new Map<number, number>();

    function count(offset: number, done: number): void {
        progress.set(offset, done);

        report([...progress.values()].reduce((sum, value) => sum + value, 0));
    }

    async function work(): Promise<void> {
        for (let offset = queue.shift(); offset !== undefined; offset = queue.shift()) {
            const start: number = offset;
            const part: Blob = file.slice(start, start + partSize);
            const digest: string = await digestFile(part, () => undefined, combined);

            await sendBody<Transfer>({
                address: `/api/v1/workspaces/${workspaceId}/transfers/${transferId}/content?offset=${start}`,
                body: part,
                headers: {"Content-Digest": writeDigest(digest)},
                report: done => count(start, Math.min(done, part.size)),
                signal: combined,
            });

            accept(start);
            count(start, part.size);
        }
    }

    const workers: readonly Promise<void>[] = Array.from({length: PART_WORKERS}, async () => {
        try {
            await work();
        } catch (exception) {
            controller.abort(exception);

            throw exception;
        }
    });

    await Promise.allSettled(workers);

    signal.throwIfAborted();
    controller.signal.throwIfAborted();
}

/**
 * Sends whatever the instance does not have yet, and returns once the file is in place. It throws `transfer_paused`
 * when somebody has paused the transfer.
 */
export async function sendContent(
    address: TransferAddress,
    file: Blob,
    report: (done: number) => void,
    signal: AbortSignal,
): Promise<Transfer> {
    const {workspaceId, transferId} = address;
    const offered = new Map<number, number>();

    let received = 0;
    let advanced: number = Date.now();

    async function sendMissing(partSize: number): Promise<boolean> {
        const parts: Parts = await unwrap(api.GET("/workspaces/{workspaceId}/transfers/{transferId}/parts", {
            signal,
            params: {path: {workspaceId, transferId}},
        }));

        const recent: number = Date.now() - OVERSIGHT;

        const offsets: readonly number[] = findMissing(file.size, partSize, parts)
            .filter(offset => (offered.get(offset) ?? 0) < recent);

        const rest: number = offsets.reduce((sum, offset) => sum + Math.min(partSize, file.size - offset), 0);
        const base: number = file.size - rest;

        report(base);

        if (offsets.length === 0) {
            return false;
        }

        await sendParts({
            address,
            file,
            partSize,
            offsets,
            accept: offset => {
                offered.set(offset, Date.now());

                advanced = Date.now();
            },
            report: done => report(base + done),
            signal,
        });

        return true;
    }

    for (let failures = 0; ; failures++) {
        const transfer: Transfer | undefined = await tolerate(read(address, signal));

        if (transfer !== undefined) {
            if (transfer.state === "succeeded") {
                return transfer;
            }

            requireLive(transfer);

            if (transfer.received !== received || transfer.state === "verifying" || transfer.state === "placing") {
                received = transfer.received;
                advanced = Date.now();
            }

            const {partSize} = transfer;

            if (partSize !== undefined && received < file.size && await tolerate(sendMissing(partSize)) === true) {
                failures = -1;

                continue;
            }
        }

        if (Date.now() - advanced > PATIENCE) {
            throw new ApiError("transfer_stalled", "Nothing has moved for 10 minutes.", 0);
        }

        await delay(Math.min(POLL_DELAY * 2 ** failures, POLL_CEILING), signal);
    }
}

export interface DownloadSource {
    readonly path: string;
    /** Undefined addresses the live directory. */
    readonly volume: string | undefined;
    /** Sends a folder as a `.tar.gz` archive. */
    readonly archive?: boolean;
    /** Copies the file on its machine first, so that it cannot change on the way. */
    readonly snapshot?: boolean;
}

/** Begins a download. The content can be requested as soon as `awaitContent` returns. */
export function beginDownload(workspaceId: string, instanceId: string, source: DownloadSource): Promise<Transfer> {
    const {path, volume, archive = false, snapshot = false} = source;

    return unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/transfers", {
        params: {path: {workspaceId, instanceId}, query: {volume}},
        body: {direction: "download", path, archive, snapshot},
    }));
}

/** Waits until the machine has described the content, which takes as long as its copy when a snapshot was asked for. */
export async function awaitContent(address: TransferAddress, signal: AbortSignal): Promise<void> {
    for (let failures = 0; ; failures++) {
        const transfer: Transfer | undefined = await tolerate(read(address, signal));

        if (transfer !== undefined && transfer.state !== "paused") {
            requireLive(transfer);

            if (transfer.partSize !== undefined) {
                return;
            }
        }

        await delay(Math.min(POLL_DELAY * 2 ** failures, POLL_CEILING), signal);
    }
}

export function buildContent({workspaceId, transferId}: TransferAddress): string {
    return `/api/v1/workspaces/${workspaceId}/transfers/${transferId}/content`;
}
