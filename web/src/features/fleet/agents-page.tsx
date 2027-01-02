import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, settle, type Schema} from "@/api/client";
import {agentsQuery, capacityQuery, enrolmentsQuery, instancesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {describeResources} from "@/features/configuration/workload-summary";
import {Button, buttonClass} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {DetailPane, ListDetail, useWideWindow} from "@/ui/detail-pane";
import {Dialog, Form} from "@/ui/dialog";
import {Choice} from "@/ui/field";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Glyph, Status} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField, SelectionBar, Toolbar} from "@/ui/toolbar";

import {AgentFacts} from "./agent-page";
import {CapacityBar, formatCores, formatMemory} from "./capacity-bar";
import {assessAgent, needsAttention} from "./condition";
import {EnrolmentDialog} from "./enrolment-dialog";
import {useMachineActions} from "./machine-actions";
import {ScopeLink} from "./scope-link";

type Agent = Schema<"Agent">;
type Room = Schema<"Capacity">["agents"][number];
type StatusFilter = "all" | "attention" | "paused";

const FILTERS = [
    {value: "all", label: "All"},
    {value: "attention", label: "Needs attention"},
    {value: "paused", label: "No new instances"},
] as const;

function matches(agent: Agent, filter: StatusFilter): boolean {
    switch (filter) {
        case "all":
            return true;
        case "attention":
            return needsAttention(assessAgent(agent).tone);
        case "paused":
            return agent.cordoned;
    }
}

function describeColumns(
    slug: string,
    rooms: ReadonlyMap<string, Room>,
    onOpen: ((agent: Agent) => void) | undefined,
): readonly Column<Agent>[] {
    return [
        {
            key: "name",
            label: "Machine",
            sort: agent => agent.name,
            render: agent => (
                <Link
                    to="/$workspace/agents/$agentId"
                    params={{workspace: slug, agentId: agent.id}}
                    search={previous => ({env: previous.env})}
                    data-resource
                    onClick={event => {
                        // A narrow window, or a modified click, goes to the machine's own page.
                        if (onOpen !== undefined && !event.metaKey && !event.ctrlKey && !event.shiftKey) {
                            event.preventDefault();

                            onOpen(agent);
                        }
                    }}
                    className="font-medium whitespace-nowrap decoration-edge underline-offset-3 hover:underline"
                >
                    {agent.name}
                </Link>
            ),
        },
        {
            key: "status",
            label: "Status",
            sort: agent => assessAgent(agent).label,
            render: agent => {
                const {tone, label} = assessAgent(agent);

                return (
                    <>
                        <Status tone={tone}>{label}</Status>
                        {agent.cordoned && label !== "No new instances" && (
                            <span className="ml-2 text-note text-ink-mute">No new instances</span>
                        )}
                    </>
                );
            },
        },
        {
            key: "memory",
            label: "Memory reserved",
            sort: agent => rooms.get(agent.id)?.reserved.memoryBytes,
            render: agent => (
                <CapacityBar
                    label="Memory"
                    total={(rooms.get(agent.id)?.total ?? agent.capacity).memoryBytes}
                    reserved={rooms.get(agent.id)?.reserved.memoryBytes}
                    format={formatMemory}
                />
            ),
        },
        {
            key: "cpu",
            label: "CPU reserved",
            above: "lg",
            sort: agent => rooms.get(agent.id)?.reserved.cpuMillis,
            render: agent => (
                <CapacityBar
                    label="CPU"
                    total={(rooms.get(agent.id)?.total ?? agent.capacity).cpuMillis}
                    reserved={rooms.get(agent.id)?.reserved.cpuMillis}
                    format={formatCores}
                />
            ),
        },
        {
            key: "platform",
            label: "Platform",
            above: "xl",
            sort: agent => agent.platform,
            render: agent => agent.platform ?? <span className="text-ink-mute">Unknown</span>,
        },
        {
            key: "reported",
            label: "Reported",
            sort: agent => agent.reportedAt,
            render: agent => agent.reportedAt === undefined
                ? <span className="text-ink-mute">Never</span>
                : <Moment at={agent.reportedAt} />,
        },
    ];
}

export function AgentsPage(): ReactElement {
    const {id, slug, can} = useWorkspace();
    const [adding, setAdding] = useState(false);
    const [search, setSearch] = useState("");
    const [filter, setFilter] = useState<StatusFilter>("all");
    const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
    const [opened, setOpenedId] = useState<string>();
    const wide: boolean = useWideWindow();
    const agents = useQuery(agentsQuery(id));
    const capacity = useQuery(capacityQuery(id));
    const {items, dialogs, pause, pausing} = useMachineActions();
    const manageable: boolean = can("agent.manage");
    const rooms = new Map((capacity.data?.agents ?? []).map(entry => [entry.agentId, entry]));
    const demands: readonly Schema<"CapacityDemand">[] = capacity.data?.unsatisfied ?? [];
    const all: readonly Agent[] = agents.data ?? [];
    const needle: string = search.trim().toLowerCase();

    const shown: readonly Agent[] = all.filter(agent => matches(agent, filter) && [
        agent.name,
        agent.platform ?? "",
        ...Object.entries(agent.labels).map(([key, value]) => `${key}=${value}`),
    ].some(text => text.toLowerCase().includes(needle)));

    const chosen: readonly Agent[] = shown.filter(agent => selected.has(agent.id));

    const focused: Agent | undefined = all.find(agent => agent.id === opened);

    const add: ReactElement = (
        <Button tone="primary" icon="add" onClick={() => setAdding(true)}>Add a machine</Button>
    );

    return (
        <Page fill title="Machines" actions={manageable && all.length > 0 && add}>
            <ListDetail
                name="machines"
                label="Machine details"
                detail={focused === undefined ? undefined : (
                    <MachineDetail
                        agent={focused}
                        menu={manageable ? items(focused) : undefined}
                        onClose={() => setOpenedId(undefined)}
                    />
                )}
                onClose={() => setOpenedId(undefined)}
            >
                {agents.error !== null && <Failure error={agents.error} subject="machines" retry={agents.refetch} />}
                {agents.isPending && <Pending />}
                {agents.data?.length === 0 && (
                    <Empty title="No machines yet" action={manageable && add}>
                        Runtime needs a Linux machine with Docker before it can run anything.
                        {!manageable && " Ask a workspace administrator to add one."}
                    </Empty>
                )}
                {all.length > 0 && (
                    <>
                        <Toolbar label="Find machines">
                            <SearchField
                                label="Search machines"
                                placeholder="Name, platform, or label"
                                value={search}
                                onChange={setSearch}
                            />
                            <Choice label="Status" value={filter} options={FILTERS} onChange={setFilter} />
                        </Toolbar>
                        {manageable && (
                            <SelectionBar count={chosen.length} noun="machine" onClear={() => setSelected(new Set())}>
                                <Button small busy={pausing} onClick={() => pause(chosen, true)}>
                                    Pause new instances
                                </Button>
                                <Button small busy={pausing} onClick={() => pause(chosen, false)}>
                                    Resume new instances
                                </Button>
                            </SelectionBar>
                        )}
                        {shown.length === 0
                            ? (
                                <Empty
                                    title="No machines match"
                                    action={(
                                        <Button
                                            onClick={() => {
                                                setSearch("");
                                                setFilter("all");
                                            }}
                                        >
                                            Clear filters
                                        </Button>
                                    )}
                                />
                            )
                            : (
                                <DataTable
                                    label="Machines"
                                    rows={shown}
                                    columns={describeColumns(
                                        slug,
                                        rooms,
                                        wide ? agent => setOpenedId(agent.id) : undefined,
                                    )}
                                    identify={agent => agent.id}
                                    describe={agent => agent.name}
                                    order="name"
                                    {...(manageable ? {selected, onSelect: setSelected, menu: items} : {})}
                                />
                            )}
                    </>
                )}
                {capacity.error !== null && agents.error === null && (
                    <Failure error={capacity.error} subject="capacity" retry={capacity.refetch} />
                )}
                {demands.length > 0 && <Demands demands={demands} agents={all} />}
                {manageable && <Enrolments />}
            </ListDetail>
            {dialogs}
            {adding && <EnrolmentDialog onClose={() => setAdding(false)} />}
        </Page>
    );
}

interface MachineProps {
    readonly agent: Agent;
    readonly menu: ReactNode;
    readonly onClose: () => void;
}

function MachineDetail({agent, menu, onClose}: MachineProps): ReactElement {
    const {id, slug} = useWorkspace();
    const instances = useQuery(instancesQuery(id, {agentId: agent.id}));
    const {tone, label} = assessAgent(agent);

    return (
        <DetailPane
            title={agent.name}
            summary={<Status tone={tone}>{label}</Status>}
            footer={(
                <>
                    {menu !== undefined && menu !== null && (
                        <Menu trigger={<Button icon="more" aria-label="Machine actions">Actions</Button>}>{menu}</Menu>
                    )}
                    <Link
                        to="/$workspace/agents/$agentId"
                        params={{workspace: slug, agentId: agent.id}}
                        search={previous => ({env: previous.env})}
                        className={buttonClass("primary")}
                    >
                        Open machine
                    </Link>
                </>
            )}
            onClose={onClose}
        >
            <AgentFacts agent={agent} />
            <Section title="Instances on this machine">
                {instances.error !== null
                    && <Failure error={instances.error} subject="instances" retry={instances.refetch} />}
                {instances.isPending && <Pending rows={3} />}
                {instances.data?.length === 0 && <p className="text-ink-mute">No instance is on this machine.</p>}
                <ul className="border-t border-edge">
                    {instances.data?.map(instance => (
                        <li key={instance.id} className="border-b border-rule py-2">
                            <Link
                                to="/$workspace/instances/$instanceId"
                                params={{workspace: slug, instanceId: instance.id}}
                                search={previous => ({env: previous.env})}
                                data-resource
                                className="font-medium break-words decoration-edge underline-offset-3 hover:underline"
                            >
                                {instance.name}
                            </Link>
                        </li>
                    ))}
                </ul>
            </Section>
        </DetailPane>
    );
}

interface DemandProps {
    readonly demands: readonly Schema<"CapacityDemand">[];
    readonly agents: readonly Agent[];
}

function describeNeeds({provider, resources, labels}: Schema<"CapacityDemand">): string {
    const pairs: readonly string[] = Object.entries(labels).map(([key, value]) => `${key}=${value}`);

    return [`to run with ${provider}`, describeResources(resources), ...pairs].filter(part => part !== "").join(", ");
}

function Demands({demands, agents}: DemandProps): ReactElement {
    const {findEnvironment} = useWorkspace();
    const names = new Map(agents.map(agent => [agent.id, agent.name]));

    return (
        <Section title="Waiting for a machine" note="No machine meets these requirements.">
            <ul className="border-t border-edge">
                {demands.map(demand => {
                    const {applicationId, environmentId, instances, reasons} = demand;

                    return (
                        <li key={`${applicationId}/${environmentId}`} className="flex gap-3 border-b border-rule py-2">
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
                                                <span className="font-medium">{names.get(agentId) ?? "Machine"}</span>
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

type Enrolment = Schema<"Enrolment">;

function Enrolments(): ReactElement | null {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(enrolmentsQuery(id));
    const client = useQueryClient();
    const announce = useToast();
    const [withdrawing, setWithdrawing] = useState<Enrolment>();

    const removal = useMutation({
        mutationFn: (enrolmentId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/enrolments/{enrolmentId}",
            {params: {path: {workspaceId: id, enrolmentId}}},
        )),
        onSuccess: async () => {
            setWithdrawing(undefined);
            announce("Setup token withdrawn");

            await client.invalidateQueries({queryKey: [id, "enrolment"]});
        },
    });

    if (error !== null) {
        return <Failure error={error} subject="unused setup tokens" retry={refetch} />;
    }

    if (data === undefined || data.length === 0) {
        return null;
    }

    return (
        <Section title="Unused setup tokens">
            <DataTable
                label="Unused setup tokens"
                rows={data}
                identify={enrolment => enrolment.id}
                describe={enrolment => enrolment.name ?? "any machine"}
                columns={[
                    {key: "name", label: "For", render: enrolment => enrolment.name ?? "Any machine"},
                    {key: "created", label: "Created", render: enrolment => <Moment at={enrolment.createdAt} />},
                    {key: "expires", label: "Expires", render: enrolment => <Moment at={enrolment.expiresAt} />},
                ]}
                menu={enrolment => (
                    <Item icon="remove" danger onSelect={() => setWithdrawing(enrolment)}>Withdraw</Item>
                )}
            />
            {withdrawing !== undefined && (
                <Dialog open title="Withdraw this setup token?" onClose={() => setWithdrawing(undefined)}>
                    <Form
                        action="Withdraw"
                        tone="danger"
                        busy={removal.isPending}
                        error={removal.error}
                        onSubmit={() => removal.mutate(withdrawing.id)}
                        onCancel={() => setWithdrawing(undefined)}
                    >
                        <p>A machine that has not joined yet can no longer use it.</p>
                    </Form>
                </Dialog>
            )}
        </Section>
    );
}
