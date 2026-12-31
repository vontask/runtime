import {ApiError, readFailure, type Schema} from "@/api/client";
import type {FileAddress} from "@/api/queries";
import {digestFile} from "@/features/assets/asset-upload";

import {buildAddress, joinPath} from "./file-path";

type Change = Schema<"FileChange">;
type FileEntry = Schema<"FileEntry">;

export interface UploadChoices {
    readonly replace: boolean;
    readonly managed: boolean;
}

interface UploadRequest extends UploadChoices {
    readonly address: string;
    readonly file: Blob;
    readonly digest: string | undefined;
    readonly report: (done: number) => void;
    readonly signal: AbortSignal;
}

function readBody(text: string): unknown {
    try {
        return JSON.parse(text);
    } catch {
        return undefined;
    }
}

/** Uses `XMLHttpRequest`, because `fetch` does not report how much of a body has been sent. */
export function sendFile(options: UploadRequest): Promise<Change> {
    const {address, file, digest, replace, managed, report, signal} = options;

    return new Promise((resolve, reject) => {
        const request = new XMLHttpRequest();
        const query = new URLSearchParams({replace: String(replace), managed: String(managed)});

        if (digest !== undefined) {
            query.set("digest", digest);
        }

        function cancel(): void {
            request.abort();
        }

        request.open("PUT", `${address}&${query}`);
        request.setRequestHeader("Content-Type", "application/octet-stream");

        request.upload.onprogress = event => report(event.loaded);

        request.onload = () => {
            const body: unknown = readBody(request.responseText);

            if (request.status === 200) {
                resolve(body as Change);
            } else {
                reject(readFailure(body, request.status));
            }
        };

        request.onerror = () => reject(new ApiError("session_lost", "The upload was interrupted.", 0));
        request.onabort = () => reject(signal.reason as Error);
        request.onloadend = () => signal.removeEventListener("abort", cancel);

        signal.throwIfAborted();
        signal.addEventListener("abort", cancel, {once: true});

        request.send(file);
    });
}

export type UploadStage = "waiting" | "reading" | "sending" | "finishing" | "done" | "failed" | "cancelled";

export interface UploadItem extends UploadChoices {
    readonly key: number;
    readonly file: File;
    readonly path: string;
    /** Undefined for the live directory. */
    readonly volume: string | undefined;
    readonly stage: UploadStage;
    readonly done: number;
    readonly error?: unknown;
}

export interface UploadQueue {
    readonly read: () => readonly UploadItem[];
    readonly watch: (listener: () => void) => () => void;
    readonly add: (folder: FileAddress, files: readonly File[], entries: ReadonlyMap<string, FileEntry>) => void;
    readonly retry: (key: number, choices: Partial<UploadChoices>) => void;
    readonly cancel: (key: number) => void;
    readonly clear: () => void;
    readonly stop: () => void;
}

const ACTIVE: ReadonlySet<UploadStage> = new Set(["waiting", "reading", "sending", "finishing"]);

export function isActive({stage}: UploadItem): boolean {
    return ACTIVE.has(stage);
}

/** Reading a larger file twice costs more than the check is worth, because the connection already protects it. */
const DIGEST_LIMIT = 256 * 1024 * 1024;

/** Says at once what the machine would refuse, before a large file is sent for nothing. */
function refuseEarly(entry: FileEntry | undefined): ApiError | undefined {
    if (entry === undefined) {
        return undefined;
    }

    if (entry.kind !== "file") {
        return new ApiError("path_kind", "A folder or another kind of entry already has this name.", 409);
    }

    return entry.managed
        ? new ApiError("path_managed", "The active release owns this file.", 409)
        : new ApiError("file_exists", "A file with this name already exists.", 409);
}

let sequence = 0;

/** Sends files one after another, so that a slow connection is not divided among them. */
export function createQueue(workspaceId: string, instanceId: string, onStored: () => void): UploadQueue {
    const listeners = new Set<() => void>();

    let items: readonly UploadItem[] = [];
    let current: {readonly key: number; readonly controller: AbortController} | undefined;

    function publish(next: readonly UploadItem[]): void {
        items = next;

        listeners.forEach(listener => listener());
    }

    function update(key: number, change: Partial<UploadItem>): void {
        publish(items.map(item => item.key === key ? {...item, ...change} : item));
    }

    async function transfer(item: UploadItem, signal: AbortSignal): Promise<void> {
        const {key, file, path, volume, replace, managed} = item;

        let digest: string | undefined;

        if (file.size <= DIGEST_LIMIT) {
            update(key, {stage: "reading", done: 0});

            digest = await digestFile(file, () => undefined, signal);
        }

        update(key, {stage: "sending", done: 0});

        await sendFile({
            address: buildAddress(workspaceId, instanceId, {path, volume}),
            file,
            digest,
            replace,
            managed,
            signal,
            report: done => update(key, {done, stage: done >= file.size ? "finishing" : "sending"}),
        });
    }

    async function advance(): Promise<void> {
        const next: UploadItem | undefined = items.find(item => item.stage === "waiting");

        if (current !== undefined || next === undefined) {
            return;
        }

        const {key} = next;
        const controller = new AbortController();

        current = {key, controller};

        try {
            await transfer(next, controller.signal);

            update(key, {stage: "done", done: next.file.size});
            onStored();
        } catch (error) {
            update(key, controller.signal.aborted ? {stage: "cancelled"} : {stage: "failed", error});
        }

        current = undefined;

        void advance();
    }

    return {
        read: () => items,
        watch: listener => {
            listeners.add(listener);

            return () => listeners.delete(listener);
        },
        add: ({path: folder, volume}, files, entries) => {
            const added: readonly UploadItem[] = files.map(file => {
                const error: ApiError | undefined = refuseEarly(entries.get(file.name));

                return {
                    key: ++sequence,
                    file,
                    path: joinPath(folder, file.name),
                    volume,
                    stage: error === undefined ? "waiting" : "failed",
                    done: 0,
                    replace: false,
                    managed: false,
                    ...(error === undefined ? {} : {error}),
                };
            });

            publish([...items, ...added]);

            void advance();
        },
        retry: (key, choices) => {
            update(key, {...choices, stage: "waiting", done: 0, error: undefined});

            void advance();
        },
        cancel: key => {
            if (current?.key === key) {
                current.controller.abort();
            } else {
                update(key, {stage: "cancelled"});
            }
        },
        clear: () => publish(items.filter(isActive)),
        stop: () => {
            items = items.map(item => item.stage === "waiting" ? {...item, stage: "cancelled"} : item);

            current?.controller.abort();
        },
    };
}
