import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {ApiError, api, settle, unwrap, type Schema} from "@/api/client";
import {agentsQuery, capacityQuery, instancesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {CapacityBar, formatCores, formatMemory} from "./capacity-bar";
import {assessAgent} from "./condition";
import {InstanceTable} from "./instance-table";

type Agent = Schema<"Agent">;

export function AgentPage(): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {agentId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(agentsQuery(id));
    const [intent, setDialogIntent] = useState<"rename" | "revoke">();
    const client = useQueryClient();
    const announce = useToast();
    const agent: Agent | undefined = data?.find(item => item.id === agentId);

    const cordon = useMutation({
        mutationFn: (cordoned: boolean) => unwrap(api.PATCH("/workspaces/{workspaceId}/agents/{agentId}", {
            params: {path: {workspaceId: id, agentId}},
            body: {cordoned},
        })),
        onSuccess: ({name, cordoned}) => announce(cordoned
            ? `${name} takes no new instances`
            : `${name} takes new instances again`),
        onError: failure => announce(failure.message, true),
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "agent"]}),
            client.invalidateQueries({queryKey: [id, "capacity"]}),
        ]),
    });

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this agent" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    if (agent === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={new ApiError("not_found", "No such agent.", 404)} subject="this agent" />
            </div>
        );
    }

    const {tone, label} = assessAgent(agent);

    return (
        <Page
            title={agent.name}
            trail={(
                <Link
                    to="/$workspace/agents"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="hover:text-ink hover:underline"
                >
                    Agents
                </Link>
            )}
            summary={(
                <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
                    <Status tone={tone}>{label}</Status>
                    {agent.cordoned && label !== "Cordoned" && <span>Cordoned</span>}
                    {agent.reportedAt !== undefined && <span>Reported <Moment at={agent.reportedAt} /></span>}
                </span>
            )}
            actions={agent.state !== "revoked" && can("agent.manage") && (
                <>
                    <Button busy={cordon.isPending} onClick={() => cordon.mutate(!agent.cordoned)}>
                        {agent.cordoned ? "Uncordon" : "Cordon"}
                    </Button>
                    <Menu trigger={<Button icon="more" aria-label="Agent actions" />}>
                        <Item onSelect={() => setDialogIntent("rename")}>Rename</Item>
                        <Item icon="remove" danger onSelect={() => setDialogIntent("revoke")}>Revoke</Item>
                    </Menu>
                </>
            )}
        >
            <AgentFacts agent={agent} />
            <Section title="Assigned instances">
                <AssignedInstances agentId={agent.id} />
            </Section>
            {intent === "rename" && <RenameDialog agent={agent} onClose={() => setDialogIntent(undefined)} />}
            {intent === "revoke" && <RevokeDialog agent={agent} onClose={() => setDialogIntent(undefined)} />}
        </Page>
    );
}

function AgentFacts({agent}: {readonly agent: Agent}): ReactElement {
    const {id} = useWorkspace();
    const {data} = useQuery(capacityQuery(id));
    const room = data?.agents.find(entry => entry.agentId === agent.id);
    const total = room?.total ?? agent.capacity;
    const labels: readonly (readonly [string, string])[] = Object.entries(agent.labels);

    return (
        <dl className="grid gap-x-10 border-t border-edge sm:grid-cols-2 [&>div]:grid [&>div]:grid-cols-[7rem_minmax(0,1fr)] [&>div]:gap-3 [&>div]:border-b [&>div]:border-rule [&>div]:py-2.5 [&_dt]:text-ink-mute">
            <div>
                <dt>Memory</dt>
                <dd>
                    <CapacityBar
                        label="Memory"
                        total={total.memoryBytes}
                        reserved={room?.reserved.memoryBytes}
                        format={formatMemory}
                    />
                </dd>
            </div>
            <div>
                <dt>CPU</dt>
                <dd>
                    <CapacityBar
                        label="CPU"
                        total={total.cpuMillis}
                        reserved={room?.reserved.cpuMillis}
                        format={formatCores}
                    />
                </dd>
            </div>
            <div><dt>Platform</dt><dd>{agent.platform ?? "Unknown"}</dd></div>
            <div><dt>Agent version</dt><dd className="font-mono text-code">{agent.build ?? "Unknown"}</dd></div>
            <div>
                <dt>Labels</dt>
                <dd className="font-mono text-code break-all">
                    {labels.length === 0
                        ? <span className="font-sans text-base text-ink-mute">None</span>
                        : labels.map(([key, value]) => <span key={key} className="block">{key}={value}</span>)}
                </dd>
            </div>
            <div>
                <dt>Providers</dt>
                <dd>
                    {agent.providers.length === 0 && <span className="text-ink-mute">None reported</span>}
                    {agent.providers.map(({name, available, message}) => (
                        <div key={name}>
                            <Status tone={available ? "settled" : "warning"}>
                                {name}{!available && ", unavailable"}
                            </Status>
                            {message !== undefined && message !== "" && <p className="text-note text-ink-soft">{message}</p>}
                        </div>
                    ))}
                </dd>
            </div>
        </dl>
    );
}

function AssignedInstances({agentId}: {readonly agentId: string}): ReactElement {
    const {id} = useWorkspace();
    const query = useQuery(instancesQuery(id, {agentId}));

    return <InstanceTable query={query} hidden={["agent"]} empty="Nothing is assigned to this agent." />;
}

interface DialogProps {
    readonly agent: Agent;
    readonly onClose: () => void;
}

function RenameDialog({agent, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setAgentName] = useState(agent.name);
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}/agents/{agentId}", {
            params: {path: {workspaceId: id, agentId: agent.id}},
            body: {name: name.trim()},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "agent"]});

            onClose();
        },
    });

    return (
        <Dialog open title="Rename agent" onClose={onClose}>
            <Form
                action="Rename"
                busy={mutation.isPending}
                blocked={name.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setAgentName(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function RevokeDialog({agent, onClose}: DialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/agents/{agentId}", {
            params: {path: {workspaceId: id, agentId: agent.id}},
        })),
        onSuccess: async () => {
            announce(`${agent.name} revoked`);

            await navigate({
                to: "/$workspace/agents",
                params: {workspace: slug},
                search: previous => ({env: previous.env}),
            });

            await client.invalidateQueries({queryKey: [id]});
        },
    });

    return (
        <Dialog open title={`Revoke ${agent.name}?`} onClose={onClose}>
            <Form
                action="Revoke"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Its credential stops working. Applications on the machine keep running, but Runtime can no longer
                    see or change them. To bring the machine back, enrol it again.
                </p>
            </Form>
        </Dialog>
    );
}
