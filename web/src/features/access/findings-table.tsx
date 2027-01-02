import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {labelRole} from "@/features/settings/roles";
import {DataTable} from "@/ui/data-table";
import {Icon} from "@/ui/icon";
import {Status} from "@/ui/status";

import {describeReason, summarisePermissions, targetLabel} from "./access-text";
import {usePlaceName} from "./place-name";

type Finding = Schema<"AccessFinding">;
type Reason = Schema<"AccessReason">;

const SHOWN = 3;

const PROBLEMS: Partial<Record<Reason["effect"], string>> = {
    waiting: "Waits for approval",
    no_effect: "No effect",
    rejected: "Rejected",
};

interface TableProps {
    readonly items: readonly Finding[];
    readonly search: string;
}

/** Who can do what, where, and why: one row for each person and place. */
export function FindingsTable({items, search}: TableProps): ReactElement {
    const placeName = usePlaceName();
    const needle: string = search.trim().toLowerCase();

    function describeTarget({target}: Finding): string {
        return target.kind === "scope" ? placeName(target.id, target.name) : targetLabel(target);
    }

    const matches: readonly Finding[] = items.filter(finding =>
        `${finding.subject.name} ${describeTarget(finding)}`.toLowerCase().includes(needle));

    if (matches.length === 0) {
        return <p className="py-3 text-ink-soft">Nothing here matches “{search}”.</p>;
    }

    return (
        <DataTable
            label="Access findings"
            rows={matches}
            identify={({subject, target}) => `${subject.kind}:${subject.id}:${target.kind}:${target.id}`}
            describe={finding => `${finding.subject.name} on ${describeTarget(finding)}`}
            order="who"
            columns={[
                {
                    key: "who",
                    label: "Who",
                    sort: ({subject}) => subject.name,
                    render: ({subject}) => (
                        <>
                            <span className="font-medium">{subject.name}</span>
                            {subject.kind === "token" && (
                                <span className="block text-note text-ink-mute">API token</span>
                            )}
                        </>
                    ),
                },
                {
                    key: "where",
                    label: "Where",
                    sort: describeTarget,
                    render: finding => (
                        <>
                            <span className="break-words">{describeTarget(finding)}</span>
                            {finding.target.kind === "instance" && (
                                <span className="block text-note text-ink-mute">Instance</span>
                            )}
                        </>
                    ),
                },
                {key: "can", label: "Can do", render: ({permissions}) => <Abilities permissions={permissions} />},
                {
                    key: "why",
                    label: "Why",
                    render: ({reasons}) => (
                        <ul className="grid gap-1">
                            {reasons.map((reason, index) => (
                                <li key={`${reason.grantId}:${reason.state}:${index}`}>
                                    <Cause reason={reason} />
                                </li>
                            ))}
                        </ul>
                    ),
                },
            ]}
        />
    );
}

function Disclosure({summary, children}: {readonly summary: ReactNode; readonly children: ReactNode}): ReactElement {
    return (
        <details className="group">
            <summary className="flex cursor-pointer list-none items-start gap-1 [&::-webkit-details-marker]:hidden">
                <Icon name="down" size={12} className="mt-1 shrink-0 -rotate-90 text-ink-mute group-open:rotate-0" />
                {summary}
            </summary>
            <div className="pl-4 text-note text-ink-soft">{children}</div>
        </details>
    );
}

/** The role and where it was given. Approval and the way it reaches this place are one press away. */
function Cause({reason}: {readonly reason: Reason}): ReactElement {
    const placeName = usePlaceName();
    const {role, roleName, scope, effect, membership} = reason;

    const place: string = scope === undefined
        ? "this instance"
        : scope.kind === "root" ? "the whole workspace" : placeName(scope.id, scope.name);

    const problem: string | undefined = PROBLEMS[effect];

    return (
        <Disclosure
            summary={(
                <span className="flex flex-wrap items-center gap-x-2">
                    <span>{labelRole(role, roleName)} on {place}</span>
                    {problem !== undefined && <Status tone="waiting">{problem}</Status>}
                </span>
            )}
        >
            <p>{describeReason(reason, place)}</p>
            {membership?.map((item, step) => (
                <p key={`${item.scope.id}:${item.cause}:${step}`} className="text-ink-mute">
                    {item.path.map(part => placeName(part.id, part.name)).at(-1)}
                    {item.cause === "home" ? ", where it lives" : ", which includes it"}
                </p>
            ))}
        </Disclosure>
    );
}

function Abilities({permissions}: {readonly permissions: readonly Schema<"Permission">[]}): ReactElement {
    if (permissions.length === 0) {
        return <Status tone="waiting">Nothing yet</Status>;
    }

    if (permissions.length <= SHOWN) {
        return <span className="break-words">{summarisePermissions(permissions)}</span>;
    }

    return (
        <Disclosure
            summary={(
                <span>
                    {summarisePermissions(permissions.slice(0, SHOWN))}, and {permissions.length - SHOWN} more
                </span>
            )}
        >
            <p>{summarisePermissions(permissions.slice(SHOWN))}</p>
        </Disclosure>
    );
}
