import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import {describePlace, explainEvidence} from "@/features/loop/finding-text";
import {Status} from "@/ui/status";

import type {FoundFile} from "./file-text";

const CREDENTIALS = "The file seems to hold credentials. Open it to review what was recognised.";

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

/** Whether the agent has been asked to upload a file before it can be imported. */
export function needsUpload({accepted, code}: Outcome): boolean {
    return !accepted && code === "needs_upload";
}

/** Says what became of every file, refusals first. */
export function OutcomeList({files, outcomes}: ListProps): ReactElement {
    const lookup = new Map(files.map(file => [file.id, file]));

    const ordered: readonly Outcome[] = [...outcomes]
        .sort((left, right) => Number(left.accepted) - Number(right.accepted));

    return (
        <ul className="border-t border-rule">
            {ordered.map(outcome => {
                const {fileId, accepted, code, message, findings = [], otherApplications} = outcome;
                const uploading: boolean = needsUpload(outcome);

                return (
                    <li key={fileId} className="border-b border-rule py-2">
                        <span className="font-mono text-code font-semibold break-all">{lookup.get(fileId)?.path}</span>
                        <span className="block text-note text-ink-mute">{lookup.get(fileId)?.instanceName}</span>
                        {uploading && (
                            <>
                                <Status tone="moving">Uploading</Status>
                                <span className="block text-note text-ink-soft">
                                    The machine uploads the file as an asset first. Import it again once that is done.
                                </span>
                            </>
                        )}
                        {!accepted && !uploading && (
                            <>
                                <Status tone="warning">Refused</Status>
                                <span className="block text-note text-ink-soft">
                                    {code === "credentials_detected" ? CREDENTIALS : message ?? code}
                                </span>
                                {findings.length > 0 && (
                                    <ul className="mt-1 text-note text-ink-soft">
                                        {findings.map((finding, index) => (
                                            <li key={index}>
                                                <span className="font-mono break-all">{describePlace(finding)}</span>
                                                {". "}{explainEvidence(finding.kind)}
                                            </li>
                                        ))}
                                    </ul>
                                )}
                            </>
                        )}
                        {accepted && otherApplications !== undefined && (
                            <span className="block text-note text-ink-soft">{describeOthers(otherApplications)}</span>
                        )}
                    </li>
                );
            })}
        </ul>
    );
}
