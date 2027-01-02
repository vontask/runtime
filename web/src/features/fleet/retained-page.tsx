import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, movedRetentionQuery, operationsQuery, retainedQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {AgentLink} from "./instance-table";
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

    const columns: readonly Column<Retained>[] = [
        {
            key: "instance",
            label: "Instance",
            sort: ({instanceName}) => instanceName,
            render: ({instanceId, instanceName}) => {
                const operation: Operation | undefined = erasures.get(instanceId);

                return (
                    <>
                        <span className="font-medium break-all">{instanceName}</span>
                        {operation !== undefined && <ErasureState operation={operation} />}
                    </>
                );
            },
        },
        {
            key: "application",
            label: "Application",
            render: ({applicationId, environmentId}) => (
                <ScopeLink scopeId={applicationId} environmentId={environmentId} />
            ),
        },
        {
            key: "environment",
            label: "Environment",
            sort: ({environmentId}) => findEnvironment(environmentId)?.name,
            render: ({environmentId}) => findEnvironment(environmentId)?.name ?? "A removed environment",
        },
        {
            key: "machine",
            label: "Machine",
            sort: ({agentId}) => names.get(agentId),
            render: ({agentId}) => holds("agent.read")
                ? <AgentLink agentId={agentId} name={names.get(agentId)} />
                : <span className="text-ink-mute">Not visible to you</span>,
        },
        {
            key: "contents",
            label: "Contents",
            render: item => (
                <>
                    {describeContents(item)}
                    {item.volumes.length > 0 && (
                        <span className="block text-note break-all text-ink-mute">
                            {item.volumes.map(({name}) => name).join(", ")}
                        </span>
                    )}
                </>
            ),
        },
        {
            key: "size",
            label: "Size",
            numeric: true,
            sort: ({volumes}) => volumes.reduce((total, {bytes}) => total + (bytes ?? 0), 0),
            render: describeSize,
        },
        {
            key: "removed",
            label: "Removed",
            sort: ({removedAt}) => removedAt,
            render: ({removedAt}) => <Moment at={removedAt} />,
        },
        {
            key: "actions",
            label: "Actions",
            render: item => {
                const {instanceId, instanceName, applicationId, environmentId} = item;
                const operation: Operation | undefined = erasures.get(instanceId);
                const place = {scopeId: applicationId, environmentId};

                if ((operation !== undefined && operation.state !== "failed")
                    || !can("instance.control", place)
                    || !can("file.write", place)) {
                    return null;
                }

                return (
                    <span className="flex flex-wrap items-center gap-1 sm:flex-nowrap">
                        {item.volumes.length > 0 && (
                            <Button
                                small
                                aria-label={`Use data of ${instanceName}`}
                                onClick={() => setTakenItem(item)}
                            >
                                Use data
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
                );
            },
        },
    ];

    return (
        <Page
            title="Retained data"
            summary="Data of removed and moved instances that is still on its machine, where another instance can use it."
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
                <DataTable
                    label="Data of removed instances"
                    rows={items}
                    identify={({instanceId}) => instanceId}
                    describe={({instanceName}) => instanceName}
                    order="-removed"
                    columns={columns}
                />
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
                note="A move keeps the files and volumes on the former machine until somebody or the rule below
                    deletes them."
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
            note="Files and volumes stay on the former machine after a move, until they are deleted here or by the rule below."
        >
            <Ledger
                label="Data left by moves"
                columns={["Instance", "Application", "Machine", "Size", "Accepted", ""]}
            >
                {items.map(item => {
                    const {id, instanceName, applicationId, environmentId, agentId} = item;
                    const place = {scopeId: applicationId, environmentId};

                    return (
                        <tr key={id}>
                            <Cell>
                                <span className="font-medium break-all">{instanceName}</span>
                            </Cell>
                            <Cell label="Application">
                                <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                                <span className="block text-note text-ink-mute">
                                    {findEnvironment(environmentId)?.name ?? "A removed environment"}
                                </span>
                            </Cell>
                            <Cell label="Machine">{names.get(agentId) ?? "Not visible to you"}</Cell>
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
                ? "Moved data is no longer deleted automatically"
                : `Moved data is deleted ${rule.days} days after a move is accepted`);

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
            title="Automatic deletion of moved data"
            note="Counts whole days from when a move was accepted. Data of a move that nobody accepted is never deleted
                automatically."
        >
            {error !== null && data === undefined && (
                <Failure error={error} subject="the retention rule" retry={refetch} />
            )}
            <div className="flex flex-wrap items-end gap-3 border-t border-rule pt-3 pb-2">
                <p className="min-w-48 flex-1 text-ink-soft">
                    {data === undefined
                        ? "Loading…"
                        : data.days === undefined
                            ? "Off. Moved data is kept until somebody deletes it."
                            : `Moved data is deleted ${data.days} days after a move is accepted.`}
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
                            {data?.days === undefined ? "Turn on" : "Change"}
                        </Button>
                        {data?.days !== undefined && (
                            <Button tone="quiet" busy={save.isPending} onClick={() => save.mutate(null)}>
                                Turn off
                            </Button>
                        )}
                    </span>
                )}
            </div>
            {save.error !== null && preview === undefined && <Callout tone="warning">{save.error.message}</Callout>}
            {previewing.error !== null && <Callout tone="warning">{previewing.error.message}</Callout>}
            {preview !== undefined && (
                <Dialog
                    open
                    title={`Delete moved data after ${preview.days === 1 ? "1 day" : `${preview.days} days`}?`}
                    onClose={() => setPreview(undefined)}
                >
                    <Form
                        action={preview.count === 0 ? "Save" : "Save and delete"}
                        tone={preview.count === 0 ? "primary" : "danger"}
                        busy={save.isPending}
                        error={save.error}
                        onSubmit={() => save.mutate(preview.days)}
                        onCancel={() => setPreview(undefined)}
                    >
                        <p>
                            {preview.count === 0
                                ? "No data is old enough to be deleted now."
                                : `The data of ${preview.count} ${preview.count === 1 ? "move" : "moves"} is old `
                                    + `enough to be deleted now: ${formatBytes(preview.bytes)}. This cannot be undone.`}
                        </p>
                    </Form>
                </Dialog>
            )}
        </Section>
    );
}

interface ListProps extends Pick<Retained, "files" | "volumes"> {
    readonly filesBytes?: number | undefined;
}

function DataList({files, filesBytes, volumes}: ListProps): ReactElement {
    return (
        <ul aria-label="What will be deleted" className="border-t border-rule">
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
                    <span className="shrink-0 text-ink-soft">{filesBytes === undefined ? "Size not measured" : formatBytes(filesBytes)}</span>
                </li>
            )}
        </ul>
    );
}

interface NameProps {
    readonly name: string;
    readonly value: string;
    readonly onChange: (value: string) => void;
}

/** Asks for the name before data is deleted for good. */
function NameField({name, value, onChange}: NameProps): ReactElement {
    return (
        <Field
            label="Name of the instance"
            hint={<>Type <strong className="font-semibold text-ink">{name}</strong> to confirm.</>}
        >
            {links => (
                <Input
                    {...links}
                    autoFocus
                    autoCapitalize="none"
                    value={value}
                    onChange={event => onChange(event.target.value)}
                />
            )}
        </Field>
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
    const [typed, setTypedName] = useState("");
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
                blocked={typed.trim() !== instanceName}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    The instance keeps running where it is now. This deletes what the move left on
                    {" "}{agent ?? "its former machine"}:
                </p>
                <DataList files={item.files} filesBytes={item.filesBytes} volumes={item.volumes} />
                {acceptedAt === undefined && (
                    <Callout tone="warning">
                        The move has not been accepted. Deleting this data removes any way to return to it.
                    </Callout>
                )}
                <Callout tone="warning">This cannot be undone.</Callout>
                <NameField name={instanceName} value={typed} onChange={setTypedName} />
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
                <DataList files={files} volumes={volumes} />
                <Callout tone="warning">This cannot be undone. Runtime keeps no other copy of this data.</Callout>
                <NameField name={instanceName} value={typed} onChange={setTypedName} />
            </Form>
        </Dialog>
    );
}
