import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, operationsQuery, retainedQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {AgentLink} from "./instance-table";
import {InstanceTabs} from "./instance-tabs";
import {ScopeLink} from "./scope-link";
import {TakeoverDialog} from "./takeover-dialog";

type Retained = Schema<"RetainedData">;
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
            {taken !== undefined && (
                <TakeoverDialog item={taken} agent={names.get(taken.agentId)} onClose={() => setTakenItem(undefined)} />
            )}
            {chosen !== undefined && (
                <EraseDialog item={chosen} agent={names.get(chosen.agentId)} onClose={() => setChosenItem(undefined)} />
            )}
        </Page>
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
                <Field label="Name of the instance" hint={<>Type <strong className="font-semibold text-ink">{instanceName}</strong> to confirm.</>}>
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
