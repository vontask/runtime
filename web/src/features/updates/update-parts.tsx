import {useQuery} from "@tanstack/react-query";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {versionQuery} from "@/api/queries";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Callout} from "@/ui/notice";

import {isOutdated} from "./update-state";

export function Fact({label, children}: {readonly label: string; readonly children: ReactNode}): ReactElement {
    return (
        <div className="grid gap-x-6 border-b border-rule py-2 sm:grid-cols-[14rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words">{children}</dd>
        </div>
    );
}

export function Notices({items}: {readonly items: readonly Schema<"UpdateNotice">[]}): ReactElement | null {
    if (items.length === 0) {
        return null;
    }

    return (
        <ul className="grid gap-2">
            {items.map(({code, message, count}) => (
                <li key={code}>
                    <Callout tone="warning">
                        {message}
                        {count !== undefined
                            && ` (${count.toLocaleString("en-AU")} ${count === 1 ? "agent" : "agents"})`}
                        {" "}<code className="font-mono text-note">{code}</code>
                    </Callout>
                </li>
            ))}
        </ul>
    );
}

/** What became of a failed component and what a person has to do, with the commands in order. */
export function Remedy({remedy}: {readonly remedy: Schema<"UpdateRemedy">}): ReactElement {
    const {automatic, message, instructions} = remedy;

    return (
        <div className="grid min-w-0 gap-2">
            <Callout tone={automatic ? "neutral" : "warning"}>{message}</Callout>
            {instructions.length > 0 && (
                <ol className="grid min-w-0 list-decimal gap-2 pl-5" aria-label="Recovery steps">
                    {instructions.map(({text, command}, index) => (
                        <li key={index} className="min-w-0">
                            <p>{text}</p>
                            {command !== undefined && (
                                <div className="mt-1 max-w-3xl"><Snippet value={command} label="Copy the command" /></div>
                            )}
                        </li>
                    ))}
                </ol>
            )}
        </div>
    );
}

export function Replacing(): ReactElement {
    return (
        <div role="status">
            <Callout>
                The control plane does not answer for the moment, which is expected while it is replaced. This page
                keeps asking and continues when it answers. Managed applications keep running.
            </Callout>
        </div>
    );
}

interface ReloadProps {
    readonly serverVersion?: string | undefined;
    /** The server was replaced after this page loaded, even if the version it first read was already the new one. */
    readonly replaced?: boolean;
}

/** The dashboard is part of the server, so one that was loaded before an update is older than the server. */
export function ReloadOffer({serverVersion, replaced = false}: ReloadProps): ReactElement | null {
    const {data} = useQuery({...versionQuery, gcTime: Infinity});

    if (!replaced && !isOutdated(data?.version, serverVersion)) {
        return null;
    }

    return (
        <div role="status" className="mb-6">
            <Callout>
                Runtime was updated while this page was open. Reload to use the new dashboard.
                <Button small className="ml-3" onClick={() => window.location.reload()}>Reload</Button>
            </Callout>
        </div>
    );
}
