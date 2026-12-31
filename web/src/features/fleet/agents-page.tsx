import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {agentsQuery, capacityQuery, enrolmentsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {describeResources} from "@/features/configuration/workload-summary";
import {Button} from "@/ui/button";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Glyph, Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {CapacityBar, formatCores, formatMemory} from "./capacity-bar";
import {assessAgent} from "./condition";
import {EnrolmentDialog} from "./enrolment-dialog";
import {AgentLink} from "./instance-table";
import {ScopeLink} from "./scope-link";

export function AgentsPage(): ReactElement {
    const {id, can} = useWorkspace();
    const [enrolling, setEnrolmentOpen] = useState(false);
    const agents = useQuery(agentsQuery(id));
    const capacity = useQuery(capacityQuery(id));
    const manageable: boolean = can("agent.manage");
    const rooms = new Map((capacity.data?.agents ?? []).map(entry => [entry.agentId, entry]));
    const demands: readonly Schema<"CapacityDemand">[] = capacity.data?.unsatisfied ?? [];

    const enrol: ReactElement = (
        <Button tone="primary" icon="add" onClick={() => setEnrolmentOpen(true)}>Enrol an agent</Button>
    );

    return (
        <Page
            title="Agents"
            summary="An agent is a background service on a managed machine. It carries out deployments and reports what
                is running."
            actions={manageable && (agents.data?.length ?? 0) > 0 && enrol}
        >
            {agents.error !== null && <Failure error={agents.error} subject="agents" retry={agents.refetch} />}
            {agents.isPending && <Pending />}
            {agents.data?.length === 0 && (
                <Empty title="No agents yet" action={manageable && enrol}>
                    Runtime needs an agent on a machine before it can run anything.
                    {!manageable && " Ask a workspace administrator to enrol one."}
                </Empty>
            )}
            {agents.data !== undefined && agents.data.length > 0 && (
                <Ledger
                    label="Agents"
                    columns={["Agent", "State", "Memory reserved", "CPU reserved", "Platform", "Reported"]}
                >
                    {agents.data.map(agent => {
                        const {tone, label} = assessAgent(agent);
                        const room = rooms.get(agent.id);
                        const total = room?.total ?? agent.capacity;

                        return (
                            <tr key={agent.id}>
                                <Cell><span className="font-medium"><AgentLink agentId={agent.id} name={agent.name} /></span></Cell>
                                <Cell label="State">
                                    <Status tone={tone}>{label}</Status>
                                    {agent.cordoned && label !== "Cordoned" && (
                                        <span className="ml-2 text-note text-ink-mute">Cordoned</span>
                                    )}
                                </Cell>
                                <Cell label="Memory">
                                    <CapacityBar
                                        label="Memory"
                                        total={total.memoryBytes}
                                        reserved={room?.reserved.memoryBytes}
                                        format={formatMemory}
                                    />
                                </Cell>
                                <Cell label="CPU">
                                    <CapacityBar
                                        label="CPU"
                                        total={total.cpuMillis}
                                        reserved={room?.reserved.cpuMillis}
                                        format={formatCores}
                                    />
                                </Cell>
                                <Cell label="Platform">{agent.platform ?? <span className="text-ink-mute">Unknown</span>}</Cell>
                                <Cell label="Reported">
                                    {agent.reportedAt === undefined
                                        ? <span className="text-ink-mute">Never</span>
                                        : <Moment at={agent.reportedAt} />}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            {capacity.error !== null && agents.error === null && (
                <Failure error={capacity.error} subject="capacity" retry={capacity.refetch} />
            )}
            {demands.length > 0 && <Demands demands={demands} agents={agents.data ?? []} />}
            {manageable && <Enrolments />}
            {enrolling && <EnrolmentDialog onClose={() => setEnrolmentOpen(false)} />}
        </Page>
    );
}

interface DemandProps {
    readonly demands: readonly Schema<"CapacityDemand">[];
    readonly agents: readonly Schema<"Agent">[];
}

function describeNeeds({provider, resources, labels}: Schema<"CapacityDemand">): string {
    const pairs: readonly string[] = Object.entries(labels).map(([key, value]) => `${key}=${value}`);

    return [`the ${provider} provider`, describeResources(resources), ...pairs].filter(part => part !== "").join(", ");
}

function Demands({demands, agents}: DemandProps): ReactElement {
    const {findEnvironment} = useWorkspace();
    const names = new Map(agents.map(agent => [agent.id, agent.name]));

    return (
        <Section title="Waiting for a machine" note="No agent meets these requirements.">
            <ul className="border-t border-edge">
                {demands.map(demand => {
                    const {applicationId, environmentId, instances, reasons} = demand;

                    return (
                        <li key={`${applicationId}/${environmentId}`} className="flex gap-3 border-b border-rule py-3">
                            <span className="mt-[5px]"><Glyph tone="warning" /></span>
                            <div className="min-w-0">
                                <p>
                                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                                    <span className="text-ink-mute"> in {findEnvironment(environmentId)?.name}, </span>
                                    {instances === 1 ? "1 instance" : `${instances} instances`}
                                </p>
                                <p className="mt-0.5 text-ink-soft">Each needs {describeNeeds(demand)}.</p>
                                {reasons.length > 0 && (
                                    <ul className="mt-1.5 grid gap-0.5">
                                        {reasons.map(({agentId, code, message}) => (
                                            <li key={`${agentId}/${code}`}>
                                                <span className="font-medium">{names.get(agentId) ?? "Agent"}</span>
                                                <span className="text-ink-soft">: {message}</span>
                                            </li>
                                        ))}
                                    </ul>
                                )}
                            </div>
                        </li>
                    );
                })}
            </ul>
        </Section>
    );
}

function Enrolments(): ReactElement | null {
    const {id} = useWorkspace();
    const {data} = useQuery(enrolmentsQuery(id));
    const client = useQueryClient();
    const announce = useToast();

    const removal = useMutation({
        mutationFn: (enrolmentId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/enrolments/{enrolmentId}",
            {params: {path: {workspaceId: id, enrolmentId}}},
        )),
        onSuccess: () => announce("Enrolment token withdrawn"),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "enrolment"]}),
    });

    if (data === undefined || data.length === 0) {
        return null;
    }

    return (
        <Section title="Unused enrolment tokens">
            <Ledger label="Unused enrolment tokens" columns={["For", "Created", "Expires", ""]}>
                {data.map(enrolment => (
                    <tr key={enrolment.id}>
                        <Cell>{enrolment.name ?? "Any machine"}</Cell>
                        <Cell label="Created"><Moment at={enrolment.createdAt} /></Cell>
                        <Cell label="Expires"><Moment at={enrolment.expiresAt} /></Cell>
                        <Cell>
                            <Button
                                small
                                tone="quiet"
                                disabled={removal.isPending}
                                onClick={() => removal.mutate(enrolment.id)}
                            >
                                Withdraw
                            </Button>
                        </Cell>
                    </tr>
                ))}
            </Ledger>
        </Section>
    );
}
