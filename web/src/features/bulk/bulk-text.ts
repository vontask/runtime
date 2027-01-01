import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import type {StatusTone} from "@/ui/status";

export type BulkAction = Schema<"BulkAction">;

type Operation = Schema<"BulkOperation">;

export const VERBS: Readonly<Record<BulkAction, string>> = {
    start: "Start",
    stop: "Stop",
    restart: "Restart",
    hold: "Hold",
    release: "Release",
    "run-hooks": "Run hooks",
};

export interface Standing {
    readonly tone: StatusTone;
    readonly label: string;
}

/** The state of a whole operation, in words that also say why it stopped. */
export function assessOperation({state, code, counts}: Operation): Standing {
    switch (state) {
        case "running":
            return {tone: "moving", label: "Running"};
        case "paused":
            return {tone: "warning", label: describePause(code)};
        case "cancelled":
            return {tone: "idle", label: "Cancelled"};
        case "finished":
            return counts.failed + counts.refused === 0
                ? {tone: "settled", label: "Finished"}
                : {tone: "failed", label: "Finished with failures"};
    }
}

function describePause(code: string | undefined): string {
    switch (code) {
        case "failure_limit":
            return "Paused after too many failures";
        case "author_refused":
            return "Paused because its author lost access";
        default:
            return "Paused";
    }
}

export const RESULTS: Readonly<Record<Schema<"BulkResultState">, Standing>> = {
    pending: {tone: "waiting", label: "Waiting"},
    running: {tone: "moving", label: "In progress"},
    succeeded: {tone: "settled", label: "Done"},
    failed: {tone: "failed", label: "Failed"},
    refused: {tone: "warning", label: "Refused"},
    skipped: {tone: "idle", label: "Skipped"},
    cancelled: {tone: "idle", label: "Cancelled"},
};

/** What somebody chose, as it was named then. */
export function describeSelection({names, instances, filter}: Schema<"BulkSummary">): string {
    const parts: readonly string[] = [
        ...names,
        ...(instances === 0 ? [] : [countNoun(instances, "chosen instance")]),
    ];

    const place: string = parts.length === 0 ? "The whole workspace" : new Intl.ListFormat("en-AU").format(parts);

    return filter === undefined ? place : `${place}, filtered`;
}
