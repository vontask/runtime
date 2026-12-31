import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, movedRetentionQuery, operationsQuery, retainedQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {AgentLink} from "./instance-table";
import {InstanceTabs} from "./instance-tabs";
import {ScopeLink} from "./scope-link";
import {TakeoverDialog} from "./takeover-dialog";

type Retained = Schema<"RetainedData">;
type Moved = Schema<"MovedData">;
type Operation = Schema<"Operation">;

/** The list does not say that a deletion is under way, so the operations have to. The latest one of each counts. */
function useErasures(): ReadonlyMap<string, Operation> {
    const {id, holds} = useWorkspace();
    const enabled: boolean = holds("operation.read");
    const queued = useInfiniteQuery({...operationsQuery(id, {state: "queued"}), enabled});
    const leased = useInfiniteQuery({...operationsQuery(id, {state: "leased"}), enabled});
    const failed = useInfiniteQuery({...operationsQuery(id, {state: "failed"}), enabled});
    const pages = [queued, leased, failed].flatMap(({data}) => data?.pages ?? []);
    const latest = new Map<string, Operation>();

    for (const operation of pages.flatMap(page => page.items)) {
        const known: Operation | undefined = latest.get(operation.instanceId);

        if (operation.kind === "erase" && (known === undefined || known.createdAt < operation.createdAt)) {
            latest.set(operation.instanceId, operation);
        }
    }

    return latest;
}

/** The size of the files is never reported, so a total that includes them can only be a lower bound. */
export function describeSize({files, volumes}: Pick<Retained, "files" | "volumes">): string {
    const sizes: readonly number[] = volumes.flatMap(({bytes}) => bytes === undefined ? [] : [bytes]);

    if (sizes.length === 0) {
        return "Not measured";
    }

    const total: string = formatBytes(sizes.reduce((sum, size) => sum + size, 0));

    return files || sizes.length < volumes.length ? `At least ${total}` : total;
}

function describeContents({files, volumes}: Retained): string {
    const count: string = volumes.length === 1 ? "1 volume" : `${volumes.length} volumes`;

    if (volumes.length === 0) {
        return "Files";
    }

    return files ? `Files and ${count}` : count;
}

export function RetainedPage(): ReactElement {
    const {id, environment, findEnvironment, can, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(retainedQuery(id));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const names = new Map((agents.data ?? []).map(agent => [agent.id, agent.name]));
    const erasures: ReadonlyMap<string, Operation> = useErasures();
    const [chosen, setChosenItem] = useState<Retained>();
    const [taken, setTakenItem] = useState<Retained>();

    const items: readonly Retained[] | undefined = data?.items.filter(({environmentId}) => environment === undefined
        || environmentId === environment.id);

    const moved: readonly Moved[] | undefined = data?.moved.filter(({environmentId}) => environment === undefined
        || environmentId === environment.id);

    const [chosenMoved, setChosenMoved] = useState<Moved>();

    return (
        <Page
            title="Instances"
            summary="Volumes outlive their instance and stay on its machine. Another instance there can take them over."
            tabs={<InstanceTabs current="retained" />}
        >
            {error !== null && data === undefined && (
                <Failure error={error} subject="the data that was kept" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending />}
            {items?.length === 0 && (
                <Empty title={environment === undefined ? "No data is kept" : `No data is kept in ${environment.name}`}>
                    The volumes and files of an instance appear here once it has been removed.
                </Empty>
            )}
            {items !== undefined && items.length > 0 && (
                <Ledger
                    label="Data kept after removal"
                    columns={["Instance", "Application", "Agent", "Contents", "Size", "Removed", ""]}
                >
                    {items.map(item => {
                        const {instanceId, instanceName, applicationId, environmentId, agentId, removedAt} = item;
                        const operation: Operation | undefined = erasures.get(instanceId);
                        const running: boolean = operation !== undefined && operation.state !== "failed";
                        const place = {scopeId: applicationId, environmentId};

                        return (
                            <tr key={instanceId}>
                                <Cell>
                                    <span className="font-mono text-code font-semibold break-all">{instanceName}</span>
                                    {operation !== undefined && <ErasureState operation={operation} />}
                                </Cell>
                                <Cell label="Application">
                                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                                    <span className="block text-note text-ink-mute">
                                        {findEnvironment(environmentId)?.name ?? "A removed environment"}
                                    </span>
                                </Cell>
                                <Cell label="Agent">
                                    {holds("agent.read")
                                        ? <AgentLink agentId={agentId} name={names.get(agentId)} />
                                        : <span className="text-ink-mute">Not visible to you</span>}
                                </Cell>
                                <Cell label="Contents">
                                    {describeContents(item)}
                                    {item.volumes.length > 0 && (
                                        <span className="block font-mono text-note break-all text-ink-mute">
                                            {item.volumes.map(({name}) => name).join(", ")}
                                        </span>
                                    )}
                                </Cell>
                                <Cell label="Size">{describeSize(item)}</Cell>
                                <Cell label="Removed"><Moment at={removedAt} /></Cell>
                                <Cell>
                                    {!running && can("instance.control", place) && can("file.write", place) && (
                                        <span className="flex flex-wrap items-center gap-1 sm:flex-nowrap sm:justify-end">
                                            {item.volumes.length > 0 && (
                                                <Button
                                                    small
                                                    aria-label={`Take over a volume of ${instanceName}`}
                                                    onClick={() => setTakenItem(item)}
                                                >
                                                    Take over
                                                </Button>
                                            )}
                                            <Button
                                                small
                                                tone="quiet"
                                                icon="remove"
                                                aria-label={`Delete the data of ${instanceName}`}
                                                onClick={() => setChosenItem(item)}
                                            >
                                                Delete
                                            </Button>
                                        </span>
                                    )}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            <MovedDataSection items={moved} names={names} onChoose={setChosenMoved} />
            <MovedRetentionSection />
            {taken !== undefined && (
                <TakeoverDialog item={taken} agent={names.get(taken.agentId)} onClose={() => setTakenItem(undefined)} />
            )}
            {chosen !== undefined && (
                <EraseDialog item={chosen} agent={names.get(chosen.agentId)} onClose={() => setChosenItem(undefined)} />
            )}
            {chosenMoved !== undefined && (
                <MovedEraseDialog
                    item={chosenMoved}
                    agent={names.get(chosenMoved.agentId)}
                    onClose={() => setChosenMoved(undefined)}
                />
            )}
        </Page>
    );
}

interface MovedSectionProps {
    readonly items: readonly Moved[] | undefined;
    readonly names: ReadonlyMap<string, string>;
    readonly onChoose: (item: Moved) => void;
}

function describeMoved(item: Moved): string {
    const sizes: readonly number[] = item.volumes.flatMap(({bytes}) => bytes === undefined ? [] : [bytes]);
    const all: readonly number[] = item.filesBytes === undefined ? sizes : [item.filesBytes, ...sizes];

    if (all.length === 0) {
        return "Not measured";
    }

    const complete: boolean = !item.files || item.filesBytes !== undefined;

    return `${complete && sizes.length === item.volumes.length ? "" : "At least "}${formatBytes(
        all.reduce((sum, size) => sum + size, 0),
    )}`;
}

function MovedDataSection({items, names, onChoose}: MovedSectionProps): ReactElement {
    const {environment, findEnvironment, can} = useWorkspace();

    if (items === undefined) {
        return <Section title="Data left by moves"><Pending rows={1} /></Section>;
    }

    if (items.length === 0) {
        return (
            <Section
                title="Data left by moves"
                note="A relocation keeps the files and volumes on the former machine until they are deleted or a
                    retention rule ends."
            >
                <p className="py-2 text-ink-mute">
                    {environment === undefined
                        ? "No moved data is kept."
                        : `No moved data is kept in ${environment.name}.`}
                </p>
            </Section>
        );
    }

    return (
        <Section
            title="Data left by moves"
            note="Files and volumes stay on the former machine after a relocation. Retention counts from acceptance."
        >
            <Ledger
                label="Data left by moves"
                columns={["Instance", "Application", "Machine", "Placement", "Size", "Accepted", ""]}
            >
                {items.map(item => {
                    const {id, instanceName, applicationId, environmentId, agentId, placement} = item;
                    const place = {scopeId: applicationId, environmentId};

                    return (
                        <tr key={id}>
                            <Cell>
                                <span className="font-mono text-code font-semibold break-all">{instanceName}</span>
                            </Cell>
                            <Cell label="Application">
                                <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                                <span className="block text-note text-ink-mute">
                                    {findEnvironment(environmentId)?.name ?? "A removed environment"}
                                </span>
                            </Cell>
                            <Cell label="Machine">{names.get(agentId) ?? agentId}</Cell>
                            <Cell label="Placement">{placement}</Cell>
                            <Cell label="Size">{describeMoved(item)}</Cell>
                            <Cell label="Accepted">
                                {item.acceptedAt === undefined ? "Not yet" : <Moment at={item.acceptedAt} />}
                            </Cell>
                            <Cell>
                                {can("instance.control", place) && can("file.write", place) && (
                                    <span className="flex justify-end">
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="remove"
                                            aria-label={`Delete the moved data of ${instanceName}`}
                                            onClick={() => onChoose(item)}
                                        >
                                            Delete
                                        </Button>
                                    </span>
                                )}
                            </Cell>
                        </tr>
                    );
                })}
            </Ledger>
        </Section>
    );
}

function MovedRetentionSection(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(movedRetentionQuery(id));
    const [days, setDays] = useState("");
    const [preview, setPreview] = useState<Schema<"MovedDataRetentionPreview">>();
    const client = useQueryClient();
    const announce = useToast();
    const editable: boolean = can("policy.manage");

    const save = useMutation({
        mutationFn: (value: number | null) => unwrap(api.PUT("/workspaces/{workspaceId}/retained-data/retention", {
            params: {path: {workspaceId: id}},
            body: {days: value},
        })),
        onSuccess: rule => {
            announce(rule.days === undefined
                ? "Moved-data retention rule removed"
                : `Moved data is kept for ${rule.days} days after acceptance`);

            setPreview(undefined);
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "retained"]}),
    });

    const previewing = useMutation({
        mutationFn: (value: number) => unwrap(api.GET("/workspaces/{workspaceId}/retained-data/retention/preview", {
            params: {path: {workspaceId: id}, query: {days: value}},
        })),
        onSuccess: result => setPreview(result),
    });

    const parsed: number = Number.parseInt(days, 10);
    const valid: boolean = Number.isInteger(parsed) && parsed >= 1 && parsed <= 3650;

    return (
        <Section
            title="Retention of moved data"
            note="Whole days after acceptance of a relocation. Data of a move that nobody accepted is never deleted by
                a rule."
        >
            {error !== null && data === undefined && (
                <Failure error={error} subject="the retention rule" retry={refetch} />
            )}
            <div className="flex flex-wrap items-end gap-3 border-t border-edge pt-3 pb-2">
                <p className="min-w-48 flex-1 text-ink-soft">
                    {data === undefined
                        ? "Loading…"
                        : data.days === undefined
                            ? "No rule. Moved data is kept until somebody deletes it."
                            : `Moved data is deleted ${data.days} days after acceptance.`}
                </p>
                {editable && (
                    <span className="flex flex-wrap items-end gap-2">
                        <Field label="Days">
                            {links => (
                                <Input
                                    {...links}
                                    inputMode="numeric"
                                    className="w-24"
                                    value={days}
                                    onChange={event => setDays(event.target.value)}
                                />
                            )}
                        </Field>
                        <Button
                            busy={previewing.isPending}
                            disabled={!valid}
                            onClick={() => previewing.mutate(parsed)}
                        >
                            Preview
                        </Button>
                        <Button
                            tone="primary"
                            busy={save.isPending}
                            disabled={!valid}
                            onClick={() => save.mutate(parsed)}
                        >
                            {data?.days === undefined ? "Set rule" : "Change rule"}
                        </Button>
                        {data?.days !== undefined && (
                            <Button tone="quiet" busy={save.isPending} onClick={() => save.mutate(null)}>
                                Remove
                            </Button>
                        )}
                    </span>
                )}
            </div>
            {save.error !== null && <Callout tone="warning">{save.error.message}</Callout>}
            {previewing.error !== null && <Callout tone="warning">{previewing.error.message}</Callout>}
            {preview !== undefined && (
                <p className="border-t border-rule py-2 text-ink-soft">
                    A {preview.days}-day rule would delete {preview.count} {preview.count === 1 ? "entry" : "entries"}
                    {" "}now, freeing {formatBytes(preview.bytes)}.
                </p>
            )}
        </Section>
    );
}

interface MovedEraseProps {
    readonly item: Moved;
    readonly agent: string | undefined;
    readonly onClose: () => void;
}

function MovedEraseDialog({item, agent, onClose}: MovedEraseProps): ReactElement {
    const {id} = useWorkspace();
    const {instanceId, instanceName, agentId, placement, acceptedAt} = item;
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.DELETE("/workspaces/{workspaceId}/retained-data/{instanceId}", {
            params: {
                path: {workspaceId: id, instanceId},
                query: {agentId, placement, confirm: acceptedAt === undefined},
            },
        })),
        onSuccess: () => {
            announce(`Deletion of the moved data of ${instanceName} queued`);
            onClose();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "retained"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    return (
        <Dialog open title={`Delete the moved data of ${instanceName}?`} onClose={onClose}>
            <Form
                action="Delete moved data"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    This deletes the files and volumes that placement {placement} left on
                    {" "}{agent ?? "its former machine"}. The instance keeps running where it is now.
                </p>
                {acceptedAt === undefined && (
                    <Callout tone="warning">
                        The move has not been accepted. Deleting this data removes any way to return to it.
                    </Callout>
                )}
                <Callout tone="warning">This cannot be undone.</Callout>
            </Form>
        </Dialog>
    );
}

function ErasureState({operation: {id: operationId, state}}: {readonly operation: Operation}): ReactElement {
    const {slug} = useWorkspace();
    const failed: boolean = state === "failed";

    return (
        <span className="flex flex-wrap items-center gap-x-2 text-note">
            <Status tone={failed ? "failed" : "moving"}>{failed ? "Deletion failed" : "Deleting"}</Status>
            <Link
                to="/$workspace/operations/$operationId"
                params={{workspace: slug, operationId}}
                search={previous => ({env: previous.env})}
                className="text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
            >
                {failed ? "See why" : "Follow"}
            </Link>
        </span>
    );
}

interface EraseProps {
    readonly item: Retained;
    readonly agent: string | undefined;
    readonly onClose: () => void;
}

function EraseDialog({item, agent, onClose}: EraseProps): ReactElement {
    const {id} = useWorkspace();
    const {instanceId, instanceName, files, volumes, removedAt} = item;
    const [typed, setTypedName] = useState("");
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.DELETE("/workspaces/{workspaceId}/retained-data/{instanceId}", {
            params: {path: {workspaceId: id, instanceId}},
        })),
        onSuccess: () => {
            announce(`Deletion of the data of ${instanceName} queued`);

            onClose();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "retained"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    return (
        <Dialog open title={`Delete the data of ${instanceName}?`} onClose={onClose}>
            <Form
                action="Delete data"
                tone="danger"
                busy={mutation.isPending}
                blocked={typed.trim() !== instanceName}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    The instance was removed <Moment at={removedAt} />. This deletes from {agent ?? "its machine"}:
                </p>
                <ul aria-label="What will be deleted" className="border-t border-edge">
                    {volumes.map(({name, bytes}) => (
                        <li key={name} className="flex justify-between gap-4 border-b border-rule py-1.5">
                            <span className="min-w-0 break-all">
                                Volume <strong className="font-semibold">{name}</strong>
                            </span>
                            <span className="shrink-0 text-ink-soft">
                                {bytes === undefined ? "Size not measured" : formatBytes(bytes)}
                            </span>
                        </li>
                    ))}
                    {files && (
                        <li className="flex justify-between gap-4 border-b border-rule py-1.5">
                            <span>The files of the instance</span>
                            <span className="shrink-0 text-ink-soft">Size not measured</span>
                        </li>
                    )}
                </ul>
                <Callout tone="warning">This cannot be undone. Runtime keeps no other copy of this data.</Callout>
                <Field
                    label="Name of the instance"
                    hint={<>Type <strong className="font-semibold text-ink">{instanceName}</strong> to confirm.</>}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            autoFocus
                            autoCapitalize="none"
                            value={typed}
                            onChange={event => setTypedName(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
