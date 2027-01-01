import {md5} from "@noble/hashes/legacy.js";
import {sha256} from "@noble/hashes/sha2.js";
import {bytesToHex} from "@noble/hashes/utils.js";

import {api, isCode, unwrap, type Schema} from "@/api/client";

type Upload = Schema<"Upload">;
type Address = Schema<"TransferAddress">;

export interface Destination {
    readonly scopeId: string;
    readonly name: string;
    readonly label: string;
}

export interface Progress {
    readonly stage: "reading" | "sending" | "finishing";
    readonly done: number;
    readonly total: number;
}

type Report = (progress: Progress) => void;

const CHUNK_SIZE = 4 * 1024 * 1024;

const RETRY_DELAYS: readonly number[] = [500, 2000, 5000, 15_000];

const BUSY_DELAY = 5000;

/** How many parts travel to storage at once, and how many addresses are requested together. */
const SENDER_COUNT = 4;

/** How many parts in a row may fail once storage has accepted one. Before that, the first round decides. */
const FAILURE_LIMIT = 16;

const ASSET_NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$/;

/** Mirrors the server's rule, so a mistake is explained before a large file is read. */
export function checkName(name: string): string | undefined {
    return ASSET_NAME.test(name)
        ? undefined
        : "Start with a letter or digit, then use letters, digits, dots, hyphens, and underscores, up to 100.";
}

export function suggestName(name: string): string {
    return name.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^[^A-Za-z0-9]+/, "").slice(0, 100);
}

/** Hashes in chunks. Web Crypto needs the whole file in memory, and is missing over plain HTTP on a LAN. */
export async function digestFile(file: Blob, report: Report, signal: AbortSignal): Promise<string> {
    const hash = sha256.create();

    for (let offset = 0; offset < file.size; offset += CHUNK_SIZE) {
        const chunk: ArrayBuffer = await file.slice(offset, offset + CHUNK_SIZE).arrayBuffer();

        signal.throwIfAborted();
        hash.update(new Uint8Array(chunk));

        report({stage: "reading", done: Math.min(offset + CHUNK_SIZE, file.size), total: file.size});
    }

    return bytesToHex(hash.digest());
}

function pause(delay: number, signal: AbortSignal): Promise<void> {
    return new Promise((resolve, reject) => {
        // The event has passed already.
        if (signal.aborted) {
            reject(signal.reason as Error);

            return;
        }

        const timer = setTimeout(finish, delay);

        function finish(): void {
            signal.removeEventListener("abort", stop);

            resolve();
        }

        function stop(): void {
            clearTimeout(timer);
            reject(signal.reason as Error);
        }

        signal.addEventListener("abort", stop, {once: true});
    });
}

function isRepairable(exception: unknown): boolean {
    return isCode(exception, "unreachable", "asset_storage_unavailable", "storage_unavailable");
}

/** Repeats a request that is safe to repeat. A server that still works on the last one is waited for. */
export async function retry<Result>(request: () => Promise<Result>, signal: AbortSignal): Promise<Result> {
    for (let failures = 0; ;) {
        let delay: number = BUSY_DELAY;

        try {
            return await request();
        } catch (exception) {
            if (!isCode(exception, "upload_busy", "transfer_busy")) {
                const next: number | undefined = RETRY_DELAYS[failures++];

                if (next === undefined || !isRepairable(exception)) {
                    throw exception;
                }

                delay = next;
            }
        }

        await pause(delay, signal);
    }
}

/** Uploads a file as a new version. The same file and destination continue where an interrupted upload stopped. */
export async function uploadAsset(
    workspaceId: string,
    file: Blob,
    destination: Destination,
    report: Report,
    signal: AbortSignal,
): Promise<Schema<"AssetVersion">> {
    const {scopeId, name, label} = destination;
    const digest: string = await digestFile(file, report, signal);

    let upload: Upload = await retry(() => unwrap(api.POST("/workspaces/{workspaceId}/uploads", {
        signal,
        params: {path: {workspaceId}},
        body: {scopeId, name, digest, size: file.size, ...(label === "" ? {} : {label})},
    })), signal);

    const path = {workspaceId, uploadId: upload.id};

    // The server confirms a file of one part at once if it receives the part itself.
    if (upload.direct && file.size > upload.partSize) {
        await sendDirect(path, upload.partSize, file, report, signal);

        upload = await retry(() => readUpload(path, signal), signal);
    }

    for (let attempt = 1; ; attempt++) {
        while (upload.received < file.size) {
            const {received, partSize} = upload;
            const part: Blob = file.slice(received, received + partSize);

            report({stage: "sending", done: received, total: file.size});

            upload = await retry(() => sendPart(path, received, part, signal), signal);
        }

        report({stage: "finishing", done: file.size, total: file.size});

        try {
            return await retry(() => unwrap(api.POST("/workspaces/{workspaceId}/uploads/{uploadId}/complete", {
                signal,
                params: {path},
            })), signal);
        } catch (exception) {
            // Storage can lose a part that it has accepted.
            if (!isCode(exception, "upload_offset") || attempt === RETRY_DELAYS.length) {
                throw exception;
            }
        }

        upload = await retry(() => readUpload(path, signal), signal);
    }
}

interface UploadPath {
    readonly workspaceId: string;
    readonly uploadId: string;
}

function readUpload(path: UploadPath, signal: AbortSignal): Promise<Upload> {
    return unwrap(api.GET("/workspaces/{workspaceId}/uploads/{uploadId}", {signal, params: {path}}));
}

/**
 * Sends the parts that storage lacks straight to it. Returns early if storage cannot be reached from this browser, such
 * as without a CORS rule, and whatever is missing then goes through the server.
 */
async function sendDirect(
    {workspaceId, uploadId}: UploadPath,
    partSize: number,
    file: Blob,
    report: Report,
    signal: AbortSignal,
): Promise<void> {
    const path = {workspaceId, transferId: uploadId};
    const halt = new AbortController();
    const active: AbortSignal = AbortSignal.any([signal, halt.signal]);

    const {received} = await retry(() => unwrap(api.GET("/workspaces/{workspaceId}/transfers/{transferId}/parts", {
        signal,
        params: {path},
    })), signal);

    const waiting: number[] = [];
    const ready: Address[] = [];

    let done = 0;
    let failures = 0;
    let reached = false;
    let request: Promise<void> | undefined;

    function advance(size: number): void {
        done += size;

        report({stage: "sending", done, total: file.size});
    }

    async function requestAddresses(offsets: readonly number[]): Promise<void> {
        const parts: {offset: number; digest: string}[] = [];

        for (const offset of offsets) {
            parts.push({offset, digest: await digestPart(file.slice(offset, offset + partSize), active)});
        }

        const {items, held} = await retry(() => unwrap(api.POST(
            "/workspaces/{workspaceId}/transfers/{transferId}/addresses",
            {signal: active, params: {path}, body: {parts}},
        )), active);

        held.forEach(offset => advance(Math.min(partSize, file.size - offset)));

        ready.push(...items);
    }

    async function takeAddress(): Promise<Address | undefined> {
        while (ready.length === 0) {
            if (request === undefined) {
                if (waiting.length === 0) {
                    return undefined;
                }

                request = requestAddresses(waiting.splice(0, SENDER_COUNT)).finally(() => {
                    request = undefined;
                });
            }

            await request;
        }

        return ready.shift();
    }

    async function sendParts(): Promise<void> {
        for (;;) {
            const address: Address | undefined = await takeAddress();

            if (address === undefined) {
                return;
            }

            const {offset, size} = address;

            if (await storePart(address, file.slice(offset, offset + size), active)) {
                failures = 0;
                reached = true;

                advance(size);

                continue;
            }

            // The next attempt gets a new address, because this one may have expired.
            waiting.push(offset);

            if (++failures >= (reached ? FAILURE_LIMIT : SENDER_COUNT)) {
                halt.abort();
            }

            await pause(RETRY_DELAYS[Math.floor(failures / SENDER_COUNT)] ?? BUSY_DELAY, active);
        }
    }

    for (let offset = 0; offset < file.size; offset += partSize) {
        if (received.some(span => offset >= span.offset && offset < span.offset + span.size)) {
            done += Math.min(partSize, file.size - offset);
        } else {
            waiting.push(offset);
        }
    }

    report({stage: "sending", done, total: file.size});

    let refusal: Error | undefined;

    // Every sender has to end first, because the server does not take a part while another one is on its way.
    await Promise.all(Array.from({length: SENDER_COUNT}, () => sendParts().catch((exception: unknown) => {
        if (!halt.signal.aborted) {
            refusal = exception as Error;

            halt.abort();
        }
    })));

    signal.throwIfAborted();

    if (refusal !== undefined && !isCode(refusal, "transfer_unsupported")) {
        throw refusal;
    }
}

/** Calculates the MD5 that the address of a part is bound to. */
async function digestPart(part: Blob, signal: AbortSignal): Promise<string> {
    const hash = md5.create();

    for (let offset = 0; offset < part.size; offset += CHUNK_SIZE) {
        const chunk: ArrayBuffer = await part.slice(offset, offset + CHUNK_SIZE).arrayBuffer();

        signal.throwIfAborted();
        hash.update(new Uint8Array(chunk));
    }

    return btoa(String.fromCharCode(...hash.digest()));
}

/** Reports whether storage took the part. Neither its answer nor the address may be shown, so neither is kept. */
async function storePart({url, headers}: Address, part: Blob, signal: AbortSignal): Promise<boolean> {
    // The browser sets the length itself and refuses to let a page do so.
    const permitted: [string, string][] = Object.entries(headers)
        .filter(([name]) => !["content-length", "host"].includes(name.toLowerCase()));

    try {
        const {ok} = await fetch(url, {
            method: "PUT",
            body: part,
            headers: permitted,
            signal,
            credentials: "omit",
            redirect: "error",
            referrerPolicy: "no-referrer",
        });

        return ok;
    } catch {
        signal.throwIfAborted();

        return false;
    }
}

async function sendPart(path: UploadPath, offset: number, part: Blob, signal: AbortSignal): Promise<Upload> {
    try {
        return await unwrap(api.PUT("/workspaces/{workspaceId}/uploads/{uploadId}/content", {
            signal,
            params: {path, query: {offset}},
            headers: {"Content-Type": "application/octet-stream"},
            // The schema calls binary content a string.
            body: part as unknown as string,
            bodySerializer: body => body,
        }));
    } catch (exception) {
        // A repeated part whose first answer was lost has already been stored.
        if (!isCode(exception, "upload_offset")) {
            throw exception;
        }

        return readUpload(path, signal);
    }
}
