import {useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {isCode, type Schema} from "@/api/client";
import {instanceTransfersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {awaitContent, beginDownload, buildContent, type DownloadSource} from "@/features/transfers/transfer-flow";
import {TransferControls, TransferProgress, TransferStatus} from "@/features/transfers/transfer-parts";
import {isFinished, isMoving, nameTransfer} from "@/features/transfers/transfer-text";
import {Button} from "@/ui/button";
import {Digest} from "@/ui/copy";
import {useToast} from "@/ui/toast";

import {buildAddress, splitPath} from "./file-path";
import {explainSession} from "./session-text";

type Transfer = Schema<"Transfer">;

export type StartDownload = (source: DownloadSource) => void;

/** Lets the browser save what an address returns, with its own progress and its own way to resume. */
function saveContent(address: string): void {
    const link: HTMLAnchorElement = document.createElement("a");

    link.href = address;
    // The server names the file.
    link.download = "";

    link.click();
}

interface DownloadState {
    readonly start: StartDownload;
    /** Transfers that began on this page, whose outcome its reader wants to see. */
    readonly begun: ReadonlySet<string>;
    readonly clear: () => void;
}

export function useDownloads(instanceId: string): DownloadState {
    const {id: workspaceId} = useWorkspace();
    const [begun, setBegunIds] = useState<ReadonlySet<string>>(new Set());
    const client = useQueryClient();
    const announce = useToast();

    async function start(source: DownloadSource): Promise<void> {
        const {path, volume, archive = false, snapshot = false} = source;

        try {
            const {id: transferId} = await beginDownload(workspaceId, instanceId, source);
            const address = {workspaceId, transferId};

            setBegunIds(previous => new Set([...previous, transferId]));
            announce(snapshot ? "Copying the file on its machine first" : "The download starts in a moment");

            await client.invalidateQueries({queryKey: [workspaceId, "transfer"]});
            await awaitContent(address, new AbortController().signal);

            saveContent(buildContent(address));
        } catch (error) {
            if (isCode(error, "transfer_unsupported") && !archive && !snapshot) {
                saveContent(buildAddress(workspaceId, instanceId, {path, volume}));
            } else if (!isCode(error, "cancelled")) {
                const {title, detail} = explainSession(error);

                announce(`${splitPath(path).name}: ${title}. ${detail}`, true);
            }
        }
    }

    return {start: source => void start(source), begun, clear: () => setBegunIds(new Set())};
}

const MOVING_PERIOD = 2000;

interface ListProps {
    readonly instanceId: string;
    readonly downloads: DownloadState;
}

/** Shows downloads from this instance that are under way, and those of this page once they have ended. */
export function DownloadList({instanceId, downloads}: ListProps): ReactElement | null {
    const {id, slug} = useWorkspace();
    const {begun, start, clear} = downloads;

    const {data} = useQuery({
        ...instanceTransfersQuery(id, instanceId),
        refetchInterval: ({state: {data: known}}) => known?.items.some(isMoving) === true ? MOVING_PERIOD : false,
    });

    const items: readonly Transfer[] = (data?.items ?? []).filter(transfer => transfer.purpose === "download"
        && (begun.has(transfer.id) || !isFinished(transfer)));

    if (items.length === 0) {
        return null;
    }

    const active: number = items.filter(item => !isFinished(item)).length;

    return (
        <section aria-label="Downloads" className="mb-5 rounded-sm bg-sunk px-3 pt-2 pb-1">
            <div className="flex min-h-7 flex-wrap items-center gap-x-3">
                <p role="status" className="mr-auto font-medium">
                    {active > 0 ? `Downloading, ${active} of ${items.length} left` : "Downloads finished"}
                </p>
                <Link
                    to="/$workspace/transfers"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                >
                    All transfers
                </Link>
                {active < items.length && <Button small tone="quiet" onClick={clear}>Clear finished</Button>}
            </div>
            <ul className="max-h-80 divide-y divide-rule overflow-y-auto">
                {items.map(item => (
                    <li key={item.id} className="py-2">
                        <DownloadRow transfer={item} start={start} />
                    </li>
                ))}
            </ul>
        </section>
    );
}

interface RowProps {
    readonly transfer: Transfer;
    readonly start: StartDownload;
}

function DownloadRow({transfer, start}: RowProps): ReactElement {
    const {digest, code, source: {path, volume, archive = false}} = transfer;
    const name: string = nameTransfer(transfer);

    return (
        <div className="flex flex-wrap items-start gap-x-4 gap-y-1">
            <div className="min-w-0 flex-1 basis-40">
                <span className="font-mono text-code break-all">{name}</span>
                {volume !== undefined && (
                    <span className="ml-2 text-note break-all text-ink-mute">in the volume {volume}</span>
                )}
                {digest !== undefined && (
                    <span className="block text-note text-ink-mute">SHA-256 <Digest value={digest} /></span>
                )}
            </div>
            <div className="min-w-0 basis-56"><TransferStatus transfer={transfer} /></div>
            <div className="basis-56 text-note text-ink-mute"><TransferProgress transfer={transfer} /></div>
            <TransferControls transfer={transfer} />
            {code === "source_changed" && path !== undefined && !archive && (
                <Button
                    small
                    aria-label={`Download a snapshot of ${name}`}
                    onClick={() => start({path, volume, snapshot: true})}
                >
                    Download a snapshot
                </Button>
            )}
        </div>
    );
}
