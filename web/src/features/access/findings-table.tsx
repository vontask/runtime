import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Status} from "@/ui/status";

import {describeMembership, describeReason, summarisePermissions, targetLabel} from "./access-text";

type Finding = Schema<"AccessFinding">;

const SHOWN = 4;

/** Who can do what, where, and why: one row for each person and place. */
export function FindingsTable({items}: {readonly items: readonly Finding[]}): ReactElement {
    const [search, setSearchText] = useState("");
    const [order, setSortOrder] = useState<"person" | "place">("person");
    const needle: string = search.trim().toLowerCase();

    const matches: readonly Finding[] = items
        .filter(({subject, target}) => `${subject.name} ${targetLabel(target)}`.toLowerCase().includes(needle))
        .toSorted((left, right) => order === "person"
            ? left.subject.name.localeCompare(right.subject.name)
            : targetLabel(left.target).localeCompare(targetLabel(right.target)));

    return (
        <>
            <div className="mb-2 flex flex-wrap gap-2">
                <Input
                    type="search"
                    aria-label="Find in these results"
                    placeholder="Find a person or place"
                    className="max-w-64"
                    value={search}
                    onChange={event => setSearchText(event.target.value)}
                />
                <select
                    aria-label="Sort by"
                    className="rounded-sm border border-edge bg-sunk px-2"
                    value={order}
                    onChange={event => setSortOrder(event.target.value as "person" | "place")}
                >
                    <option value="person">Sort by person</option>
                    <option value="place">Sort by place</option>
                </select>
            </div>
            {matches.length === 0 && <p className="py-3 text-ink-soft">Nothing here matches “{search}”.</p>}
            {matches.length > 0 && (
                <Ledger label="Access findings" columns={["Who", "Where", "Can do", "Why"]}>
                    {matches.map(({subject, target, permissions, reasons}) => (
                        <tr key={`${subject.kind}:${subject.id}:${target.kind}:${target.id}`}>
                            <Cell>
                                <span className="font-medium">{subject.name}</span>
                                {subject.kind === "token" && (
                                    <span className="block text-note text-ink-mute">API token</span>
                                )}
                            </Cell>
                            <Cell label="Where">
                                <span className="font-medium break-words">{targetLabel(target)}</span>
                                <span className="block text-note text-ink-mute">
                                    {target.kind === "instance"
                                        ? "Instance"
                                        : target.scopeKind === "root" ? "Workspace" : target.scopeKind}
                                </span>
                            </Cell>
                            <Cell label="Can do"><Abilities permissions={permissions} /></Cell>
                            <Cell label="Why">
                                <ul className="grid gap-1.5">
                                    {reasons.map((reason, index) => (
                                        <li key={`${reason.grantId}:${reason.state}:${index}`}>
                                            <span className="block">{describeReason(reason)}</span>
                                            {reason.membership?.map((membership, step) => (
                                                <span
                                                    key={`${membership.scope.id}:${membership.cause}:${step}`}
                                                    className="block text-note text-ink-mute"
                                                >
                                                    {describeMembership(membership)}
                                                </span>
                                            ))}
                                        </li>
                                    ))}
                                </ul>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
        </>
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
        <details>
            <summary className="cursor-pointer">
                {summarisePermissions(permissions.slice(0, SHOWN))}, and {permissions.length - SHOWN} more
            </summary>
            <span className="text-ink-soft">{summarisePermissions(permissions.slice(SHOWN))}</span>
        </details>
    );
}
