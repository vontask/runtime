import {sha256} from "@noble/hashes/sha2.js";
import {bytesToHex} from "@noble/hashes/utils.js";

import {api, isCode, unwrap, type Schema} from "@/api/client";

type Upload = Schema<"Upload">;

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

/** Repeats a request that is safe to repeat. A server that still works on the last one is waited for. */
async function retry<Result>(request: () => Promise<Result>, signal: AbortSignal): Promise<Result> {
    for (let failures = 0; ;) {
        let delay: number = BUSY_DELAY;

        try {
            return await request();
        } catch (exception) {
            if (!isCode(exception, "upload_busy")) {
                const next: number | undefined = RETRY_DELAYS[failures++];

                if (next === undefined || !isCode(exception, "unreachable", "asset_storage_unavailable")) {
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

    while (upload.received < file.size) {
        const {received, partSize} = upload;

        report({stage: "sending", done: received, total: file.size});

        upload = await retry(() => sendPart(path, received, file.slice(received, received + partSize), signal), signal);
    }

    report({stage: "finishing", done: file.size, total: file.size});

    return retry(() => unwrap(api.POST("/workspaces/{workspaceId}/uploads/{uploadId}/complete", {
        signal,
        params: {path},
    })), signal);
}

interface UploadPath {
    readonly workspaceId: string;
    readonly uploadId: string;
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

        return unwrap(api.GET("/workspaces/{workspaceId}/uploads/{uploadId}", {signal, params: {path}}));
    }
}
