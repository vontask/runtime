import {useInfiniteQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {draftsQuery, proposalsQuery, revisionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ProposalList} from "@/features/governance/proposal-list";
import {useAddress} from "@/features/loop/address";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice, type ChoiceOption} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Divider, Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {DiscardDialog} from "./discard-dialog";
import {RevertDialog} from "./revert-dialog";
import {useDraft} from "./working-draft";

type Draft = Schema<"Draft">;
type Revision = Schema<"Revision">;
type View = "drafts" | "requests" | "published";

const LINK = "font-medium decoration-edge underline-offset-3 hover:underline";

const VIEWS: readonly ChoiceOption<View>[] = [
    {value: "drafts", label: "Drafts"},
    {value: "requests", label: "Change requests"},
    {value: "published", label: "Published"},
];

/** Drafts and revisions are one timeline: what is about to change, then everything that did. */
export function ChangesPage(): ReactElement {
    const {id} = useWorkspace();
    const [{show}, updateAddress] = useAddress();
    const requests = useInfiniteQuery(proposalsQuery(id));
    const view: View = VIEWS.find(({value}) => value === show)?.value ?? "drafts";
    // A workspace without approvals has no change requests, so nobody there is asked to understand them.
    const requested: boolean = view === "requests" || (requests.data?.pages[0]?.items.length ?? 0) > 0;

    const choice: ReactElement = (
        <Choice
            label="Show"
            value={view}
            options={VIEWS.filter(({value}) => value !== "requests" || requested)}
            onChange={value => updateAddress({show: value, search: undefined, state: undefined})}
        />
    );

    return (
        <Page
            title="Drafts and history"
            summary="Edits collect in a draft. Publishing it creates a revision, and deploying that revision
                updates running instances."
        >
            {view === "drafts" && <DraftList choice={choice} />}
            {view === "requests" && <ProposalList choice={choice} />}
            {view === "published" && <RevisionList choice={choice} />}
        </Page>
    );
}

interface ListProps {
    /** Switches between the lists of the page. */
    readonly choice: ReactElement;
}

function DraftList({choice}: ListProps): ReactElement {
    const {id, slug} = useWorkspace();
    const query = useInfiniteQuery(draftsQuery(id, "open"));
    const {draft: working, select} = useDraft();
    const [{search = ""}, updateAddress] = useAddress();
    const [discarded, setDiscardedDraft] = useState<Draft>();
    const navigate = useNavigate();
    const drafts: readonly Draft[] = query.data?.pages.flatMap(page => page.items) ?? [];
    const text: string = search.trim().toLowerCase();
    const shown = drafts.filter(({title, author}) => `${title} ${author.name}`.toLowerCase().includes(text));

    const columns: readonly Column<Draft>[] = [
        {
            key: "title",
            label: "Draft",
            render: draft => (
                <>
                    <Link
                        data-resource
                        to="/$workspace/drafts/$draftId"
                        params={{workspace: slug, draftId: draft.id}}
                        search={previous => ({env: previous.env})}
                        className={LINK}
                    >
                        {draft.title}
                    </Link>
                    {draft.id === working?.id && (
                        <span className="ml-2 text-note text-here">Your edits are added here</span>
                    )}
                </>
            ),
        },
        {key: "changes", label: "Changes", render: ({changeCount}) => changeCount},
        {key: "base", label: "Started from", above: "md", render: ({baseRevision}) => `Revision ${baseRevision}`},
        {
            key: "updated",
            label: "Last edited",
            render: ({updatedAt, author}) => (
                <><Moment at={updatedAt} /> <span className="text-ink-mute">by {author.name}</span></>
            ),
        },
    ];

    return (
        <>
            <Toolbar label="Lists and search">
                {drafts.length > 0 && (
                    <SearchField
                        label="Search drafts"
                        className="w-full sm:w-60"
                        value={search}
                        onChange={value => updateAddress({search: value})}
                    />
                )}
                {choice}
            </Toolbar>
            {query.error !== null && <Failure error={query.error} subject="drafts" retry={query.refetch} />}
            {query.isPending && <Pending rows={3} />}
            {query.isSuccess && drafts.length === 0 && (
                <Empty title="No open drafts">
                    A draft starts by itself when you edit the configuration of an application or group. Running
                    instances do not change until the draft is published and deployed.
                </Empty>
            )}
            {drafts.length > 0 && shown.length === 0 && <NoMatch onClear={() => updateAddress({search: undefined})} />}
            {shown.length > 0 && (
                <DataTable
                    label="Open drafts"
                    rows={shown}
                    columns={columns}
                    identify={draft => draft.id}
                    describe={draft => draft.title}
                    menu={draft => (
                        <>
                            <Item
                                onSelect={() => void navigate({
                                    to: "/$workspace/drafts/$draftId",
                                    params: {workspace: slug, draftId: draft.id},
                                    search: previous => ({env: previous.env}),
                                })}
                            >
                                Open
                            </Item>
                            {working?.id === draft.id
                                ? <Item onSelect={() => select(undefined)}>Stop adding my edits</Item>
                                : <Item onSelect={() => select(draft.id)}>Add my edits to this draft</Item>}
                            <Divider />
                            <Item icon="remove" danger onSelect={() => setDiscardedDraft(draft)}>Discard</Item>
                        </>
                    )}
                />
            )}
            <More query={query} />
            {discarded !== undefined && (
                <DiscardDialog draft={discarded} onClose={() => setDiscardedDraft(undefined)} />
            )}
        </>
    );
}

interface MatchProps {
    readonly onClear: () => void;
}

function NoMatch({onClear}: MatchProps): ReactElement {
    return (
        <p className="py-3 text-ink-mute">
            Nothing matches.{" "}
            <button type="button" className="text-ink underline decoration-edge underline-offset-3" onClick={onClear}>
                Clear the search
            </button>
        </p>
    );
}

function RevisionList({choice}: ListProps): ReactElement {
    const {id, slug, holds} = useWorkspace();
    const query = useInfiniteQuery(revisionsQuery(id));
    const [{search = ""}, updateAddress] = useAddress();
    const [reverted, setRevertedRevision] = useState<Revision>();
    const navigate = useNavigate();
    const revisions: readonly Revision[] = query.data?.pages.flatMap(page => page.items) ?? [];
    const text: string = search.trim().toLowerCase();

    const shown = revisions.filter(({number, message, author}) => (
        `r${number} ${message} ${author.name}`.toLowerCase().includes(text)
    ));

    const columns: readonly Column<Revision>[] = [
        {
            key: "number",
            label: "Revision",
            render: revision => (
                <Link
                    data-resource
                    to="/$workspace/revisions/$number"
                    params={{workspace: slug, number: String(revision.number)}}
                    search={previous => ({env: previous.env})}
                    className="flex gap-3 decoration-edge underline-offset-3 hover:underline"
                >
                    <span className="min-w-8 shrink-0 text-ink-mute">r{revision.number}</span>
                    <span className="line-clamp-2 font-medium">{revision.message}</span>
                </Link>
            ),
        },
        {
            key: "changes",
            label: "Changes",
            render: ({move, changeCount}) => move === undefined ? changeCount : "Moved",
        },
        {
            key: "published",
            label: "Published",
            render: ({createdAt, author}) => (
                <><Moment at={createdAt} /> <span className="text-ink-mute">by {author.name}</span></>
            ),
        },
    ];

    return (
        <>
            <Toolbar label="Lists and search">
                {revisions.length > 0 && (
                    <SearchField
                        label="Search revisions"
                        className="w-full sm:w-60"
                        value={search}
                        onChange={value => updateAddress({search: value})}
                    />
                )}
                {choice}
            </Toolbar>
            {query.error !== null && <Failure error={query.error} subject="revisions" retry={query.refetch} />}
            {query.isPending && <Pending />}
            {query.isSuccess && revisions.length === 0 && (
                <Empty title="Nothing published yet">
                    Each published draft becomes a numbered revision here, which you can inspect and revert.
                </Empty>
            )}
            {revisions.length > 0 && shown.length === 0 && (
                <NoMatch onClear={() => updateAddress({search: undefined})} />
            )}
            {shown.length > 0 && (
                <DataTable
                    label="Published revisions"
                    rows={shown}
                    columns={columns}
                    identify={revision => revision.id}
                    describe={revision => `revision ${revision.number}`}
                    menu={revision => (
                        <>
                            <Item
                                onSelect={() => void navigate({
                                    to: "/$workspace/revisions/$number",
                                    params: {workspace: slug, number: String(revision.number)},
                                    search: previous => ({env: previous.env}),
                                })}
                            >
                                Open
                            </Item>
                            {holds("config.write") && (
                                <Item icon="revert" onSelect={() => setRevertedRevision(revision)}>Revert</Item>
                            )}
                        </>
                    )}
                />
            )}
            {search !== "" && query.hasNextPage && (
                <p className="mt-3 text-note text-ink-mute">The search covers the revisions loaded so far.</p>
            )}
            <More query={query} />
            {reverted !== undefined && (
                <RevertDialog
                    number={reverted.number}
                    moved={reverted.move !== undefined}
                    onClose={() => setRevertedRevision(undefined)}
                />
            )}
        </>
    );
}
