import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import {labelRole} from "@/features/settings/roles";

/** One line of things worth a look. Each is a count, so it takes no more room than it needs. */
export function AccessSummary({summary}: {readonly summary: Schema<"AccessSummary">}): ReactElement {
    const {peopleWithoutAccess, unusedRoles, futureMemberGrants, waitingRequests} = summary;

    const facts: readonly (readonly [string, string])[] = [
        ["Members without access", String(peopleWithoutAccess)],
        [
            "Unused roles",
            unusedRoles.length === 0 ? "0" : unusedRoles.map(({role, name}) => labelRole(role, name)).join(", "),
        ],
        ["Access that reaches later members", countNoun(futureMemberGrants, "role")],
        ["Waiting for approval", String(waitingRequests)],
    ];

    return (
        <dl className="mb-5 flex flex-wrap gap-x-8 gap-y-1 border-b border-rule pb-3">
            {facts.map(([label, value]) => (
                <div key={label} className="flex gap-2">
                    <dt className="text-ink-mute">{label}</dt>
                    <dd className="font-medium">{value}</dd>
                </div>
            ))}
        </dl>
    );
}
