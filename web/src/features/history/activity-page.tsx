import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {auditsQuery, membersQuery, type AuditFilter} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Choice, Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";

import {describeAudit} from "./audit-text";

const ACTOR_KINDS: Readonly<Partial<Record<Schema<"ActorKind">, string>>> = {
    token: "API token",
    agent: "Agent",
    integration: "Integration",
    system: "Runtime",
};

type OutcomeFilter = Schema<"AuditOutcome"> | "any";

const OUTCOMES: readonly {readonly value: OutcomeFilter; readonly label: string}[] = [
    {value: "any", label: "All"},
    {value: "denied", label: "Refused"},
    {value: "failed", label: "Failed"},
];

function describeOutcome({outcome, code, occurrences}: Schema<"Audit">): string | undefined {
    const repeats: string = occurrences > 1 ? `, ${occurrences} times` : "";

    if (outcome === "succeeded") {
        return occurrences > 1 ? `${occurrences} times` : undefined;
    }

    const verb: string = outcome === "denied" ? "Refused" : "Failed";

    return `${verb}${code === undefined ? "" : ` (${code})`}${repeats}`;
}

export function ActivityPage(): ReactElement {
    const {id, can, findEnvironment} = useWorkspace();
    const [principal, setPrincipalFilter] = useState("");
    const [outcome, setOutcomeFilter] = useState<OutcomeFilter>("any");
    const filtered: boolean = principal !== "" || outcome !== "any";

    const filter: AuditFilter = {
        ...(principal === "" ? {} : {principalId: principal}),
        ...(outcome === "any" ? {} : {outcome}),
    };

    const query = useInfiniteQuery(auditsQuery(id, filter));
    const members = useQuery({...membersQuery(id), enabled: can("access.manage")});
    const records: readonly Schema<"Audit">[] = query.data?.pages.flatMap(page => page.items) ?? [];

    return (
        <Page title="Activity" summary="What people, tokens, and agents changed, revealed, or were refused.">
            <div className="mb-3 flex flex-wrap items-center gap-3">
                <Choice label="Outcome" value={outcome} options={OUTCOMES} onChange={setOutcomeFilter} />
                {(members.data?.length ?? 0) > 1 && (
                    <div className="w-64 max-w-full">
                        <Select
                            aria-label="Who"
                            value={principal}
                            onChange={event => setPrincipalFilter(event.target.value)}
                        >
                            <option value="">Everyone</option>
                            {members.data?.map(member => (
                                <option key={member.userId} value={member.userId}>{member.name}</option>
                            ))}
                        </Select>
                    </div>
                )}
            </div>
            {query.error !== null && <Failure error={query.error} subject="activity" retry={query.refetch} />}
            {query.isPending && <Pending rows={8} />}
            {query.isSuccess && records.length === 0 && (
                <p className="py-2 text-ink-mute">{filtered ? "Nothing matches." : "Nothing recorded."}</p>
            )}
            {records.length > 0 && (
                <Ledger label="Activity" columns={["Who", "Action", "Where", "When"]}>
                    {records.map(record => {
                        const {title, subject} = describeAudit(record);
                        const result: string | undefined = describeOutcome(record);

                        return (
                            <tr key={record.id}>
                                <Cell>
                                    <span className="font-medium">{record.actor.name}</span>
                                    <span className="ml-2 text-note text-ink-mute">
                                        {ACTOR_KINDS[record.actor.kind]}
                                        {record.owner !== undefined && ` of ${record.owner.name}`}
                                    </span>
                                </Cell>
                                <Cell label="Action">
                                    {result !== undefined && (
                                        <span
                                            className={`block text-note ${record.outcome === "succeeded" ? "text-ink-mute" : "font-medium text-warn"}`}
                                        >
                                            {result}
                                        </span>
                                    )}
                                    {title}
                                    {subject !== undefined && <span className="text-ink-soft"> {subject}</span>}
                                </Cell>
                                <Cell label="Where">
                                    <ScopeLink scopeId={record.scopeId} environmentId={record.environmentId} />
                                    {record.environmentId !== undefined && (
                                        <span className="text-ink-mute"> in {findEnvironment(record.environmentId)?.name}</span>
                                    )}
                                </Cell>
                                <Cell label="When"><Moment at={record.at} /></Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            <More query={query} />
        </Page>
    );
}
