import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, isCode, settle, unwrap, type Schema} from "@/api/client";
import {changesQuery, diffQuery, draftQuery, previewQuery, type DiffRequest} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {resolveKind} from "@/features/configuration/layers";
import {VariableValue} from "@/features/configuration/item-pane";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {Icon, type IconName} from "@/ui/icon";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {useDraft} from "./working-draft";

type Change = Schema<"Change">;

const KIND_ICONS: Readonly<Record<Schema<"EntryKind">, IconName>> = {
    file: "file",
    patch: "patch",
    exclusion: "exclusion",
    variable: "variable",
    workload: "workload",
};

const KIND_VERBS: Readonly<Record<Schema<"EntryKind">, string>> = {
    file: "File",
    patch: "Patch",
    exclusion: "Excluded",
    variable: "Variable",
    workload: "Workload",
};

function describeChange({delete: removed, entryId, kind}: Schema<"Change">): string {
    if (removed) {
        return "Removed";
    }

    return entryId === undefined && kind !== "exclusion" ? `New ${KIND_VERBS[kind].toLowerCase()}` : KIND_VERBS[kind];
}

export function DraftPage(): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {draftId = ""} = useParams({strict: false});
    const {data: draft, error, refetch} = useQuery(draftQuery(id, draftId));
    const {draft: working, select} = useDraft();
    const [publishing, setPublishOpen] = useState(false);
    const changes = useQuery({...changesQuery(id, draftId), enabled: draft !== undefined});
    const open: boolean = draft?.state === "open";
    const preview = useInfiniteQuery({...previewQuery(id, draftId), enabled: open && (draft?.changeCount ?? 0) > 0});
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
    const items: readonly Change[] = changes.data ?? [];

    const publishable: boolean = items.every(({scopeId, environmentId}) => can(
        "config.publish",
        {scopeId, environmentId},
    ));

    const stuck: boolean = introduced.length > 0 || conflicts.length > 0;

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
                        <Item icon="remove" danger onSelect={() => disposal.mutate()}>Discard draft</Item>
                    </Menu>
                    <Button
                        tone="primary"
                        disabled={items.length === 0 || stuck || !publishable || !preview.isSuccess}
                        onClick={() => setPublishOpen(true)}
                    >
                        Publish
                    </Button>
                </>
            )}
        >
            {open && items.length > 0 && !publishable && (
                <Callout>
                    You can edit this draft but not publish it. Publishing needs access to every scope it changes.
                </Callout>
            )}
            {open && conflicts.length > 0 && <Conflicts conflicts={conflicts} />}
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
                        <Impact draftId={draftId} items={preview.data.pages.flatMap(page => page.items)} />
                    )}
                    <More query={preview} />
                </Section>
            )}
            {publishing && <PublishDialog draft={draft} onClose={() => setPublishOpen(false)} />}
        </Page>
    );
}

function Conflicts({conflicts}: {readonly conflicts: readonly Schema<"Conflict">[]}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">Someone published over part of this draft</p>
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

interface ChangeProps {
    readonly draftId: string;
    readonly changes: readonly Change[];
    readonly conflicts: ReadonlySet<string>;
    readonly editable: boolean;
}

function ChangeTable({draftId, changes, conflicts, editable}: ChangeProps): ReactElement {
    const {id, slug, findScope, findEnvironment, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const removal = useMutation({
        mutationFn: (changeId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/drafts/{draftId}/changes/{changeId}",
            {params: {path: {workspaceId: id, draftId, changeId}}},
        )),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });

    return (
        <Ledger label="Changes" columns={["What", "Kind", "On", "Applies to", ""]}>
            {changes.map(change => {
                const {scopeId, environmentId, kind, path} = change;

                return (
                    <tr key={change.id}>
                        <Cell>
                            <span className="inline-flex items-baseline gap-2">
                                <Icon name={KIND_ICONS[kind]} className="self-center text-ink-mute" />
                                <Link
                                    to="/$workspace/scopes/$scopeId/$view"
                                    params={{workspace: slug, scopeId, view: "configuration"}}
                                    search={previous => ({
                                        env: findEnvironment(environmentId)?.slug ?? previous.env,
                                        item: `${resolveKind(kind)}:${path}`,
                                    })}
                                    className={`font-mono text-code font-semibold break-all decoration-edge underline-offset-3 hover:underline ${change.delete ? "line-through" : ""}`}
                                >
                                    {kind === "workload" ? "How it runs" : path}
                                </Link>
                            </span>
                            {conflicts.has(change.id) && <span className="ml-2 text-note text-warn">Conflict</span>}
                        </Cell>
                        <Cell label="Kind">
                            {describeChange(change)}
                            {change.mandatory && <span className="ml-2 text-note text-ink-mute">Mandatory</span>}
                        </Cell>
                        <Cell label="On"><ScopeLink scopeId={scopeId} /></Cell>
                        <Cell label="Applies to">{findEnvironment(environmentId)?.name ?? "All environments"}</Cell>
                        <Cell>
                            {editable && findScope(scopeId) !== undefined
                                && can("config.write", {scopeId, environmentId}) && (
                                <Button
                                    small
                                    tone="quiet"
                                    disabled={removal.isPending}
                                    onClick={() => removal.mutate(change.id)}
                                >
                                    Remove
                                </Button>
                            )}
                        </Cell>
                    </tr>
                );
            })}
        </Ledger>
    );
}

function describeImpact(item: Schema<"PreviewItem">): string {
    const {addedFiles, changedFiles, removedFiles, changedVariables, workloadChanged} = item;

    const parts: readonly string[] = [
        ...(addedFiles > 0 ? [`${addedFiles} added`] : []),
        ...(changedFiles > 0 ? [`${changedFiles} changed`] : []),
        ...(removedFiles > 0 ? [`${removedFiles} removed`] : []),
        ...(changedVariables > 0 ? [changedVariables === 1 ? "1 variable" : `${changedVariables} variables`] : []),
        ...(workloadChanged ? ["how it runs"] : []),
    ];

    return parts.length === 0 ? "No effective change" : parts.join(", ");
}

interface ImpactProps {
    readonly draftId: string;
    readonly items: readonly Schema<"PreviewItem">[];
}

function Impact({draftId, items}: ImpactProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();
    const [chosen, setChosenKey] = useState<string>();

    if (items.length === 0) {
        return <p className="py-2 text-ink-mute">No application would change.</p>;
    }

    // The first difference is open from the start, because reviewing it is the reason to be here.
    const current: string = chosen ?? `${items[0]?.applicationId}/${items[0]?.environmentId}`;

    return (
        <ol className="border-t border-edge">
            {items.map(item => {
                const {applicationId, environmentId, applicationPath} = item;
                const key = `${applicationId}/${environmentId}`;
                const open: boolean = key === current;

                return (
                    <li key={key} className="border-b border-rule">
                        <button
                            type="button"
                            aria-expanded={open}
                            onClick={() => setChosenKey(open ? "" : key)}
                            className="flex min-h-11 w-full flex-wrap items-center gap-x-3 py-1.5 text-left -outline-offset-2 hover:bg-sunk"
                        >
                            <Icon name={open ? "down" : "right"} className="text-ink-mute" />
                            <span className="font-medium">{findScope(applicationId)?.scope.name ?? applicationPath}</span>
                            <span className="text-ink-mute">{findEnvironment(environmentId)?.name}</span>
                            <span className="ml-auto text-ink-soft max-sm:basis-full max-sm:pl-7">{describeImpact(item)}</span>
                        </button>
                        {open && <Difference draftId={draftId} request={{applicationId, environmentId}} />}
                    </li>
                );
            })}
        </ol>
    );
}

interface DifferenceProps {
    readonly draftId: string;
    readonly request: DiffRequest;
}

const STATUS_MARKS: Readonly<Record<Schema<"DiffStatus">, readonly [string, string]>> = {
    added: ["Added", "text-gain"],
    changed: ["Changed", "text-ink-soft"],
    removed: ["Removed", "text-fail"],
};

interface EntryProps {
    readonly name: string;
    readonly status: Schema<"DiffStatus">;
    readonly children: ReactNode;
}

function DifferenceEntry({name, status, children}: EntryProps): ReactElement {
    const [label, colour] = STATUS_MARKS[status];

    return (
        <div>
            <h3 className="mb-1.5 flex items-baseline gap-3">
                <span className="font-mono text-code font-semibold break-all">{name}</span>
                <span className={`text-note ${colour}`}>{label}</span>
            </h3>
            {children}
        </div>
    );
}

function Difference({draftId, request}: DifferenceProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(diffQuery(id, draftId, request));

    if (error !== null) {
        return <Failure error={error} subject="this comparison" retry={refetch} />;
    }

    if (data === undefined) {
        return <div className="pb-4 pl-7"><Pending rows={3} /></div>;
    }

    const {files, variables, workloadChanged, beforeWorkload, afterWorkload, violations} = data;

    return (
        <div className="grid gap-5 pt-1 pb-6 sm:pl-7">
            {violations.map(({code, message}) => (
                <Callout key={`${code}/${message}`} tone="warning">{message}</Callout>
            ))}
            {files.map(file => (
                <DifferenceEntry key={file.path} name={file.path} status={file.status}>
                    {file.binary || file.truncated
                        ? (
                            <p className="text-ink-soft">
                                {file.binary ? "Binary content cannot be compared here." : "Too large to compare here."}
                            </p>
                        )
                        : (
                            <CodeView
                                label={`Changes to ${file.path}`}
                                path={file.path}
                                value={file.afterText ?? ""}
                                original={file.beforeText ?? ""}
                            />
                        )}
                </DifferenceEntry>
            ))}
            {variables.map(({name, status, before, after}) => (
                <DifferenceEntry key={name} name={name} status={status}>
                    <div className="grid gap-1.5">
                        {before !== undefined && <div className="opacity-70"><span className="sr-only">Before: </span><VariableValue source={before} /></div>}
                        {before !== undefined && after !== undefined && <span className="text-note text-ink-mute">becomes</span>}
                        {after !== undefined && <VariableValue source={after} />}
                    </div>
                </DifferenceEntry>
            ))}
            {workloadChanged && (
                <DifferenceEntry name="How it runs" status="changed">
                    <CodeView
                        label="Changes to how it runs"
                        path="workload.json"
                        value={JSON.stringify(afterWorkload ?? {}, null, 2)}
                        original={JSON.stringify(beforeWorkload ?? {}, null, 2)}
                    />
                </DifferenceEntry>
            )}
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
