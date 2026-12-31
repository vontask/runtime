import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {agentsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ReleaseName} from "@/features/releases/release-name";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Pair} from "@/ui/pair";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {assessInstance} from "./condition";
import {BatchBar} from "./instance-batch";
import {ScopeLink} from "./scope-link";

type Instance = Schema<"Instance">;
type Action = Schema<"InstanceCommand">["action"];

export type InstanceColumn = "application" | "environment" | "agent";

interface TableProps {
    readonly query: {
        readonly data: readonly Instance[] | undefined;
        readonly error: Error | null;
        readonly refetch: () => unknown;
    };
    readonly hidden?: readonly InstanceColumn[];
    readonly empty: string;
}

export function InstanceTable({query, hidden = [], empty}: TableProps): ReactElement {
    const {id, can, findEnvironment, holds} = useWorkspace();
    const {data, error, refetch} = query;
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const names = new Map((agents.data ?? []).map(agent => [agent.id, agent.name]));

    const columns = ([
        ["application", "Application"],
        ["environment", "Environment"],
        ["agent", "Agent"],
    ] as const).filter(([key]) => !hidden.includes(key));

    if (error !== null) {
        return <Failure error={error} subject="instances" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    if (data.length === 0) {
        return <p className="py-3 text-ink-mute">{empty}</p>;
    }

    const choices: readonly Instance[] = data.filter(({applicationId, environmentId, desired, observed}) =>
        observed.state !== "managed"
        && !desired.removed
        && can("instance.control", {scopeId: applicationId, environmentId}));

    const selectable: boolean = choices.length > 1;

    function mark(instanceId: string, chosen: boolean): void {
        const next = new Set(marked);

        if (chosen) {
            next.add(instanceId);
        } else {
            next.delete(instanceId);
        }

        setMarkedIds(next);
    }

    const ledger: ReactElement = (
        <Ledger
            label="Instances"
            columns={["Instance", "State", ...columns.map(([, label]) => label), "Release", ""]}
        >
            {data.map(instance => {
                const {tone, label} = assessInstance(instance);
                const {desired, observed} = instance;

                const title: ReactElement = (
                    <span className="font-mono text-code font-semibold sm:whitespace-nowrap">{instance.name}</span>
                );

                return (
                    <tr key={instance.id}>
                        <Cell>
                            {selectable && choices.includes(instance)
                                ? (
                                    <Checkbox
                                        label={title}
                                        checked={marked.has(instance.id)}
                                        onChange={chosen => mark(instance.id, chosen)}
                                    />
                                )
                                : title}
                            {observed.ports.map(port => port.host !== undefined && (
                                <span key={port.name} className="block text-note text-ink-mute">{port.name} {port.host}</span>
                            ))}
                        </Cell>
                        <Cell label="State">
                            <Status tone={tone}>{label}</Status>
                            {observed.state === "unknown" && observed.reportedAt !== undefined && (
                                <span className="block text-note text-ink-soft">
                                    Last seen <Moment at={observed.reportedAt} />
                                </span>
                            )}
                            {observed.message !== undefined && observed.message !== "" && (
                                <span className="block max-w-sm text-note text-ink-soft">{observed.message}</span>
                            )}
                            {observed.drifted.length > 0 && (
                                <span className="block max-w-sm font-mono text-note break-all text-ink-soft">
                                    {observed.drifted.slice(0, 3).join(", ")}
                                    {observed.drifted.length > 3 && `, and ${observed.drifted.length - 3} more`}
                                </span>
                            )}
                        </Cell>
                        {columns.map(([key, heading]) => (
                            <Cell key={key} label={heading}>
                                {key === "application" && (
                                    <ScopeLink
                                        scopeId={instance.applicationId}
                                        environmentId={instance.environmentId}
                                    />
                                )}
                                {key === "environment" && findEnvironment(instance.environmentId)?.name}
                                {key === "agent" && (instance.agentId === undefined
                                    ? <span className="text-ink-mute">None yet</span>
                                    : <AgentLink agentId={instance.agentId} name={names.get(instance.agentId)} />)}
                            </Cell>
                        ))}
                        <Cell label="Release">
                            <Pair
                                label="Release"
                                wanted={<ReleaseName releaseId={desired.releaseId} />}
                                seen={observed.releaseId === undefined
                                    ? "nothing yet"
                                    : <ReleaseName releaseId={observed.releaseId} />}
                                equal={desired.releaseId === observed.releaseId}
                                moving={instance.operationId !== undefined}
                            />
                        </Cell>
                        <Cell><InstanceMenu instance={instance} /></Cell>
                    </tr>
                );
            })}
        </Ledger>
    );

    if (!selectable) {
        return ledger;
    }

    // Marks on rows that a filter hides do not count, so a command never reaches an instance that is out of sight.
    return (
        <>
            <BatchBar
                choices={choices}
                chosen={choices.filter(instance => marked.has(instance.id))}
                onChoose={instances => setMarkedIds(new Set(instances.map(instance => instance.id)))}
            />
            {ledger}
        </>
    );
}

interface AgentProps {
    readonly agentId: string;
    readonly name: string | undefined;
}

export function AgentLink({agentId, name}: AgentProps): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to="/$workspace/agents/$agentId"
            params={{workspace: slug, agentId}}
            search={previous => ({env: previous.env})}
            className="whitespace-nowrap decoration-edge underline-offset-3 hover:underline"
        >
            {name ?? "Agent"}
        </Link>
    );
}

const DONE: Readonly<Record<Action, string>> = {start: "Start", stop: "Stop", restart: "Restart"};

function InstanceMenu({instance}: {readonly instance: Instance}): ReactElement | null {
    const {id, slug, can, findScope, findEnvironment} = useWorkspace();
    const {applicationId, environmentId, desired, observed, name, operationId} = instance;
    const [confirming, setConfirmAction] = useState<Action>();
    const client = useQueryClient();
    const announce = useToast();
    const controllable: boolean = can("instance.control", {scopeId: applicationId, environmentId});

    const mutation = useMutation({
        mutationFn: ({action, key}: {readonly action: Action; readonly key: string}) => unwrap(api.POST(
            "/workspaces/{workspaceId}/instances/{instanceId}/commands",
            {
                params: {path: {workspaceId: id, instanceId: instance.id}, header: {"Idempotency-Key": key}},
                body: {action},
            },
        )),
        onSuccess: (_, {action}) => {
            setConfirmAction(undefined);

            announce(`${DONE[action]} queued for ${name}`);
        },
        onError: (error, {action}) => action === "start" && announce(error.message, true),
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    if (observed.state === "managed" || desired.removed || (!controllable && operationId === undefined)) {
        return null;
    }

    return (
        <span className="inline-flex items-center gap-1">
            {operationId !== undefined && (
                <Link
                    to="/$workspace/operations/$operationId"
                    params={{workspace: slug, operationId}}
                    search={previous => ({env: previous.env})}
                    className="text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                >
                    Follow
                </Link>
            )}
            {controllable && (
                <Menu trigger={<Button small tone="quiet" icon="more" aria-label={`Actions for ${name}`} />}>
                    {!desired.running && (
                        <Item icon="start" onSelect={() => mutation.mutate({action: "start", key: createKey()})}>
                            Start
                        </Item>
                    )}
                    {desired.running && (
                        <>
                            <Item icon="restart" onSelect={() => setConfirmAction("restart")}>Restart</Item>
                            <Item icon="stop" onSelect={() => setConfirmAction("stop")}>Stop</Item>
                        </>
                    )}
                </Menu>
            )}
            {confirming !== undefined && (
                <Dialog
                    open
                    title={`${DONE[confirming]} ${name}?`}
                    onClose={() => {
                        setConfirmAction(undefined);

                        mutation.reset();
                    }}
                >
                    <Form
                        action={DONE[confirming]}
                        tone={confirming === "stop" ? "danger" : "primary"}
                        busy={mutation.isPending}
                        error={mutation.error}
                        onSubmit={() => mutation.mutate({action: confirming, key: createKey()})}
                        onCancel={() => setConfirmAction(undefined)}
                    >
                        <p>
                            {findScope(applicationId)?.scope.name} in {findEnvironment(environmentId)?.name} loses this
                            instance {confirming === "stop"
                                ? "until someone starts it again. Its files stay where they are."
                                : "while it restarts."}
                        </p>
                    </Form>
                </Dialog>
            )}
        </span>
    );
}
