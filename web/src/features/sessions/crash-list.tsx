import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {crashesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ReleaseName} from "@/features/releases/release-name";
import {formatSpan, Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {describeExit} from "./exit-text";
import {OutputText} from "./output-row";

export function CrashList({instance}: {readonly instance: Schema<"Instance">}): ReactElement {
    const {id, can} = useWorkspace();
    const {id: instanceId, applicationId: scopeId, environmentId} = instance;
    const {data, error, refetch} = useQuery(crashesQuery(id, instanceId));
    const readable: boolean = can("console.read", {scopeId, environmentId, instanceId});

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="the crashes of this instance" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={2} label="Loading crashes" />;
    }

    if (data.items.length === 0) {
        return <p className="py-2 text-ink-mute">No crash has been recorded.</p>;
    }

    return (
        <>
            {!readable && (
                <p className="mb-2 text-ink-mute">
                    An application may write anything to its output, so reading what it wrote before a crash needs
                    permission to read its console.
                </p>
            )}
            <ol className="border-t border-edge">
                {data.items.map(crash => <CrashItem key={crash.id} crash={crash} readable={readable} />)}
            </ol>
        </>
    );
}

interface ItemProps {
    readonly crash: Schema<"Crash">;
    readonly readable: boolean;
}

function CrashItem({crash, readable}: ItemProps): ReactElement {
    const {at, startedAt, exitCode, restarted, releaseId, output = ""} = crash;

    return (
        <li className="border-b border-rule py-2.5">
            <div className="flex flex-wrap items-baseline gap-x-4 gap-y-0.5">
                <span className="font-medium">{describeExit(crash)}</span>
                <span className="font-mono text-note text-ink-soft">code {exitCode}</span>
                <Status tone={restarted ? "settled" : "failed"}>{restarted ? "Restarted" : "Left stopped"}</Status>
                <span className="text-ink-mute sm:ml-auto"><Moment at={at} /></span>
            </div>
            <p className="text-note text-ink-mute">
                {startedAt !== undefined && `It had been running for ${formatSpan(startedAt, at, 0)}`}
                {startedAt !== undefined && releaseId !== undefined && " on "}
                {startedAt === undefined && releaseId !== undefined && "It was running "}
                {releaseId !== undefined && <ReleaseName releaseId={releaseId} />}
                {(startedAt !== undefined || releaseId !== undefined) && "."}
            </p>
            {readable && output === "" && <p className="text-note text-ink-mute">No output was recorded.</p>}
            {readable && output !== "" && (
                <details className="mt-1">
                    <summary className="w-fit text-ink-soft hover:text-ink">
                        Last output<span className="sr-only"> before the crash with code {exitCode}</span>
                    </summary>
                    <div
                        role="region"
                        aria-label="Last output before the crash"
                        tabIndex={0}
                        className="mt-2 max-h-80 overflow-auto rounded-sm bg-sunk px-3 py-2"
                    >
                        <pre
                            dir="ltr"
                            className="font-mono text-code wrap-anywhere whitespace-pre-wrap [tab-size:8] [unicode-bidi:isolate]"
                        >
                            {output.split(/\r?\n/).map((line, index) => (
                                <span key={index} className="block min-h-5"><OutputText text={line} needle="" /></span>
                            ))}
                        </pre>
                    </div>
                </details>
            )}
        </li>
    );
}
