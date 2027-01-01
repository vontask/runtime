import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {agentsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {IncludeDialog} from "@/features/groups/include-dialog";
import {HooksDialog} from "@/features/hooks/hooks-dialog";
import {ReleaseName} from "@/features/releases/release-name";
import {AccessDialog} from "@/features/settings/instance-access";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Pair} from "@/ui/pair";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {assessInstance} from "./condition";
import {HoldDialog} from "./holds";
import {BatchBar} from "./instance-batch";
import {ReinstallDialog, ReinstallItem} from "./reinstall-dialog";
import {ScopeLink} from "./scope-link";

type Instance = Schema<"Instance">;
type Action = Exclude<Schema<"InstanceCommand">["action"], "run-hooks">;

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

    const choices: readonly Instance[] = data.filter(instance => {
        const {id: instanceId, applicationId, environmentId, desired, observed} = instance;

        return observed.state !== "managed"
            && !desired.removed
            && can("instance.control", {scopeId: applicationId, environmentId, instanceId});
    });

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

                const title: ReactElement = <InstanceName instance={instance} />;

                return (
                    <tr key={instance.id}>
                        <Cell>
                            {selectable && choices.includes(instance)
                                ? (
                                    <span className="flex items-start">
                                        <Checkbox
                                            label={<span className="sr-only">{instance.name}</span>}
                                            checked={marked.has(instance.id)}
                                            onChange={chosen => mark(instance.id, chosen)}
                                        />
                                        <span className="mt-0.5">{title}</span>
                                    </span>
                                )
                                : title}
                            {observed.ports.map(port => port.host !== undefined && (
                                <span key={port.name} className="block text-note text-ink-mute">{port.name} {port.host}</span>
                            ))}
                        </Cell>
                        <Cell label="State">
                            <Status tone={tone}>{label}</Status>
                            {instance.holds !== undefined && instance.holds.length > 0 && (
                                <span className="block max-w-sm text-note text-warn">
                                    {instance.holds[0]?.reason}
                                    {instance.holds.length > 1 && ` and ${instance.holds.length - 1} more`}
                                </span>
                            )}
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
                        <Cell><InstanceMenu linked instance={instance} /></Cell>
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

function InstanceName({instance: {id, name}}: {readonly instance: Instance}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to="/$workspace/instances/$instanceId"
            params={{workspace: slug, instanceId: id}}
            search={previous => ({env: previous.env})}
            className="font-mono text-code font-semibold decoration-edge underline-offset-3 hover:underline sm:whitespace-nowrap"
        >
            {name}
        </Link>
    );
}

const DONE: Readonly<Record<Action, string>> = {
    start: "Start", stop: "Stop", restart: "Restart", reinstall: "Reinstall",
};

interface MenuProps {
    readonly instance: Instance;
    /** Leads to the console and the files, which the instance's own page already shows. */
    readonly linked?: boolean;
}

export function InstanceMenu({instance, linked = false}: MenuProps): ReactElement | null {
    const {id, slug, can, holds, findScope, findEnvironment} = useWorkspace();
    const {applicationId, environmentId, desired, observed, name, operationId} = instance;
    const [confirming, setConfirmAction] = useState<Action>();
    const [opened, setMenuDialog] = useState<"reinstall" | "include" | "access" | "hold" | "hooks">();
    const client = useQueryClient();
    const announce = useToast();
    const navigate = useNavigate();
    const place = {scopeId: applicationId, environmentId, instanceId: instance.id};
    const controllable: boolean = observed.state !== "managed" && can("instance.control", place);
    const console: boolean = linked && observed.state !== "managed" && can("console.read", place);
    const files: boolean = linked && can("file.read", place);
    const includable: boolean = holds("group.manage");
    const grantable: boolean = can("access.manage", place);
    const operable: boolean = controllable || console || files || includable || grantable;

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

    if (desired.removed || (!operable && operationId === undefined)) {
        return null;
    }

    function openView(view: string): void {
        void navigate({
            to: "/$workspace/instances/$instanceId/$view",
            params: {workspace: slug, instanceId: instance.id, view},
            search: previous => ({env: previous.env}),
        });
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
            {operable && (
                <Menu trigger={<Button small tone="quiet" icon="more" aria-label={`Actions for ${name}`} />}>
                    {console && <Item icon="workload" onSelect={() => openView("console")}>Console</Item>}
                    {files && <Item icon="file" onSelect={() => openView("files")}>Files</Item>}
                    {controllable && (console || files) && <Divider />}
                    {controllable && !desired.running && (
                        <Item icon="start" onSelect={() => mutation.mutate({action: "start", key: createKey()})}>
                            Start
                        </Item>
                    )}
                    {controllable && desired.running && (
                        <>
                            <Item icon="restart" onSelect={() => setConfirmAction("restart")}>Restart</Item>
                            <Item icon="stop" onSelect={() => setConfirmAction("stop")}>Stop</Item>
                            <Item icon="run-hooks" onSelect={() => setMenuDialog("hooks")}>Run hooks</Item>
                        </>
                    )}
                    {controllable && desired.releaseId !== undefined && (
                        <ReinstallItem instance={instance} onSelect={() => setMenuDialog("reinstall")} />
                    )}
                    {controllable && (
                        <Item icon="hold" note="Keep it stopped until released" onSelect={() => setMenuDialog("hold")}>
                            Administrative hold
                        </Item>
                    )}
                    {(includable || grantable) && (controllable || console || files) && <Divider />}
                    {includable && (
                        <Item
                            icon="link"
                            note="Settings stay as they are"
                            onSelect={() => setMenuDialog("include")}
                        >
                            Add to group
                        </Item>
                    )}
                    {grantable && (
                        <Item icon="member" onSelect={() => setMenuDialog("access")}>Give access</Item>
                    )}
                </Menu>
            )}
            {opened === "hooks" && <HooksDialog instance={instance} onClose={() => setMenuDialog(undefined)} />}
            {opened === "reinstall" && (
                <ReinstallDialog instance={instance} onClose={() => setMenuDialog(undefined)} />
            )}
            {opened === "include" && (
                <IncludeDialog
                    subject={{kind: "instances", items: [instance]}}
                    onClose={() => setMenuDialog(undefined)}
                />
            )}
            {opened === "access" && <AccessDialog instance={instance} onClose={() => setMenuDialog(undefined)} />}
            {opened === "hold" && (
                <HoldDialog
                    target={{
                        kind: "instance",
                        id: instance.id,
                        name: instance.name,
                        scopeId: applicationId,
                        environmentId,
                    }}
                    activeHolds={instance.holds ?? []}
                    onClose={() => setMenuDialog(undefined)}
                />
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
