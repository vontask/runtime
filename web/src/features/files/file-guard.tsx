import {useBlocker} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {Dialog, Form} from "@/ui/dialog";

import {useMarked, type FileKeep} from "./file-keep";

interface GuardProps {
    readonly keep: FileKeep;
    /** Turns the name of an owner into the path that people know it by. */
    readonly describe: (owner: string) => string;
}

const LIST_LIMIT = 8;

/** Asks before a page with unsaved files is left. Moving among its files, folders, and versions keeps the text. */
export function FileGuard({keep, describe}: GuardProps): ReactElement | null {
    const unsaved: ReadonlySet<string> = useMarked(keep);

    const blocker = useBlocker({
        shouldBlockFn: ({current, next}) => keep.unsaved().size > 0 && current.pathname !== next.pathname,
        enableBeforeUnload: () => keep.unsaved().size > 0,
        withResolver: true,
    });

    if (blocker.status !== "blocked") {
        return null;
    }

    const names: readonly string[] = [...unsaved].map(describe);

    return (
        <Dialog open title="Leave without saving?" onClose={blocker.reset}>
            <Form
                action="Leave"
                tone="danger"
                busy={false}
                error={null}
                onSubmit={blocker.proceed}
                onCancel={blocker.reset}
                dismissal="Keep editing"
            >
                <p>The unsaved changes to {names.length === 1 ? "this file" : "these files"} are lost:</p>
                <ul className="mt-2 grid gap-1">
                    {names.slice(0, LIST_LIMIT).map(name => <li key={name} className="break-all">{name}</li>)}
                    {names.length > LIST_LIMIT && <li className="text-ink-soft">and {names.length - LIST_LIMIT} more</li>}
                </ul>
            </Form>
        </Dialog>
    );
}
