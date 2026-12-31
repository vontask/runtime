import type {ReactElement, ReactNode} from "react";

import {ApiError} from "@/api/client";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";

import {explainSession} from "./session-text";

interface NoticeProps {
    readonly tone?: "warning" | "neutral";
    readonly title: string;
    readonly children?: ReactNode;
    readonly action?: ReactNode;
}

/** A state of the session that the reader should know about while they keep working below it. */
export function SessionNotice({tone = "neutral", title, children, action}: NoticeProps): ReactElement {
    const warning: boolean = tone === "warning";

    return (
        <div className={`flex flex-wrap items-start gap-x-4 gap-y-2 rounded-sm px-3 py-2.5 ${warning ? "bg-warn-wash" : "bg-sunk"}`}>
            <div className="flex min-w-0 flex-1 basis-64 gap-2">
                {warning && <Icon name="warning" className="mt-[3px] text-warn" />}
                <div className="min-w-0">
                    <p className={`font-medium ${warning ? "text-warn" : ""}`}>{title}</p>
                    {children !== undefined && <div className="max-w-3xl text-ink-soft">{children}</div>}
                </div>
            </div>
            {action !== undefined && <div className="flex flex-wrap gap-2">{action}</div>}
        </div>
    );
}

interface RefusalProps {
    readonly error: unknown;
    readonly retry?: (() => unknown) | undefined;
    readonly action?: ReactNode;
}

/** Fills the place of something that a session could not show. */
export function SessionRefusal({error, retry, action}: RefusalProps): ReactElement {
    const {title, detail} = explainSession(error);

    return (
        <div role="alert" className="max-w-xl py-8">
            <p className="text-lead font-semibold">{title}</p>
            <p className="mt-1 text-ink-soft">{detail}</p>
            {error instanceof ApiError && error.requestId !== undefined && (
                <p className="mt-2 text-note text-ink-mute">
                    Request <code className="font-mono">{error.requestId}</code>
                </p>
            )}
            {(retry !== undefined || action !== undefined) && (
                <div className="mt-4 flex flex-wrap gap-2">
                    {retry !== undefined && (
                        <Button icon="restart" onClick={() => void retry()}>Try again</Button>
                    )}
                    {action}
                </div>
            )}
        </div>
    );
}
