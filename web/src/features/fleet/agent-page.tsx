import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {ApiError, type Schema} from "@/api/client";
import {agentsQuery, capacityQuery, instancesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {CapacityBar, formatCores, formatMemory} from "./capacity-bar";
import {assessAgent} from "./condition";
import {InstanceTable} from "./instance-table";
import {useMachineActions} from "./machine-actions";

type Agent = Schema<"Agent">;

export function AgentPage(): ReactElement {
    const {id, slug} = useWorkspace();
    const {agentId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(agentsQuery(id));
    const navigate = useNavigate();
    const agent: Agent | undefined = data?.find(item => item.id === agentId);

    const {items, dialogs} = useMachineActions(() => navigate({
        to: "/$workspace/agents",
        params: {workspace: slug},
        search: previous => ({env: previous.env}),
    }));

    const crumbs: readonly ReactElement[] = [
        <Link to="/$workspace/agents" params={{workspace: slug}} search={previous => ({env: previous.env})}>
            Machines
        </Link>,
    ];

    if (agent === undefined) {
        return (
            <Page title="Machine" crumbs={crumbs}>
                {error !== null && <Failure error={error} subject="this machine" retry={refetch} />}
                {error === null && data === undefined && <Pending />}
                {data !== undefined && (
                    <Failure error={new ApiError("not_found", "No such machine.", 404)} subject="this machine" />
                )}
            </Page>
        );
    }

    const {tone, label} = assessAgent(agent);
    const actions: ReactNode = items(agent);

    return (
        <Page
            title={agent.name}
            crumbs={crumbs}
            summary={(
                <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
                    <Status tone={tone}>{label}</Status>
                    {agent.cordoned && label !== "No new instances" && <span>No new instances</span>}
                    {agent.reportedAt !== undefined && <span>Reported <Moment at={agent.reportedAt} /></span>}
                </span>
            )}
            actions={actions !== null && (
                <Menu trigger={<Button icon="more" aria-label="Machine actions">Actions</Button>}>{actions}</Menu>
            )}
        >
            <AgentFacts agent={agent} />
            <Section title="Instances on this machine">
                <AssignedInstances agentId={agent.id} />
            </Section>
            {dialogs}
        </Page>
    );
}

export function AgentFacts({agent}: {readonly agent: Agent}): ReactElement {
    const {id} = useWorkspace();
    const {data} = useQuery(capacityQuery(id));
    const room = data?.agents.find(entry => entry.agentId === agent.id);
    const total = room?.total ?? agent.capacity;
    const labels: readonly (readonly [string, string])[] = Object.entries(agent.labels);

    return (
        <div className="@container">
            <dl className="grid gap-x-10 border-t border-edge @xl:grid-cols-2 [&>div]:grid [&>div]:grid-cols-[7rem_minmax(0,1fr)] [&>div]:gap-3 [&>div]:border-b [&>div]:border-rule [&>div]:py-2.5 [&_dt]:text-ink-mute">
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
                    <dt>Runs with</dt>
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
        </div>
    );
}

function AssignedInstances({agentId}: {readonly agentId: string}): ReactElement {
    const {id} = useWorkspace();
    const query = useQuery(instancesQuery(id, {agentId}));

    return <InstanceTable query={query} hidden={["agent"]} empty="No instance is on this machine." />;
}
