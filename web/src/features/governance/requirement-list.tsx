import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Glyph, type StatusTone} from "@/ui/status";

import {PolicyPlace} from "./policy-place";
import {countApprovals, listConditions, nameReviewers, POLICY_KINDS, type PersonNames} from "./policy-text";

type Requirement = Schema<"Requirement">;

function describeProgress({kind, approvals, received, met, overridden}: Requirement): string {
    if (overridden === true) {
        return `${countApprovals(approvals)}, overridden`;
    }

    if (!met && received >= approvals) {
        return `${received} of ${countApprovals(approvals)}, so somebody else has to ${POLICY_KINDS[kind].carrier},`;
    }

    // More people may approve than are needed, and the surplus says nothing about this requirement.
    return received === 0
        ? `${countApprovals(approvals)} needed`
        : `${Math.min(received, approvals)} of ${countApprovals(approvals)}`;
}

function assess({met, overridden}: Requirement): StatusTone {
    if (overridden === true) {
        return "warning";
    }

    return met ? "settled" : "waiting";
}

interface ListProps {
    readonly requirements: readonly Requirement[];
    readonly names: PersonNames;
    /** How many people approved what would happen now, whether or not each one counts. */
    readonly approvers?: number;
}

/** Each policy that decides is a requirement of its own, because their settings are never merged. */
export function RequirementList({requirements, names, approvers = 0}: ListProps): ReactElement {
    return (
        <ul aria-label="Requirements" className="border-t border-edge">
            {requirements.map(requirement => {
                const {policyId, kind, reviewers, mandatory, received} = requirement;
                const uncounted: number = approvers - received;

                return (
                    <li
                        key={policyId}
                        className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 border-b border-rule py-2.5"
                    >
                        <span className="mt-[5px]"><Glyph tone={assess(requirement)} /></span>
                        <div className="min-w-0">
                            <p>
                                <span className="font-semibold">{describeProgress(requirement)}</span>
                                <span className="text-ink-soft"> from {nameReviewers(reviewers, names)}</span>
                            </p>
                            {listConditions(requirement, kind).length > 0 && (
                                <p className="text-ink-soft">{listConditions(requirement, kind).join(" ")}</p>
                            )}
                            {uncounted > 0 && (
                                <p className="text-ink-soft">
                                    {uncounted === 1 ? "1 other approval does" : `${uncounted} other approvals do`} not
                                    count here, because of who gave {uncounted === 1 ? "it" : "them"}.
                                </p>
                            )}
                            <p className="text-note text-ink-mute">
                                {POLICY_KINDS[kind].label} policy on <PolicyPlace policy={requirement} />
                                {mandatory && ". Mandatory"}
                            </p>
                        </div>
                    </li>
                );
            })}
        </ul>
    );
}
