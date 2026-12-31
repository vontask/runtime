import type {ReactElement} from "react";

import {isCode, type Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import {ProgressBar} from "@/features/transfers/transfer-parts";
import {describeProgress} from "@/features/transfers/transfer-text";
import {Button} from "@/ui/button";
import {Status, type StatusTone} from "@/ui/status";

import {splitPath} from "./file-path";
import {isActive, type UploadItem, type UploadQueue, type UploadStage} from "./file-upload";
import {ManagedNotice} from "./managed-notice";
import type {SessionAccess} from "./session-access";
import {explainSession} from "./session-text";

const STAGES: Readonly<Record<UploadStage, readonly [StatusTone, string]>> = {
    waiting: ["waiting", "Waiting"],
    reading: ["moving", "Reading the file"],
    sending: ["moving", "Uploading"],
    finishing: ["moving", "Finishing"],
    paused: ["idle", "Paused"],
    done: ["settled", "Uploaded"],
    failed: ["failed", "Not uploaded"],
    cancelled: ["idle", "Cancelled"],
};

interface ListProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly items: readonly UploadItem[];
    readonly queue: UploadQueue;
}

export function UploadList({instance, access, items, queue}: ListProps): ReactElement | null {
    if (items.length === 0) {
        return null;
    }

    const active: number = items.filter(isActive).length;
    const failed: number = items.filter(item => item.stage === "failed").length;
    const paused: number = items.filter(item => item.stage === "paused").length;

    const summary: string = active > 0
        ? `Uploading, ${active} of ${items.length} left`
        : failed > 0
            ? `${failed} of ${items.length} not uploaded`
            : paused > 0 ? `${paused} of ${items.length} paused` : "Uploads finished";

    return (
        <section aria-label="Uploads" className="mb-5 rounded-sm bg-sunk px-3 pt-2 pb-1">
            <div className="flex min-h-7 items-center justify-between gap-3">
                <p role="status" className="font-medium">{summary}</p>
                {active + paused < items.length && (
                    <Button small tone="quiet" onClick={queue.clear}>Clear finished</Button>
                )}
            </div>
            <ul className="max-h-80 divide-y divide-rule overflow-y-auto">
                {items.map(item => (
                    <li key={item.key} className="py-2">
                        <UploadRow item={item} queue={queue} instance={instance} access={access} />
                    </li>
                ))}
            </ul>
        </section>
    );
}

interface RowProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly item: UploadItem;
    readonly queue: UploadQueue;
}

function UploadRow({item, queue, instance, access}: RowProps): ReactElement {
    const {key, file, path, volume, stage, done, rate, transfer, error} = item;
    const {name} = splitPath(path);
    const [tone, label] = STAGES[stage];
    const partial: boolean = stage === "reading" || stage === "sending" || stage === "paused";
    const managed: boolean = isCode(error, "path_managed");
    const exists: boolean = isCode(error, "file_exists");

    return (
        <>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <span className="min-w-0 flex-1 basis-40">
                    <span className="font-mono text-code break-all">{path}</span>
                    {volume !== undefined && (
                        <span className="ml-2 text-note break-all text-ink-mute">in the volume {volume}</span>
                    )}
                </span>
                <Status tone={tone}>{label}</Status>
                <span className="text-note text-ink-mute">
                    {partial ? describeProgress({done, size: file.size, rate}) : formatBytes(file.size)}
                </span>
                {stage === "sending" && transfer !== undefined && (
                    <Button small aria-label={`Pause ${name}`} onClick={() => queue.pause(key)}>Pause</Button>
                )}
                {stage === "paused" && (
                    <Button small aria-label={`Resume ${name}`} onClick={() => queue.resume(key)}>Resume</Button>
                )}
                {(isActive(item) || stage === "paused") && (
                    <Button small tone="quiet" aria-label={`Cancel ${name}`} onClick={() => queue.cancel(key)}>
                        Cancel
                    </Button>
                )}
                {stage === "cancelled" && (
                    <Button
                        small
                        tone="quiet"
                        aria-label={`Upload again: ${name}`}
                        onClick={() => queue.retry(key, {})}
                    >
                        Upload again
                    </Button>
                )}
            </div>
            {partial && (
                <ProgressBar
                    label={stage === "reading" ? `Reading ${name}` : `Uploading ${name}`}
                    done={done}
                    size={file.size}
                />
            )}
            {stage === "failed" && managed && (
                <div className="mt-1">
                    <ManagedNotice
                        instance={instance}
                        access={access}
                        path={path}
                        action={access.configure && (
                            <Button
                                small
                                tone="danger"
                                aria-label={`Replace on this instance: ${name}`}
                                onClick={() => queue.retry(key, {managed: true, replace: true})}
                            >
                                Replace on this instance
                            </Button>
                        )}
                    />
                </div>
            )}
            {stage === "failed" && !managed && (
                <div className="mt-1 flex flex-wrap items-center justify-between gap-2">
                    <p className="min-w-0 flex-1 basis-60 text-ink-soft">
                        {exists
                            ? "A file with this name already exists. Its content is lost if you replace it."
                            : `${explainSession(error).title}. ${explainSession(error).detail}`}
                    </p>
                    <Button
                        small
                        tone={exists ? "danger" : "plain"}
                        aria-label={exists ? `Replace ${name}` : `Try again: ${name}`}
                        onClick={() => queue.retry(key, exists ? {replace: true} : {})}
                    >
                        {exists ? "Replace" : "Try again"}
                    </Button>
                </div>
            )}
        </>
    );
}
