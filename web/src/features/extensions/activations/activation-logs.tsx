import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Failure, Pending} from "@/ui/notice";

import {activationLogsQuery} from "./activation-queries";
import {clockTime} from "../extensions-text";

function levelClass(level: Schema<"ExtensionLogLevel">): string {
    switch (level) {
        case "error":
            return "text-fail";
        case "warn":
            return "text-warn";
        default:
            return "text-ink-mute";
    }
}

/** The most recent bounded log lines of one activation. */
export function ActivationLogs({activationId}: {readonly activationId: string}): ReactElement {
    const {id} = useWorkspace();
    const logs = useQuery(activationLogsQuery(id, activationId));

    if (logs.error !== null && logs.data === undefined) {
        return <Failure error={logs.error} subject="the plugin logs" retry={logs.refetch} />;
    }

    if (logs.data === undefined) {
        return <Pending rows={3} label="Loading logs" />;
    }

    const count: number = logs.data.items.length;

    const summary: string = count === 0
        ? "Log lines appear here when the plugin writes them. They are kept for 7 days."
        : count === 1
            ? "The most recent line. Lines are kept for 7 days."
            : `The ${count} most recent lines. Lines are kept for 7 days.`;

    return (
        <div>
            <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-note text-ink-mute">{summary}</p>
                <Button small icon="restart" busy={logs.isFetching} onClick={() => void logs.refetch()}>
                    Refresh
                </Button>
            </div>
            {logs.data.items.length > 0 && (
                <ul className="mt-3 max-h-96 overflow-y-auto rounded-md border border-rule bg-sunk font-mono text-code">
                    {logs.data.items.map(line => (
                        <li key={line.id} className="flex gap-3 border-b border-rule px-3 py-1.5 last:border-b-0">
                            <span className="shrink-0 text-ink-mute">{clockTime(line.at)}</span>
                            <span className={`w-11 shrink-0 font-semibold uppercase ${levelClass(line.level)}`}>
                                {line.level}
                            </span>
                            <span className="min-w-0 break-words whitespace-pre-wrap">{line.message}</span>
                        </li>
                    ))}
                </ul>
            )}
        </div>
    );
}
