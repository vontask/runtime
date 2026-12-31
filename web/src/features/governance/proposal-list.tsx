import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {proposalsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Choice, type ChoiceOption} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {describeChange} from "./change-text";
import {assessProposal} from "./condition";
import {useDirectory} from "./directory";

const STATES: readonly ChoiceOption<Schema<"ProposalState">>[] = [
    {value: "open", label: "Open"},
    {value: "published", label: "Carried out"},
    {value: "rejected", label: "Rejected"},
    {value: "cancelled", label: "Cancelled"},
];

/** Appears only once somebody has proposed something, so a workspace without approvals never sees it. */
export function ProposalList(): ReactElement | null {
    const {id} = useWorkspace();
    const [state, setStateFilter] = useState<Schema<"ProposalState">>("open");
    const everything = useInfiniteQuery(proposalsQuery(id));
    const query = useInfiniteQuery(proposalsQuery(id, {state, readiness: state === "open"}));
    const proposals: readonly Schema<"Proposal">[] = query.data?.pages.flatMap(page => page.items) ?? [];

    if (everything.error === null && (everything.data?.pages[0]?.items.length ?? 0) === 0) {
        return null;
    }

    return (
        <Section
            title="Proposals"
            actions={<Choice label="State" value={state} options={STATES} onChange={setStateFilter} />}
        >
            {query.error !== null && <Failure error={query.error} subject="proposals" retry={query.refetch} />}
            {query.isPending && <Pending rows={2} />}
            {query.isSuccess && proposals.length === 0 && (
                <p className="py-2 text-ink-mute">
                    {state === "open" ? "Nothing is waiting for a decision." : "None."}
                </p>
            )}
            {proposals.length > 0 && <ProposalTable proposals={proposals} />}
            <More query={query} />
        </Section>
    );
}

function ProposalTable({proposals}: {readonly proposals: readonly Schema<"Proposal">[]}): ReactElement {
    const {slug} = useWorkspace();
    const directory = useDirectory();

    return (
        <Ledger label="Proposals" columns={["Reason", "Proposes", "State", "Submitted"]}>
            {proposals.map(proposal => {
                const {id, reason, title, change, revision, tickets, submitter, createdAt} = proposal;
                const {tone, label} = assessProposal(proposal);

                return (
                    <tr key={id}>
                        <Cell>
                            <Link
                                to="/$workspace/proposals/$proposalId"
                                params={{workspace: slug, proposalId: id}}
                                search={previous => ({env: previous.env})}
                                className="line-clamp-2 font-medium decoration-edge underline-offset-3 hover:underline"
                            >
                                {reason}
                            </Link>
                            {tickets.length > 0 && (
                                <span className="block truncate text-note text-ink-mute">{tickets.join(", ")}</span>
                            )}
                        </Cell>
                        <Cell label="Proposes">
                            {change === undefined
                                ? `Publish ${title ?? "a draft"}`
                                : describeChange(change, directory)}
                        </Cell>
                        <Cell label="State">
                            <Status tone={tone}>{revision === undefined ? label : `${label} as r${revision}`}</Status>
                        </Cell>
                        <Cell label="Submitted">
                            <Moment at={createdAt} /> <span className="text-ink-mute">by {submitter.name}</span>
                        </Cell>
                    </tr>
                );
            })}
        </Ledger>
    );
}
