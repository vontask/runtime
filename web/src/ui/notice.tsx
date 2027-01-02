import type {ReactElement, ReactNode} from "react";

import {ApiError, isCode} from "@/api/client";

import {Button} from "./button";
import {Icon, type IconName} from "./icon";

interface EmptyProps {
    readonly title: string;
    readonly children?: ReactNode;
    readonly action?: ReactNode;
}

/** Names what is missing and offers the way to start. */
export function Empty({title, children, action}: EmptyProps): ReactElement {
    return (
        <div className="max-w-xl py-6">
            <p className="text-lead font-semibold">{title}</p>
            {children !== undefined && <div className="mt-1 text-ink-soft">{children}</div>}
            {action !== undefined && <div className="mt-4 flex flex-wrap gap-2">{action}</div>}
        </div>
    );
}

interface Explanation {
    readonly icon: IconName;
    readonly title: string;
    readonly detail: string;
}

function explainFailure(error: unknown, subject: string): Explanation {
    if (isCode(error, "forbidden")) {
        return {
            icon: "lock",
            title: `You don't have access to ${subject}`,
            detail: "Ask a workspace administrator to give you access.",
        };
    }

    if (isCode(error, "not_found")) {
        return {
            icon: "search",
            title: `Could not find ${subject}`,
            detail: "It may have been removed, or you may not have access to it.",
        };
    }

    if (isCode(error, "unreachable")) {
        return {
            icon: "warning",
            title: "The Runtime server isn't answering",
            detail: "Running applications are not affected by this.",
        };
    }

    return {
        icon: "warning",
        title: `Could not load ${subject}`,
        detail: error instanceof Error ? error.message : "The request failed.",
    };
}

interface FailureProps {
    readonly error: unknown;
    /** Completes "Could not load", such as "this deployment". */
    readonly subject: string;
    readonly retry?: () => unknown;
}

export function Failure({error, subject, retry}: FailureProps): ReactElement {
    const {icon, title, detail} = explainFailure(error, subject);

    return (
        <div role="alert" className="flex max-w-xl gap-3 py-6">
            <Icon name={icon} size={20} className="mt-0.5 text-warn" />
            <div>
                <p className="text-lead font-semibold">{title}</p>
                <p className="mt-1 text-ink-soft">{detail}</p>
                {error instanceof ApiError && error.requestId !== undefined && (
                    <p className="mt-2 text-note text-ink-mute">
                        Request <code className="font-mono">{error.requestId}</code>
                    </p>
                )}
                {retry !== undefined && !isCode(error, "forbidden", "not_found") && (
                    <Button className="mt-4" icon="restart" onClick={() => void retry()}>Try again</Button>
                )}
            </div>
        </div>
    );
}

/** A rejected action, shown beside the control that caused it. */
export function Refusal({error}: {readonly error: unknown}): ReactElement | null {
    if (error === null || error === undefined) {
        return null;
    }

    return (
        <p role="alert" className="flex gap-2 rounded-sm bg-fail-wash px-3 py-2 text-fail">
            <Icon name="warning" className="mt-0.5" />
            <span className="min-w-0 break-words">
                {error instanceof Error ? error.message : "The request failed."}
            </span>
        </p>
    );
}

interface CalloutProps {
    readonly tone?: "failed" | "warning" | "neutral";
    readonly children: ReactNode;
}

const CALLOUTS = {
    failed: "bg-fail-wash text-fail",
    warning: "bg-warn-wash text-warn",
    neutral: "bg-sunk text-ink-soft",
} as const;

export function Callout({tone = "neutral", children}: CalloutProps): ReactElement {
    return (
        <div className={`flex gap-2 rounded-sm px-3 py-2 ${CALLOUTS[tone]}`}>
            {tone !== "neutral" && <Icon name="warning" className="mt-0.5" />}
            <div className="min-w-0 flex-1">{children}</div>
        </div>
    );
}

/** The code behind a message, small and below the words. People search for it and quote it in a report. */
export function CodeNote({code}: {readonly code: string}): ReactElement {
    return <span className="block text-note">Code: <code className="font-mono">{code}</code></span>;
}

interface PendingProps {
    readonly rows?: number;
    readonly label?: string;
}

/** Ruled lines where rows will appear, so arriving data does not move the page. */
export function Pending({rows = 4, label = "Loading"}: PendingProps): ReactElement {
    return (
        <div role="status" aria-label={label} className="animate-breathe">
            {Array.from({length: rows}, (_, index) => (
                <div key={index} className="flex h-9 items-center gap-4 border-b border-rule">
                    <span className="h-2.5 rounded-xs bg-rule" style={{width: `${28 + ((index * 17) % 24)}%`}} />
                    <span className="h-2.5 w-[12%] rounded-xs bg-rule" />
                </div>
            ))}
        </div>
    );
}
