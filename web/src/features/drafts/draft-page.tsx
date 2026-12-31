import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, settle, unwrap, type Schema} from "@/api/client";
import {changesQuery, draftQuery, policiesQuery, previewQuery, proposalsQuery, readinessQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {useDirectory} from "@/features/governance/directory";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {RequirementList} from "@/features/governance/requirement-list";
import {listUnmet} from "@/features/governance/standing";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {ChangeTable} from "./change-table";
import {ImpactList} from "./impact-list";
import {useDraft} from "./working-draft";

type Change = Schema<"Change">;

export function DraftPage(): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {draftId = ""} = useParams({strict: false});
    const {data: draft, error, refetch} = useQuery(draftQuery(id, draftId));
    const {draft: working, select} = useDraft();
    const [publishing, setPublishOpen] = useState(false);
    const [submitting, setSubmitOpen] = useState(false);
    const changes = useQuery({...changesQuery(id, draftId), enabled: draft !== undefined});
    const open: boolean = draft?.state === "open";
    const submitted: boolean = draft?.state === "submitted";
    const preview = useInfiniteQuery({...previewQuery(id, draftId), enabled: open && (draft?.changeCount ?? 0) > 0});
    const policies = useQuery({...policiesQuery(id), enabled: open});
    const governed: boolean = policies.data?.some(policy => policy.kind === "publication") ?? false;

    const standing = useQuery({
        ...readinessQuery(id, draftId),
        enabled: open && governed && (draft?.changeCount ?? 0) > 0,
    });

    const {names} = useDirectory();
    const proposals = useInfiniteQuery({...proposalsQuery(id, {state: "open", draftId}), enabled: submitted});
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const disposal = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/drafts/{draftId}", {
            params: {path: {workspaceId: id, draftId}},
        })),
        onSuccess: async () => {
            if (working?.id === draftId) {
                select(undefined);
            }

            await navigate({
                to: "/$workspace/changes",
                params: {workspace: slug},
                search: previous => ({env: previous.env}),
            });

            announce("Draft discarded");

            await client.invalidateQueries({queryKey: [id, "draft"]});
        },
        onError: failure => announce(failure.message, true),
    });

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this draft" retry={refetch} /></div>;
    }

    if (draft === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    const [first] = preview.data?.pages ?? [];
    const violations: readonly Schema<"Violation">[] = first?.violations ?? [];
    const introduced: readonly Schema<"Violation">[] = violations.filter(violation => violation.introduced);
    const existing: readonly Schema<"Violation">[] = violations.filter(violation => !violation.introduced);
    const conflicts: readonly Schema<"Conflict">[] = first?.conflicts ?? [];
    const pending: readonly Schema<"AssetReference">[] = first?.pendingAssets ?? [];
    const items: readonly Change[] = changes.data ?? [];

    const publishable: boolean = items.every(({scopeId, environmentId}) => can(
        "config.publish",
        {scopeId, environmentId},
    ));

    const stuck: boolean = introduced.length > 0 || conflicts.length > 0 || pending.length > 0;
    const demands: readonly Schema<"Requirement">[] = standing.data === undefined ? [] : listUnmet(standing.data);
    const direct: boolean = publishable && demands.length === 0;
    const unready: boolean = items.length === 0 || stuck || !preview.isSuccess || standing.isLoading;
    const proposal: Schema<"Proposal"> | undefined = proposals.data?.pages[0]?.items[0];

    return (
        <Page
            title={draft.title}
            trail={<Link to="/$workspace/changes" params={{workspace: slug}} search={previous => ({env: previous.env})} className="hover:text-ink hover:underline">Changes</Link>}
            summary={(
                <>
                    {draft.state === "published" && draft.revision !== undefined
                        && <>Published as r{draft.revision}. </>}
                    {draft.state === "discarded" && "Discarded. "}
                    Started from r{draft.baseRevision} by {draft.author.name}, last edited{" "}
                    <Moment at={draft.updatedAt} />
                </>
            )}
            actions={open && (
                <>
                    <Menu trigger={<Button icon="more" aria-label="Draft actions" />}>
                        {working?.id === draft.id
                            ? <Item onSelect={() => select(undefined)}>Stop working in this draft</Item>
                            : <Item onSelect={() => select(draft.id)}>Add my edits to this draft</Item>}
                        {governed && direct && !unready && (
                            <Item onSelect={() => setSubmitOpen(true)}>Submit for approval</Item>
                        )}
                        <Item icon="remove" danger onSelect={() => disposal.mutate()}>Discard draft</Item>
                    </Menu>
                    {direct || items.length === 0
                        ? (
                            <Button tone="primary" disabled={unready} onClick={() => setPublishOpen(true)}>
                                Publish
                            </Button>
                        )
                        : (
                            <Button tone="primary" disabled={unready} onClick={() => setSubmitOpen(true)}>
                                Submit for approval
                            </Button>
                        )}
                </>
            )}
        >
            {open && items.length > 0 && !publishable && (
                <Callout>
                    You can edit this draft but not publish it. Submit it, and somebody with access to every scope it
                    changes can review and publish it.
                </Callout>
            )}
            {open && publishable && demands.length > 0 && (
                <Section title="Approval needed" note="Submit this draft. It is published once these are met.">
                    <RequirementList requirements={demands} names={names} />
                </Section>
            )}
            {submitted && (
                <Callout>
                    This draft is under review, so it cannot be edited.{" "}
                    {proposal !== undefined && (
                        <Link
                            to="/$workspace/proposals/$proposalId"
                            params={{workspace: slug, proposalId: proposal.id}}
                            search={previous => ({env: previous.env})}
                            className="font-medium text-ink underline underline-offset-3"
                        >
                            Open the proposal
                        </Link>
                    )}
                </Callout>
            )}
            {open && conflicts.length > 0 && <Conflicts conflicts={conflicts} />}
            {open && pending.length > 0 && <PendingAssets assets={pending} />}
            {open && introduced.length > 0 && (
                <Violations title="This draft cannot be published yet" violations={introduced} />
            )}
            {open && existing.length > 0 && (
                <Violations title="Already broken without this draft" violations={existing} />
            )}
            <Section title="Changes">
                {changes.error !== null
                    && <Failure error={changes.error} subject="the changes" retry={changes.refetch} />}
                {changes.isPending && <Pending rows={3} />}
                {changes.isSuccess && items.length === 0 && (
                    <p className="py-2 text-ink-mute">This draft is empty. Edit any configuration to add to it.</p>
                )}
                {items.length > 0 && (
                    <ChangeTable
                        draftId={draftId}
                        changes={items}
                        conflicts={new Set(conflicts.map(conflict => conflict.changeId))}
                        editable={open}
                    />
                )}
            </Section>
            {open && items.length > 0 && (
                <Section
                    title="Affected applications"
                    note="What would differ once this is published and each application is deployed."
                >
                    {preview.error !== null
                        && <Failure error={preview.error} subject="the impact" retry={preview.refetch} />}
                    {preview.isPending && <Pending rows={3} label="Working out the impact" />}
                    {preview.isSuccess && (
                        <ImpactList draftId={draftId} items={preview.data.pages.flatMap(page => page.items)} />
                    )}
                    <More query={preview} />
                </Section>
            )}
            {publishing && <PublishDialog draft={draft} onClose={() => setPublishOpen(false)} />}
            {submitting && (
                <ProposeDialog
                    subject={{kind: "draft", draft}}
                    initial={draft.title}
                    onClose={() => setSubmitOpen(false)}
                />
            )}
        </Page>
    );
}

function Conflicts({conflicts}: {readonly conflicts: readonly Schema<"Conflict">[]}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">Another publication changed part of this draft</p>
                <ul className="mt-1">
                    {conflicts.map(({changeId, path, revision}) => (
                        <li key={changeId}>
                            <code className="font-mono text-code">{path}</code> changed in{" "}
                            <Link
                                to="/$workspace/revisions/$number"
                                params={{workspace: slug, number: String(revision)}}
                                className="font-mono text-code underline underline-offset-3"
                            >
                                r{revision}
                            </Link>
                        </li>
                    ))}
                </ul>
                <p className="mt-1">
                    Remove these changes to publish the rest, then make them again in a new draft, which starts from the
                    latest revision.
                </p>
            </Callout>
        </div>
    );
}

function PendingAssets({assets}: {readonly assets: readonly Schema<"AssetReference">[]}): ReactElement {
    return (
        <div className="mb-3">
            <Callout>
                <p className="font-semibold text-ink">Waiting for verification</p>
                <p className="mt-1">
                    The server is checking what storage received. This draft can be published once that is done.
                </p>
                <ul className="mt-1">
                    {assets.map(({id, name, version}) => (
                        <li key={`${id}/${version}`}>
                            <Status tone="moving">
                                <code className="font-mono text-code">{name ?? "An asset"}</code> v{version}
                            </Status>
                        </li>
                    ))}
                </ul>
            </Callout>
        </div>
    );
}

interface ViolationProps {
    readonly title: string;
    readonly violations: readonly Schema<"Violation">[];
}

function Violations({title, violations}: ViolationProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();

    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">{title}</p>
                <ul className="mt-1 grid gap-1">
                    {violations.map(({code, message, path, applicationId, environmentId}, index) => {
                        const application = applicationId === undefined
                            ? undefined
                            : findScope(applicationId)?.scope.name;

                        const environment = findEnvironment(environmentId)?.name;

                        return (
                            <li key={`${code}/${path ?? ""}/${applicationId ?? ""}/${index}`}>
                                {message}
                                {application !== undefined && (
                                    <span> ({application}{environment === undefined ? "" : ` in ${environment}`})</span>
                                )}
                            </li>
                        );
                    })}
                </ul>
            </Callout>
        </div>
    );
}

interface PublishProps {
    readonly draft: Schema<"Draft">;
    readonly onClose: () => void;
}

function PublishDialog({draft, onClose}: PublishProps): ReactElement {
    const {id, slug}: Workspace = useWorkspace();
    const {draft: working, select} = useDraft();
    const [message, setMessageText] = useState(draft.title);
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/drafts/{draftId}/publish", {
            params: {path: {workspaceId: id, draftId: draft.id}},
            body: {message: message.trim()},
        })),
        onSuccess: async revision => {
            if (working?.id === draft.id) {
                select(undefined);
            }

            onClose();

            announce(`Published as r${revision.number}`);

            await navigate({
                to: "/$workspace/revisions/$number",
                params: {workspace: slug, number: String(revision.number)},
                search: previous => ({env: previous.env}),
            });

            await client.invalidateQueries({queryKey: [id]});
        },
        onError: error => {
            if (isCode(error, "conflict")) {
                void client.invalidateQueries({queryKey: [id, "draft"]});
            }
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "draft", draft}}
                refusal={mutation.error}
                initial={message.trim()}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog
            open
            title="Publish"
            summary="Creates the next revision. Running instances change only when you deploy."
            onClose={onClose}
        >
            <Form
                action="Publish"
                busy={mutation.isPending}
                blocked={message.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="What changed and why">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={3}
                            maxLength={2000}
                            value={message}
                            onChange={event => setMessageText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
