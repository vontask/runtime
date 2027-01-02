import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Place} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {changesQuery, decisionsQuery, draftQuery, previewQuery, proposalQuery} from "@/api/queries";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {ChangeReview} from "@/features/drafts/change-review";
import {ImpactList} from "@/features/drafts/impact-list";
import {MoveImpact} from "@/features/scopes/move-impact";
import {OriginSection} from "@/features/loop/origin-section";
import {Button, buttonClass} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {ChangeFacts} from "./change-facts";
import {describeChange, readDemand, type Demand} from "./change-text";
import {assessProposal} from "./condition";
import {ApproveDialog, OverrideDialog, RejectDialog} from "./decision-dialogs";
import {DecisionList} from "./decision-list";
import {useDirectory} from "./directory";
import {RequirementList} from "./requirement-list";
import {
    findBarrier,
    findLapses,
    hasMoved,
    identifyPerson,
    listApprovers,
    listDemands,
    listUnmet,
    readDigests,
    type Barrier,
    type Digests,
} from "./standing";
import {BarrierNote, LapseNote, MovedNote} from "./standing-note";

type Proposal = Schema<"Proposal">;
type Decision = Schema<"Decision">;
type Change = Schema<"Change">;

const NOTHING_KNOWN: Schema<"ApprovalReadiness"> = {
    ready: false,
    authors: [],
    requirements: [],
    blockers: [],
};

/** Loads what the page needs to say anything true about a proposal. */
export function ProposalPage(): ReactElement {
    const {id, holds} = useWorkspace();
    const {proposalId = ""} = useParams({strict: false});
    const proposal = useQuery(proposalQuery(id, proposalId));
    const decisions = useQuery(decisionsQuery(id, proposalId));
    const draftId: string | undefined = proposal.data?.draftId;
    const draft = useQuery({...draftQuery(id, draftId ?? ""), enabled: draftId !== undefined && holds("config.read")});
    const changes = useQuery({...changesQuery(id, draftId ?? ""), enabled: draftId !== undefined});
    const failure: Error | null = proposal.error ?? decisions.error ?? draft.error ?? changes.error;

    if (failure !== null) {
        return (
            <div className="px-4 pt-4 sm:px-6">
                <Failure
                    error={failure}
                    subject="this change request"
                    retry={() => Promise.all([proposal.refetch(), decisions.refetch()])}
                />
            </div>
        );
    }

    if (proposal.data === undefined || decisions.data === undefined || draft.isLoading || changes.isLoading) {
        return <div className="px-4 pt-4 sm:px-6"><Pending rows={6} /></div>;
    }

    return (
        <ProposalView
            key={proposalId}
            proposal={proposal.data}
            decisions={decisions.data}
            draft={draft.data}
            changes={changes.data ?? []}
        />
    );
}

interface ViewProps {
    readonly proposal: Proposal;
    readonly decisions: readonly Decision[];
    readonly draft: Schema<"Draft"> | undefined;
    readonly changes: readonly Change[];
}

type Question = "approve" | "reject" | "override" | "cancel" | "publish";

function ProposalView({proposal, decisions, draft, changes}: ViewProps): ReactElement {
    const {id, slug, principal, can} = useWorkspace();
    const {id: proposalId, kind, state, change, submitter, createdAt, closedAt, revision} = proposal;
    const {readiness = NOTHING_KNOWN} = proposal;
    const directory = useDirectory();
    const [question, setQuestion] = useState<Question>();
    // Fixed when the page opens, so an approval never covers a state that the reader has not seen.
    const [reviewed, setReviewedDigests] = useState<Digests | undefined>(() => readDigests(readiness));
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const publication: boolean = kind === "publication";
    const open: boolean = state === "open";
    const person: string = identifyPerson(principal);
    const origin: Decision | undefined = decisions.find(decision => decision.action === "submitted");
    const authors = new Set(readiness.authors);
    const demand: Demand | undefined = change === undefined ? undefined : readDemand(change, directory);

    const places: readonly Place[] = publication
        ? changes.map(({scopeId, environmentId}) => ({scopeId, environmentId}))
        : [demand?.place ?? {}];

    const reviewer: boolean = places.every(place => can("proposal.review", place));
    const carrier: boolean = places.every(place => can(demand?.permission ?? "config.publish", place));
    const overrider: boolean = places.every(place => can("governance.override", place));
    // Whoever submitted the proposal or created its draft may withdraw it.
    const owner: boolean = person === origin?.personId || person === draft?.author.id;
    const barrier: Barrier | undefined = findBarrier(readiness, decisions, {person, authors, permitted: reviewer});
    const digests: Digests | undefined = reviewed ?? readDigests(readiness);
    const moved: boolean = hasMoved(reviewed, readiness);
    const unmet = listUnmet(readiness);
    const demands = listDemands(readiness);
    const {tone, label} = assessProposal(proposal);
    const {blockers, ready} = readiness;
    const approvable: boolean = open && barrier === undefined && unmet.length > 0 && !moved;
    const overridable: boolean = open && overrider && carrier && blockers.length === 0 && unmet.length > 0;

    const publishing = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/proposals/{proposalId}/publish", {
            params: {path: {workspaceId: id, proposalId}},
        })),
        onSuccess: async done => {
            setQuestion(undefined);

            announce(done.revision === undefined ? "Applied" : `Published as revision ${done.revision}`);

            if (done.revision !== undefined) {
                await navigate({
                    to: "/$workspace/revisions/$number",
                    params: {workspace: slug, number: String(done.revision)},
                    search: previous => ({env: previous.env}),
                });
            }
        },
        // An applied change may be to the reader's own access.
        onSettled: () => client.invalidateQueries({predicate: query => query.queryKey[1] !== "history"}),
    });

    const title: string = change === undefined
        ? proposal.title ?? "A draft"
        : describeChange(change, directory);

    const matter = {kind: "proposal", id: proposalId} as const;

    return (
        <Page
            title={title}
            crumbs={[
                <Link
                    key="requests"
                    to="/$workspace/changes"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env, show: "requests"})}
                    className="hover:text-ink hover:underline"
                >
                    Change requests
                </Link>,
            ]}
            summary={<>Submitted <Moment at={createdAt} /> by {submitter.name}</>}
            actions={open && (
                <>
                    {(owner || overridable) && (
                        <Menu trigger={<Button icon="more" aria-label="Change request actions" />}>
                            {owner && <Item onSelect={() => setQuestion("cancel")}>Cancel change request</Item>}
                            {overridable && (
                                <Item icon="warning" danger onSelect={() => setQuestion("override")}>
                                    Emergency override
                                </Item>
                            )}
                        </Menu>
                    )}
                    {reviewer && !owner && !authors.has(person) && (
                        <Button onClick={() => setQuestion("reject")}>Reject</Button>
                    )}
                    {approvable && <Button tone="primary" onClick={() => setQuestion("approve")}>Approve</Button>}
                    {ready && carrier && (
                        <Button tone="primary" onClick={() => setQuestion("publish")}>
                            {publication ? "Publish" : "Apply"}
                        </Button>
                    )}
                </>
            )}
        >
            <div role="status" className="flex flex-wrap items-center gap-x-5 gap-y-2 border-y border-rule py-3">
                <span className="text-lead font-semibold"><Status tone={tone}>{label}</Status></span>
                {closedAt !== undefined && <span className="text-ink-soft"><Moment at={closedAt} /></span>}
                {ready && !carrier && (
                    <span className="text-ink-soft">
                        Someone with permission to {publication ? "publish" : "make this change"} can now finish it.
                    </span>
                )}
                <Outcome proposal={proposal} revision={revision} />
            </div>
            <div className="mt-3 grid gap-3">
                <p className="max-w-3xl break-words whitespace-pre-wrap">{proposal.reason}</p>
                {proposal.tickets.length > 0 && <TicketList tickets={proposal.tickets} />}
            </div>
            {open && (
                <Section title="Approval">
                    {blockers.length > 0 && <BlockerList blockers={blockers} publication={publication} />}
                    <LapseNote decisions={decisions} readiness={readiness} />
                    {moved && barrier === undefined && (
                        <MovedNote kind="proposal" onAccept={() => setReviewedDigests(readDigests(readiness))} />
                    )}
                    {demands.length > 0 && (
                        <RequirementList
                            requirements={demands}
                            names={directory.names}
                            approvers={listApprovers(decisions, readiness).size}
                        />
                    )}
                    {demands.length === 0 && blockers.length === 0 && (
                        <p className="text-ink-soft">No policy requires approval for this.</p>
                    )}
                    <BarrierNote barrier={barrier} />
                </Section>
            )}
            {change !== undefined && (
                <Section title="What changes">
                    <ChangeFacts change={change} directory={directory} open={open} />
                </Section>
            )}
            {open && change?.resourceId !== undefined && change.parentId !== undefined && (
                <Section
                    title="Affected applications"
                    note="What would differ once the move is published and each application is deployed."
                >
                    <MoveImpact scopeId={change.resourceId} parentId={change.parentId} />
                </Section>
            )}
            {publication && changes[0] !== undefined && (
                <OriginSection
                    place={{scopeId: changes[0].scopeId}}
                    path={changes.length === 1 ? changes[0].path : undefined}
                    states={["proposed", "published", "rejected"]}
                    matches={item => item.proposalId === proposalId}
                />
            )}
            {open && draft !== undefined && <DraftSections draftId={draft.id} changes={changes} />}
            <Section title="History">
                <DecisionList decisions={decisions} lapses={open ? findLapses(decisions, readiness) : new Map()} />
                {(owner || reviewer) && <CommentForm proposalId={proposalId} />}
            </Section>
            {question === "publish" && (
                <Dialog
                    open
                    title={publication ? "Publish this change?" : "Apply this change?"}
                    summary={title}
                    onClose={() => setQuestion(undefined)}
                >
                    <Form
                        action={publication ? "Publish" : "Apply"}
                        busy={publishing.isPending}
                        error={publishing.error}
                        onSubmit={() => publishing.mutate()}
                        onCancel={() => setQuestion(undefined)}
                    >
                        <p>
                            {publication
                                ? "This creates a new revision of the configuration. Running instances stay as they "
                                    + "are until you deploy it."
                                : "The change takes effect immediately."}
                        </p>
                    </Form>
                </Dialog>
            )}
            {question === "approve" && digests !== undefined && (
                <ApproveDialog matter={matter} digests={digests} onClose={() => setQuestion(undefined)} />
            )}
            {question === "reject" && <RejectDialog matter={matter} onClose={() => setQuestion(undefined)} />}
            {question === "override" && (
                <OverrideDialog
                    matter={matter}
                    requirements={unmet}
                    names={directory.names}
                    effect={publication ? "publish the draft" : "make the change"}
                    onClose={() => setQuestion(undefined)}
                />
            )}
            {question === "cancel" && (
                <CancelDialog proposal={proposal} onClose={() => setQuestion(undefined)} />
            )}
        </Page>
    );
}

interface OutcomeProps {
    readonly proposal: Proposal;
    readonly revision: number | undefined;
}

/** Where a closed proposal went. A draft that came back may have been edited since, so it is only linked. */
function Outcome({proposal: {state, draftId}, revision}: OutcomeProps): ReactElement | null {
    const {slug} = useWorkspace();

    if (state === "published" && revision !== undefined) {
        return (
            <Link
                to="/$workspace/revisions/$number"
                params={{workspace: slug, number: String(revision)}}
                search={previous => ({env: previous.env})}
                className={buttonClass("plain", true)}
            >
                Open revision {revision}
            </Link>
        );
    }

    if (draftId === undefined || state === "open" || state === "published") {
        return null;
    }

    return (
        <Link
            to="/$workspace/drafts/$draftId"
            params={{workspace: slug, draftId}}
            search={previous => ({env: previous.env})}
            className={buttonClass("plain", true)}
        >
            Open the draft
        </Link>
    );
}

function TicketList({tickets}: {readonly tickets: readonly string[]}): ReactElement {
    return (
        <ul aria-label="Tickets" className="flex flex-wrap gap-x-4 gap-y-1">
            {tickets.map(ticket => (
                <li key={ticket} className="min-w-0 break-all">
                    {/^https?:\/\//i.test(ticket)
                        ? (
                            <a
                                href={ticket}
                                target="_blank"
                                rel="noreferrer"
                                className="underline decoration-edge underline-offset-3 hover:decoration-ink"
                            >
                                {ticket.replace(/^https?:\/\//i, "")}
                            </a>
                        )
                        : <span className="text-ink-soft">{ticket}</span>}
                </li>
            ))}
        </ul>
    );
}

interface BlockerProps {
    readonly blockers: readonly Schema<"Blocker">[];
    readonly publication: boolean;
}

function BlockerList({blockers, publication}: BlockerProps): ReactElement {
    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">
                    {publication ? "This cannot be published" : "This can no longer be applied"}
                </p>
                <ul className="mt-1 grid gap-1">
                    {blockers.map(({code, message}, index) => <li key={`${code}/${index}`}>{message}</li>)}
                </ul>
                <p className="mt-1">
                    {publication
                        ? "The person who submitted it can cancel it, correct the draft, and submit it again."
                        : "The person who submitted it can cancel it and request the change again."}
                </p>
            </Callout>
        </div>
    );
}

interface SectionsProps {
    readonly draftId: string;
    readonly changes: readonly Change[];
}

function DraftSections({draftId, changes}: SectionsProps): ReactElement {
    const {id} = useWorkspace();
    const preview = useInfiniteQuery(previewQuery(id, draftId));

    return (
        <>
            <Section title="Changes" note="What was written, beside what is published now.">
                <ChangeReview draftId={draftId} changes={changes} />
            </Section>
            <Section
                title="Affected applications"
                note="What will differ for each application once this is published and then deployed."
            >
                {preview.error !== null
                    && <Failure error={preview.error} subject="the impact" retry={preview.refetch} />}
                {preview.isPending && <Pending rows={3} label="Working out the impact" />}
                {preview.isSuccess && (
                    <ImpactList
                        source={{kind: "draft", draftId}}
                        items={preview.data.pages.flatMap(page => page.items)}
                    />
                )}
                <More query={preview} />
            </Section>
        </>
    );
}

function CommentForm({proposalId}: {readonly proposalId: string}): ReactElement {
    const {id} = useWorkspace();
    const [comment, setCommentText] = useState("");
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/proposals/{proposalId}/comments", {
            params: {path: {workspaceId: id, proposalId}},
            body: {comment: comment.trim()},
        })),
        onSuccess: async () => {
            setCommentText("");

            await client.invalidateQueries({queryKey: [id, "proposal"]});
        },
    });

    return (
        <form
            className="mt-4 grid max-w-2xl gap-3"
            onSubmit={event => {
                event.preventDefault();

                mutation.mutate();
            }}
        >
            <Field label="Comment">
                {links => (
                    <Textarea
                        {...links}
                        rows={2}
                        maxLength={2000}
                        value={comment}
                        onChange={event => setCommentText(event.target.value)}
                    />
                )}
            </Field>
            <Refusal error={mutation.error} />
            <div>
                <Button type="submit" busy={mutation.isPending} disabled={comment.trim() === ""}>Add comment</Button>
            </div>
        </form>
    );
}

interface CancelProps {
    readonly proposal: Proposal;
    readonly onClose: () => void;
}

function CancelDialog({proposal: {id: proposalId, draftId}, onClose}: CancelProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/proposals/{proposalId}/cancel", {
            params: {path: {workspaceId: id, proposalId}},
        })),
        onSuccess: () => {
            announce("Change request cancelled");

            onClose();
        },
        onSettled: () => refreshResources(client, id, resource => resource === "proposal" || resource === "draft"),
    });

    return (
        <Dialog open title="Cancel this change request?" onClose={onClose}>
            <Form
                action="Cancel change request"
                tone="danger"
                dismissal="Keep it open"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {draftId === undefined
                        ? "The change is not made. Approvals given so far are not kept."
                        : "The draft opens for editing again. Submitting it again needs new approvals."}
                </p>
            </Form>
        </Dialog>
    );
}
