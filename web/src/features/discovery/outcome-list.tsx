import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import {Status} from "@/ui/status";

import type {FoundFile} from "./file-text";

type Outcome = Schema<"FileOutcome">;

interface ListProps {
    readonly files: readonly FoundFile[];
    readonly outcomes: readonly Outcome[];
}

function describeOthers(count: number): string {
    return count === 0
        ? "No other application receives it."
        : `${countNoun(count, "other application")} ${count === 1 ? "receives" : "receive"} it as well.`;
}

/** Says what became of every file, refusals first. */
export function OutcomeList({files, outcomes}: ListProps): ReactElement {
    const lookup = new Map(files.map(file => [file.id, file]));

    const ordered: readonly Outcome[] = [...outcomes]
        .sort((left, right) => Number(left.accepted) - Number(right.accepted));

    return (
        <ul className="border-t border-rule">
            {ordered.map(({fileId, accepted, code, message, otherApplications}) => (
                <li key={fileId} className="border-b border-rule py-2">
                    <span className="font-mono text-code font-semibold break-all">{lookup.get(fileId)?.path}</span>
                    <span className="block text-note text-ink-mute">{lookup.get(fileId)?.instanceName}</span>
                    {!accepted && (
                        <>
                            <Status tone="warning">Refused</Status>
                            <span className="block text-note text-ink-soft">{message ?? code}</span>
                        </>
                    )}
                    {accepted && otherApplications !== undefined && (
                        <span className="block text-note text-ink-soft">{describeOthers(otherApplications)}</span>
                    )}
                </li>
            ))}
        </ul>
    );
}
