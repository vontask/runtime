import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Callout} from "@/ui/notice";

import type {Matter} from "./matter";
import {joinNames} from "./policy-text";
import {findLapses, listApprovers, type Barrier, type Lapse} from "./standing";

const BARRIERS: Readonly<Record<Exclude<Barrier["kind"], "unneeded">, string>> = {
    permission: "You can read this but not approve it. Reviewing requires permission to review in every application and "
        + "environment it changes.",
    author: "This is your own change, so somebody else has to approve it.",
    reviewers: "Your approval would not count. Each policy here names its reviewers, and you are not one of them.",
    approved: "You approved this.",
    blocked: "It cannot be approved until the problems above are solved.",
};

/** Says why the reader has no Approve button, instead of leaving them to guess. */
export function BarrierNote({barrier}: {readonly barrier: Barrier | undefined}): ReactElement | null {
    if (barrier === undefined || barrier.kind === "unneeded") {
        return null;
    }

    return <p className="mt-2 text-ink-soft">{BARRIERS[barrier.kind]}</p>;
}

interface LapseProps {
    readonly decisions: readonly Schema<"Decision">[];
    readonly readiness: Schema<"ApprovalReadiness">;
}

const CAUSES: Readonly<Record<Lapse, string>> = {
    content: "The change itself is different from what they approved.",
    impact: "Its effect is different from what they approved, usually because something else was published since.",
};

/** Explains approvals that were lost, unless the same people have approved again. */
export function LapseNote({decisions, readiness}: LapseProps): ReactElement | null {
    const lapses: ReadonlyMap<string, Lapse> = findLapses(decisions, readiness);
    const approvers: ReadonlySet<string> = listApprovers(decisions, readiness);
    const lost = decisions.filter(({id, personId}) => lapses.has(id) && !approvers.has(personId));
    const names: readonly string[] = [...new Map(lost.map(({personId, actor}) => [personId, actor.name])).values()];
    const cause: Lapse | undefined = lapses.get(lost.at(-1)?.id ?? "");

    if (cause === undefined) {
        return null;
    }

    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">
                    {names.length === 1 ? "An approval no longer counts" : `${names.length} approvals no longer count`}
                </p>
                <p>
                    {CAUSES[cause]} {joinNames(names)}{" "}
                    {names.length === 1 ? "has" : "have"} to review it again.
                </p>
            </Callout>
        </div>
    );
}

interface MovedProps {
    readonly kind: Matter["kind"];
    readonly onAccept: () => void;
}

/** Stops an approval of something the reader has not seen, because the page can change while it is open. */
export function MovedNote({kind, onAccept}: MovedProps): ReactElement {
    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">This changed while you had it open</p>
                <p>
                    {kind === "proposal"
                        ? "The page shows what it would do now."
                        : "The page shows the present state."}{" "}
                    Review it again before you approve.
                </p>
                <Button small className="mt-2" onClick={onAccept}>I have reviewed it again</Button>
            </Callout>
        </div>
    );
}
