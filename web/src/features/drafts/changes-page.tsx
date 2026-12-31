import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {draftsQuery, revisionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ProposalList} from "@/features/governance/proposal-list";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";

import {useDraft} from "./working-draft";

/** Drafts and revisions are one timeline: what is about to change, then everything that did. */
export function ChangesPage(): ReactElement {
    return (
        <Page
            title="Changes"
            summary="Edits collect in a draft. Publishing creates the next revision, which is never altered."
        >
            <OpenDrafts />
            <ProposalList />
            <Revisions />
        </Page>
    );
}

function OpenDrafts(): ReactElement {
    const {id, slug} = useWorkspace();
    const query = useInfiniteQuery(draftsQuery(id, "open"));
    const {draft: working} = useDraft();
    const drafts: readonly Schema<"Draft">[] = query.data?.pages.flatMap(page => page.items) ?? [];

    return (
        <Section title="Open drafts">
            {query.error !== null && <Failure error={query.error} subject="drafts" retry={query.refetch} />}
            {query.isPending && <Pending rows={2} />}
            {query.isSuccess && drafts.length === 0 && (
                <p className="py-2 text-ink-mute">
                    No open drafts. A draft starts when you edit an application&apos;s configuration.
                </p>
            )}
            {drafts.length > 0 && (
                <Ledger label="Open drafts" columns={["Draft", "Changes", "Based on", "Last edited"]}>
                    {drafts.map(draft => (
                        <tr key={draft.id}>
                            <Cell>
                                <Link
                                    to="/$workspace/drafts/$draftId"
                                    params={{workspace: slug, draftId: draft.id}}
                                    search={previous => ({env: previous.env})}
                                    className="font-medium decoration-edge underline-offset-3 hover:underline"
                                >
                                    {draft.title}
                                </Link>
                                {draft.id === working?.id && <span className="ml-2 text-note text-here">You are working in this</span>}
                            </Cell>
                            <Cell label="Changes">{draft.changeCount}</Cell>
                            <Cell label="Based on"><span className="font-mono text-code">r{draft.baseRevision}</span></Cell>
                            <Cell label="Last edited">
                                <Moment at={draft.updatedAt} /> <span className="text-ink-mute">by {draft.author.name}</span>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            <More query={query} />
        </Section>
    );
}

function Revisions(): ReactElement {
    const {id, slug} = useWorkspace();
    const query = useInfiniteQuery(revisionsQuery(id));
    const revisions: readonly Schema<"Revision">[] = query.data?.pages.flatMap(page => page.items) ?? [];

    return (
        <Section title="Published revisions">
            {query.error !== null && <Failure error={query.error} subject="revisions" retry={query.refetch} />}
            {query.isPending && <Pending />}
            {query.isSuccess && revisions.length === 0 && (
                <p className="py-2 text-ink-mute">No revisions have been published yet.</p>
            )}
            {revisions.length > 0 && (
                <Ledger label="Published revisions" columns={["Revision", "Message", "Changes", "Published"]}>
                    {revisions.map(revision => (
                        <tr key={revision.id}>
                            <Cell><span className="font-mono text-code text-ink-soft">r{revision.number}</span></Cell>
                            <Cell>
                                <Link
                                    to="/$workspace/revisions/$number"
                                    params={{workspace: slug, number: String(revision.number)}}
                                    search={previous => ({env: previous.env})}
                                    className="line-clamp-2 font-medium decoration-edge underline-offset-3 hover:underline"
                                >
                                    {revision.message}
                                </Link>
                            </Cell>
                            <Cell label="Changes">{revision.move === undefined ? revision.changeCount : "Move"}</Cell>
                            <Cell label="Published">
                                <Moment at={revision.createdAt} />{" "}
                                <span className="text-ink-mute">by {revision.author.name}</span>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            <More query={query} />
        </Section>
    );
}
