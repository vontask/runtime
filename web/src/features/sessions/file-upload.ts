import {api, ApiError, isCode, settle, unwrap, type Schema} from "@/api/client";
import type {FileAddress} from "@/api/queries";
import {digestFile, retry} from "@/features/assets/asset-upload";
import {sendBody} from "@/features/transfers/send-body";
import {createMeter, sendContent} from "@/features/transfers/transfer-flow";

import {buildAddress, joinPath} from "./file-path";

type Change = Schema<"FileChange">;
type FileEntry = Schema<"FileEntry">;
type Transfer = Schema<"Transfer">;

export interface UploadChoices {
    readonly replace: boolean;
    readonly managed: boolean;
}

export type UploadStage =
    | "waiting"
    | "reading"
    | "sending"
    | "finishing"
    | "paused"
    | "done"
    | "failed"
    | "cancelled";

export interface UploadItem extends UploadChoices {
    readonly key: number;
    readonly file: File;
    readonly path: string;
    /** Undefined for the live directory. */
    readonly volume: string | undefined;
    readonly stage: UploadStage;
    readonly done: number;
    /** Bytes for each second. */
    readonly rate: number;
    /** Calculated once, because reading a large file again takes minutes. */
    readonly digest?: string;
    /** Missing before the upload has begun, and for an agent that cannot resume one. */
    readonly transfer?: string;
    readonly error?: unknown;
}

export interface UploadQueue {
    readonly read: () => readonly UploadItem[];
    readonly watch: (listener: () => void) => () => void;
    readonly add: (folder: FileAddress, files: readonly File[], entries: ReadonlyMap<string, FileEntry>) => void;
    readonly retry: (key: number, choices: Partial<UploadChoices>) => void;
    readonly pause: (key: number) => void;
    readonly resume: (key: number) => void;
    readonly cancel: (key: number) => void;
    readonly clear: () => void;
    /** Stops sending. What the machine has received stays there, so choosing the same file again continues. */
    readonly stop: () => void;
}

const ACTIVE: ReadonlySet<UploadStage> = new Set(["waiting", "reading", "sending", "finishing"]);

export function isActive({stage}: UploadItem): boolean {
    return ACTIVE.has(stage);
}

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

    function find(key: number): UploadItem | undefined {
        return items.find(item => item.key === key);
    }

    function track(key: number, size: number): (done: number) => void {
        const measure = createMeter();

        return done => update(key, {done, rate: measure(done), stage: done >= size ? "finishing" : "sending"});
    }

    /** Sends a file in one request, to an agent that knows nothing of transfers. */
    async function deliver(item: UploadItem, digest: string, signal: AbortSignal): Promise<void> {
        const {key, file, path, volume, replace, managed} = item;
        const query = new URLSearchParams({replace: String(replace), managed: String(managed), digest});

        try {
            await sendBody<Change>({
                address: `${buildAddress(workspaceId, instanceId, {path, volume})}&${query}`,
                body: file,
                report: track(key, file.size),
                signal,
            });
        } catch (exception) {
            // Nobody knows how far the machine came, and nothing can be continued.
            throw isCode(exception, "unreachable")
                ? new ApiError("session_lost", "The upload was interrupted.", 0)
                : exception;
        }
    }

    function begin({file, path, volume, replace, managed}: UploadItem, digest: string): Promise<Transfer> {
        return unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/transfers", {
            params: {path: {workspaceId, instanceId}, query: {volume}},
            body: {direction: "upload", path, size: file.size, digest, replace, managed},
        }));
    }

    async function send(item: UploadItem, signal: AbortSignal): Promise<void> {
        const {key, file} = item;

        let {digest} = item;

        if (digest === undefined) {
            update(key, {stage: "reading"});

            digest = await digestFile(file, ({done}) => update(key, {done}), signal);

            update(key, {digest});
        }

        signal.throwIfAborted();
        update(key, {stage: "sending", done: 0});

        let transfer: Transfer;

        try {
            // A cancellation needs the ID that the answer holds, so this request is never aborted.
            transfer = await retry(() => begin(item, digest), signal);
        } catch (exception) {
            if (!isCode(exception, "transfer_unsupported")) {
                throw exception;
            }

            await deliver(item, digest, signal);

            return;
        }

        const {id: transferId, state, received} = transfer;

        update(key, {transfer: transferId, done: received});
        signal.throwIfAborted();

        // The same file was chosen again, or its upload was paused here.
        if (state === "paused") {
            await unwrap(api.POST("/workspaces/{workspaceId}/transfers/{transferId}/resume", {
                params: {path: {workspaceId, transferId}},
            }));
        }

        await sendContent({workspaceId, transferId}, file, track(key, file.size), signal);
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
            await send(next, controller.signal);

            update(key, {stage: "done", done: next.file.size, rate: 0});
            onStored();
        } catch (error) {
            conclude(key, controller.signal, error);
        }

        current = undefined;

        void advance();
    }

    function conclude(key: number, {aborted, reason}: AbortSignal, error: unknown): void {
        if (reason === "pause" || (!aborted && isCode(error, "transfer_paused"))) {
            update(key, {stage: "paused", rate: 0});
        } else if (aborted || isCode(error, "cancelled")) {
            update(key, {stage: "cancelled", rate: 0});
        } else {
            update(key, {stage: "failed", rate: 0, error});
        }

        if (reason === "cancel") {
            void discard(key);
        }
    }

    /** Deletes what the machine has received. If that fails, the transfer expires by itself. */
    async function discard(key: number): Promise<void> {
        const transferId: string | undefined = find(key)?.transfer;

        if (transferId === undefined) {
            return;
        }

        try {
            await settle(api.DELETE("/workspaces/{workspaceId}/transfers/{transferId}", {
                params: {path: {workspaceId, transferId}},
            }));
        } catch (error) {
            if (isCode(error, "transfer_placing", "transfer_ended")) {
                update(key, {stage: "failed", error});
            }
        }
    }

    async function hold(key: number, transferId: string): Promise<void> {
        try {
            await unwrap(api.POST("/workspaces/{workspaceId}/transfers/{transferId}/pause", {
                params: {path: {workspaceId, transferId}},
            }));
        } catch {
            // It has ended or cannot be reached, which the upload itself notices and explains.
            return;
        }

        if (current?.key === key) {
            current.controller.abort("pause");
        }
    }

    function restart(key: number, change: Partial<UploadChoices>): void {
        update(key, {...change, stage: "waiting", done: 0, error: undefined});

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
                    rate: 0,
                    replace: false,
                    managed: false,
                    ...(error === undefined ? {} : {error}),
                };
            });

            publish([...items, ...added]);

            void advance();
        },
        retry: restart,
        pause: key => {
            const transferId: string | undefined = find(key)?.transfer;

            if (transferId !== undefined) {
                void hold(key, transferId);
            }
        },
        resume: key => restart(key, {}),
        cancel: key => {
            if (current?.key === key) {
                current.controller.abort("cancel");

                return;
            }

            update(key, {stage: "cancelled"});

            void discard(key);
        },
        clear: () => publish(items.filter(item => isActive(item) || item.stage === "paused")),
        stop: () => {
            items = items.map(item => item.stage === "waiting" ? {...item, stage: "cancelled"} : item);

            current?.controller.abort("stop");
        },
    };
}
