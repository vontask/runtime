import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Status, type StatusTone} from "@/ui/status";

type Finding = Schema<"TemplateFinding">;

interface Group {
    readonly outcome: Finding["outcome"];
    readonly tone: StatusTone;
    readonly title: string;
    /** Follows a count of one, and any other count. */
    readonly summary: readonly [string, string];
    readonly note: string;
}

/** What needs a person comes first. */
const GROUPS: readonly Group[] = [
    {
        outcome: "changed",
        tone: "warning",
        title: "Works differently",
        summary: ["works differently", "work differently"],
        note: "These parts were converted, but they behave differently in Runtime or need a decision from you.",
    },
    {
        outcome: "unsupported",
        tone: "idle",
        title: "Left out",
        summary: ["left out", "left out"],
        note: "Runtime has no equivalent for these parts, so they have no effect.",
    },
    {
        outcome: "converted",
        tone: "settled",
        title: "Works as before",
        summary: ["works as before", "work as before"],
        note: "These parts were converted and need no attention.",
    },
];

/** Reports what became of every part of an Egg. The fields and messages quote the Egg and are shown as text. */
export function FindingList({report}: {readonly report: readonly Finding[]}): ReactElement {
    const groups = GROUPS
        .map(group => ({...group, findings: report.filter(({outcome}) => outcome === group.outcome)}))
        .filter(({findings}) => findings.length > 0);

    return (
        <>
            <p className="flex flex-wrap gap-x-6 gap-y-1 border-y border-rule py-3">
                {groups.map(({outcome, tone, summary, findings}) => (
                    <Status key={outcome} tone={tone}>
                        <span>
                            <strong className="font-semibold tabular-nums">{findings.length}</strong>{" "}
                            {summary[findings.length === 1 ? 0 : 1]}
                        </span>
                    </Status>
                ))}
            </p>
            {groups.map(({outcome, title, note, findings}) => (
                <details key={outcome} open={outcome !== "converted"} className="border-b border-rule py-3">
                    <summary className="w-fit font-semibold">
                        {title} <span className="ml-1 font-normal text-ink-mute">{findings.length}</span>
                    </summary>
                    <p className="mt-0.5 mb-2 max-w-2xl text-ink-mute">{note}</p>
                    <dl>
                        {findings.map(({field, message}, index) => (
                            <div
                                key={index}
                                className="grid gap-x-6 border-t border-rule py-2 sm:grid-cols-[minmax(0,15rem)_minmax(0,1fr)]"
                            >
                                <dt className="font-mono text-code break-all text-ink-soft">{field}</dt>
                                <dd className="max-w-2xl break-words">{message}</dd>
                            </div>
                        ))}
                    </dl>
                </details>
            ))}
        </>
    );
}
