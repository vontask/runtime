import {useInfiniteQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {proposalsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {useAddress} from "@/features/loop/address";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice, type ChoiceOption} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {Toolbar} from "@/ui/toolbar";

import {describeChange} from "./change-text";
import {assessProposal} from "./condition";
import {useDirectory} from "./directory";

type Proposal = Schema<"Proposal">;
type ProposalState = Schema<"ProposalState">;

const STATES: readonly ChoiceOption<ProposalState>[] = [
    {value: "open", label: "Open"},
    {value: "published", label: "Done"},
    {value: "rejected", label: "Rejected"},
    {value: "cancelled", label: "Cancelled"},
];

const NOTHING: Readonly<Record<ProposalState, string>> = {
    open: "No change request is waiting for a decision.",
    published: "No change request has been carried out yet.",
    rejected: "No change request has been rejected.",
    cancelled: "No change request has been cancelled.",
};

interface ListProps {
    /** Switches between the lists of the page. */
    readonly choice: ReactElement;
}

/** Changes that somebody asked to have approved, with what each of them still waits for. */
export function ProposalList({choice}: ListProps): ReactElement {
    const {id, slug} = useWorkspace();
    const [{state: wanted}, updateAddress] = useAddress();
    const state: ProposalState = STATES.find(({value}) => value === wanted)?.value ?? "open";
    const query = useInfiniteQuery(proposalsQuery(id, {state, readiness: state === "open"}));
    const directory = useDirectory();
    const navigate = useNavigate();
    const proposals: readonly Proposal[] = query.data?.pages.flatMap(page => page.items) ?? [];

    const columns: readonly Column<Proposal>[] = [
        {
            key: "reason",
            label: "Reason",
            render: ({id: proposalId, reason, tickets}) => (
                <>
                    <Link
                        data-resource
                        to="/$workspace/proposals/$proposalId"
                        params={{workspace: slug, proposalId}}
                        search={previous => ({env: previous.env})}
                        className="line-clamp-2 font-medium decoration-edge underline-offset-3 hover:underline"
                    >
                        {reason}
                    </Link>
                    {tickets.length > 0 && (
                        <span className="block truncate text-note text-ink-mute">{tickets.join(", ")}</span>
                    )}
                </>
            ),
        },
        {
            key: "change",
            label: "What it does",
            render: ({change, title}) => change === undefined
                ? `Publish ${title ?? "a draft"}`
                : describeChange(change, directory),
        },
        {
            key: "state",
            label: "State",
            render: proposal => {
                const {tone, label} = assessProposal(proposal);

                return (
                    <Status tone={tone}>
                        {proposal.revision === undefined ? label : `${label} as revision ${proposal.revision}`}
                    </Status>
                );
            },
        },
        {
            key: "submitted",
            label: "Submitted",
            render: ({createdAt, submitter}) => (
                <><Moment at={createdAt} /> <span className="text-ink-mute">by {submitter.name}</span></>
            ),
        },
    ];

    return (
        <>
            <Toolbar label="Lists and filters">
                {choice}
                <Choice
                    label="State"
                    value={state}
                    options={STATES}
                    onChange={value => updateAddress({state: value === "open" ? undefined : value})}
                />
            </Toolbar>
            {query.error !== null && <Failure error={query.error} subject="change requests" retry={query.refetch} />}
            {query.isPending && <Pending rows={2} />}
            {query.isSuccess && proposals.length === 0 && <p className="py-3 text-ink-mute">{NOTHING[state]}</p>}
            {proposals.length > 0 && (
                <DataTable
                    label="Change requests"
                    rows={proposals}
                    columns={columns}
                    identify={proposal => proposal.id}
                    describe={proposal => proposal.reason}
                    menu={({id: proposalId}) => (
                        <Item
                            onSelect={() => void navigate({
                                to: "/$workspace/proposals/$proposalId",
                                params: {workspace: slug, proposalId},
                                search: previous => ({env: previous.env}),
                            })}
                        >
                            Open
                        </Item>
                    )}
                />
            )}
            <More query={query} />
        </>
    );
}
