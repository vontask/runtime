import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {agentsQuery, releaseQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button, buttonClass} from "@/ui/button";
import {DataTable, type Column, type RowGroup} from "@/ui/data-table";
import {Icon, type IconName} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {Tooltip, TooltipProvider} from "@/ui/tooltip";

import {formatMemory} from "./capacity-bar";
import {assessInstance, rankTone} from "./condition";
import {
    explainPower,
    useInstanceActions,
    useInstanceRights,
    type InstanceRights,
    type PowerAction,
} from "./instance-actions";
import {BatchBar} from "./instance-batch";

type Instance = Schema<"Instance">;
type Usage = Schema<"Usage">;

export type InstanceColumn = "application" | "environment" | "agent";

interface TableProps {
    readonly query: {
        readonly data: readonly Instance[] | undefined;
        readonly error: Error | null;
        readonly refetch: () => unknown;
    };
    readonly hidden?: readonly InstanceColumn[];
    /** The latest measurement of each instance. Without it the list has no columns for usage. */
    readonly usage?: ReadonlyMap<string, Usage> | undefined;
    readonly group?: ((instance: Instance) => RowGroup) | undefined;
    /** Columns that only one page needs, before the revision. */
    readonly extra?: readonly Column<Instance>[];
    readonly empty: ReactNode;
}

/** Instances with their state, usage, and actions, for every page that lists them. */
export function InstanceTable({query, hidden = [], usage, group, extra = [], empty}: TableProps): ReactElement {
    const {id, findScope, findEnvironment, holds} = useWorkspace();
    const {data, error, refetch} = query;
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const names = useMemo(() => new Map((agents.data ?? []).map(agent => [agent.id, agent.name])), [agents.data]);
    const findRights = useInstanceRights();
    const {menu, run, dialogs} = useInstanceActions(true);

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="instances" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={8} />;
    }

    if (data.length === 0) {
        return typeof empty === "string" ? <p className="py-3 text-ink-mute">{empty}</p> : <>{empty}</>;
    }

    const choices: readonly Instance[] = data.filter(instance => findRights(instance).power);

    const places: readonly Column<Instance>[] = [
        {
            key: "application",
            label: "Application",
            render: ({applicationId}) => <ApplicationLink scopeId={applicationId} />,
            sort: ({applicationId}) => findScope(applicationId)?.scope.name,
            above: "md",
        },
        {
            key: "environment",
            label: "Environment",
            render: ({environmentId}) => findEnvironment(environmentId)?.name,
            sort: ({environmentId}) => findEnvironment(environmentId)?.name,
            above: "lg",
        },
        {
            key: "agent",
            label: "Machine",
            render: ({agentId}) => agentId === undefined
                ? <span className="text-ink-mute">None yet</span>
                : <AgentLink agentId={agentId} name={names.get(agentId)} />,
            sort: ({agentId}) => names.get(agentId ?? ""),
            above: "lg",
        },
    ];

    const measures: readonly Column<Instance>[] = usage === undefined ? [] : [
        {
            key: "cpu",
            label: "CPU (cores)",
            render: instance => <Measure usage={usage.get(instance.id)} metric="cpuMillis" format={countCores} />,
            sort: instance => readMetric(usage.get(instance.id), "cpuMillis"),
            numeric: true,
            above: "md",
        },
        {
            key: "memory",
            label: "Memory",
            render: instance => <Measure usage={usage.get(instance.id)} metric="memoryBytes" format={formatMemory} />,
            sort: instance => readMetric(usage.get(instance.id), "memoryBytes"),
            numeric: true,
            above: "md",
        },
    ];

    const columns: readonly Column<Instance>[] = [
        {
            key: "name",
            label: "Instance",
            render: instance => <InstanceName instance={instance} />,
            sort: ({name}) => name,
        },
        {
            key: "state",
            label: "State",
            render: instance => <InstanceState instance={instance} usage={usage?.get(instance.id)} />,
            // The ones that need a person come first.
            sort: instance => -rankTone(assessInstance(instance).tone),
        },
        {
            key: "open",
            label: "Controls",
            plain: true,
            render: instance => (
                <InstanceControls
                    instance={instance}
                    rights={findRights(instance)}
                    onRun={action => run(instance, action)}
                />
            ),
        },
        ...measures,
        ...places.filter(({key}) => !hidden.some(name => name === key)),
        ...extra,
        {
            key: "release",
            label: "Revision",
            render: instance => <RunningRevision instance={instance} />,
            // With the environment beside it, the menu of a row would leave a common window.
            above: hidden.includes("environment") ? "xl" : "2xl",
        },
    ];

    // Marks on rows that a filter hides do not count, so a command never reaches an instance that is out of sight.
    return (
        <>
            {choices.length > 1 && (
                <BatchBar
                    chosen={choices.filter(instance => marked.has(instance.id))}
                    onClear={() => setMarkedIds(new Set())}
                />
            )}
            <DataTable
                label="Instances"
                rows={data}
                columns={columns}
                identify={({id: instanceId}) => instanceId}
                describe={({name}) => name}
                order="name"
                memory="instances"
                group={group}
                selectable={instance => choices.includes(instance)}
                menu={menu}
                {...(choices.length > 1 ? {selected: marked, onSelect: setMarkedIds} : {})}
            />
            {dialogs}
        </>
    );
}

/** The heading of the column names the unit. */
function countCores(millis: number): string {
    return (millis / 1000).toFixed(2);
}

type MetricName = "cpuMillis" | "memoryBytes";

/** An old measurement says nothing about the present, so it does not count. */
function readMetric(usage: Usage | undefined, metric: MetricName): number | undefined {
    return usage?.fresh === true ? usage[metric] : undefined;
}

interface MeasureProps {
    readonly usage: Usage | undefined;
    readonly metric: MetricName;
    readonly format: (value: number) => string;
}

function Measure({usage, metric, format}: MeasureProps): ReactElement {
    const value: number | undefined = readMetric(usage, metric);

    return value === undefined
        ? <span className="text-ink-mute">–<span className="sr-only">Not measured</span></span>
        : <span className="whitespace-nowrap tabular-nums">{format(value)}</span>;
}

interface RowProps {
    readonly instance: Instance;
}

interface StateProps extends RowProps {
    readonly usage: Usage | undefined;
}

/** The state, what explains it, and on phones the usage, which has columns of its own in wider windows. */
function InstanceState({instance, usage}: StateProps): ReactElement {
    const {slug} = useWorkspace();
    const {observed, operationId} = instance;
    const {tone, label} = assessInstance(instance);

    return (
        <span className="block min-w-0">
            <span className="flex items-center gap-2">
                <Status tone={tone}>{label}</Status>
                {operationId !== undefined && (
                    <Link
                        to="/$workspace/operations/$operationId"
                        params={{workspace: slug, operationId}}
                        search={previous => ({env: previous.env})}
                        className="inline-flex min-h-6 items-center text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                    >
                        Follow
                    </Link>
                )}
            </span>
            {observed.state === "unknown" && observed.reportedAt !== undefined
                ? <Explanation>Last seen <Moment at={observed.reportedAt} /></Explanation>
                : <Explanation>{explainState(instance)}</Explanation>}
            <UsageLine usage={usage} />
        </span>
    );
}

function UsageLine({usage}: {readonly usage: Usage | undefined}): ReactElement | null {
    const cores: number | undefined = readMetric(usage, "cpuMillis");
    const memory: number | undefined = readMetric(usage, "memoryBytes");

    const parts: readonly string[] = [
        ...(cores === undefined ? [] : [`CPU ${countCores(cores)} cores`]),
        ...(memory === undefined ? [] : [`memory ${formatMemory(memory)}`]),
    ];

    return parts.length === 0
        ? null
        : <span className="block text-note text-ink-soft tabular-nums md:hidden">{parts.join(", ")}</span>;
}

function Explanation({children}: {readonly children: ReactNode}): ReactElement | null {
    return children === undefined
        ? null
        : (
            <span
                title={typeof children === "string" ? children : undefined}
                className="block text-note text-ink-soft sm:max-w-44 sm:truncate"
            >
                {children}
            </span>
        );
}

/** What a hold, a failure, or edited files have to say beyond the name of the state. */
function explainState({holds = [], observed}: Instance): string | undefined {
    const [hold] = holds;
    const {message = "", drifted} = observed;

    if (hold !== undefined) {
        return holds.length === 1 ? hold.reason : `${hold.reason}, and ${holds.length - 1} more`;
    }

    if (message !== "") {
        return message;
    }

    if (drifted.length === 0) {
        return undefined;
    }

    const rest: number = drifted.length - 2;

    return rest > 0 ? `${drifted.slice(0, 2).join(", ")}, and ${rest} more` : drifted.join(", ");
}

interface RevisionProps {
    readonly releaseId: string | undefined;
}

/** Short, because the heading of the column says what the number is. */
function RevisionLink({releaseId}: RevisionProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {data} = useQuery({...releaseQuery(id, releaseId ?? ""), enabled: releaseId !== undefined});

    if (releaseId === undefined) {
        return <span className="text-ink-mute">none</span>;
    }

    return (
        <Link
            to="/$workspace/releases/$releaseId"
            params={{workspace: slug, releaseId}}
            search={previous => ({env: previous.env})}
            className="decoration-edge underline-offset-3 hover:underline"
        >
            {data === undefined ? releaseId.slice(0, 8) : `r${data.revision}`}
        </Link>
    );
}

function RunningRevision({instance: {desired, observed}}: RowProps): ReactElement {
    const {releaseId} = observed;

    if (desired.releaseId === releaseId) {
        return <RevisionLink releaseId={releaseId} />;
    }

    return (
        <span className="whitespace-nowrap">
            {releaseId === undefined ? <span className="text-ink-mute">None yet</span> : <RevisionLink releaseId={releaseId} />}
            <span className="block text-note text-ink-soft">Configured <RevisionLink releaseId={desired.releaseId} /></span>
        </span>
    );
}

interface ControlProps {
    readonly instance: Instance;
    readonly rights: InstanceRights;
    readonly onRun: (action: PowerAction) => void;
}

const POWER: Readonly<Record<PowerAction, string>> = {start: "Start", stop: "Stop", restart: "Restart"};

/** The console, the files, and the power controls of a row. */
function InstanceControls({instance, rights, onRun}: ControlProps): ReactElement {
    const {name, desired} = instance;
    const actions: readonly PowerAction[] = desired.running ? ["restart", "stop"] : ["start"];

    return (
        <span className="flex items-center gap-0.5">
            {rights.console && <ViewLink instance={instance} view="console" icon="console" label="Console" />}
            {rights.files && <ViewLink instance={instance} view="files" icon="folder" label="Files" />}
            {rights.power && actions.map(action => (
                <Button
                    key={action}
                    small
                    tone="quiet"
                    icon={action}
                    aria-label={`${POWER[action]} ${name}`}
                    reason={explainPower(instance)}
                    onClick={() => onRun(action)}
                />
            ))}
        </span>
    );
}

interface ViewProps {
    readonly instance: Instance;
    readonly view: string;
    readonly icon: IconName;
    readonly label: string;
}

function ViewLink({instance: {id, name}, view, icon, label}: ViewProps): ReactElement {
    const {slug} = useWorkspace();

    return (
        <TooltipProvider delayDuration={500}>
            <Tooltip content={label}>
                <Link
                    to="/$workspace/instances/$instanceId/$view"
                    params={{workspace: slug, instanceId: id, view}}
                    search={previous => ({env: previous.env})}
                    aria-label={`${label} of ${name}`}
                    className={`${buttonClass("quiet", true)} aspect-square px-0!`}
                >
                    <Icon name={icon} />
                </Link>
            </Tooltip>
        </TooltipProvider>
    );
}

/** The name alone, because a list repeats it on every line. Its groups are in the tooltip. */
function ApplicationLink({scopeId}: {readonly scopeId: string}): ReactElement {
    const {slug, findScope} = useWorkspace();
    const node = findScope(scopeId);

    if (node === undefined) {
        return <span className="text-ink-mute">Not visible to you</span>;
    }

    return (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId, view: "state"}}
            search={previous => ({env: previous.env})}
            title={node.scope.path}
            className="block decoration-edge underline-offset-3 hover:underline sm:max-w-32 sm:truncate"
        >
            {node.scope.name}
        </Link>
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
            {name ?? "Machine"}
        </Link>
    );
}

export function InstanceName({instance: {id, name}}: {readonly instance: Instance}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to="/$workspace/instances/$instanceId"
            params={{workspace: slug, instanceId: id}}
            search={previous => ({env: previous.env})}
            data-resource
            className="font-medium break-words decoration-edge underline-offset-3 hover:underline sm:whitespace-nowrap"
        >
            {name}
        </Link>
    );
}
