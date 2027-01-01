import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useEffect, useMemo, useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, instanceMigrationsQuery, usageQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {describeCrash} from "@/features/configuration/workload-crash";
import type {LimitName} from "@/features/configuration/workload-drafts";
import {formatLimit} from "@/features/configuration/workload-limits";
import {writeSize} from "@/features/configuration/workload-values";
import {formatCores} from "@/features/fleet/capacity-bar";
import {HoldSection} from "@/features/fleet/holds";
import {REASONS} from "@/features/hooks/hook-text";
import {HooksDialog} from "@/features/hooks/hooks-dialog";
import {ResourceChart, type ChartPoint} from "@/features/monitoring/resource-chart";
import {ReleaseName} from "@/features/releases/release-name";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {CrashList} from "./crash-list";
import {IdentitySection} from "./identity-section";
import {MetricSection} from "./metric-section";
import {useTerms, type SessionTerms} from "./session-access";
import {followUsage} from "./usage-stream";
import type {StreamState} from "./console-stream";

type Instance = Schema<"Instance">;

export function OverviewView({instance}: {readonly instance: Instance}): ReactElement {
    const terms: SessionTerms = useTerms(instance);
    const {workload, pending, error, retry, readable} = terms;
    const volumes: readonly Schema<"Volume">[] = workload?.volumes ?? [];

    return (
        <>
            <Deviations instance={instance} />
            <HoldSection instance={instance} />
            <PendingSection instance={instance} />
            <UseSection instance={instance} terms={terms} />
            <MetricSection instance={instance} />
            <MigrationSection instance={instance} />
            <PortSection instance={instance} terms={terms} />
            <IdentitySection instance={instance} />
            <Section title="Volumes" note="Directories that no release changes and that outlive this instance.">
                {pending && error === null && <Pending rows={1} label="Loading volumes" />}
                {error !== null && <Failure error={error} subject="this instance's release" retry={retry} />}
                {!readable && (
                    <p className="py-2 text-ink-mute">
                        The release describes the volumes, and your roles do not allow you to read it.
                    </p>
                )}
                {volumes.length > 0 && (
                    <Ledger label="Volumes" columns={["Name", "In the application", "Size limit"]}>
                        {volumes.map(({name, mount, sizeBytes = 0}) => (
                            <tr key={name}>
                                <Cell><span className="font-medium break-all">{name}</span></Cell>
                                <Cell label="In the application">
                                    <code className="font-mono text-code break-all">{mount}</code>
                                </Cell>
                                <Cell label="Size limit">
                                    {sizeBytes > 0 ? writeSize(sizeBytes) : <span className="text-ink-mute">None</span>}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
                {workload !== undefined && volumes.length === 0 && (
                    <p className="py-2 text-ink-mute">
                        This instance has no volumes. Its files are deleted some time after its removal.
                    </p>
                )}
            </Section>
            <Section
                title="Crashes"
                note={workload !== undefined && `When it exits by itself, it is ${describePolicy(workload.crash)}.`}
            >
                <CrashList instance={instance} />
            </Section>
        </>
    );
}

/** Change hooks whose files are on the instance, while the application has not yet been told about them. */
function PendingSection({instance}: {readonly instance: Instance}): ReactElement | null {
    const {can} = useWorkspace();
    const [confirming, setRunOpen] = useState(false);
    const {applicationId, environmentId, observed: {pendingHooks = []}} = instance;

    if (pendingHooks.length === 0) {
        return null;
    }

    const controllable: boolean = can("instance.control", {
        scopeId: applicationId,
        environmentId,
        instanceId: instance.id,
    });

    return (
        <Section title="Pending hooks" note="Their files are in place, and the application has not been told yet.">
            <ul className="border-t border-edge">
                {pendingHooks.map(({name, reason}) => (
                    <li key={name} className="flex flex-wrap items-center gap-x-4 border-b border-rule py-2">
                        <span className="w-36"><Status tone={REASONS[reason].tone}>{REASONS[reason].label}</Status></span>
                        <span className="min-w-0 flex-1 font-mono text-code font-semibold break-all">{name}</span>
                    </li>
                ))}
            </ul>
            {controllable && (
                <div className="mt-3">
                    <Button small tone="primary" icon="run-hooks" onClick={() => setRunOpen(true)}>Run hooks</Button>
                </div>
            )}
            {confirming && <HooksDialog instance={instance} onClose={() => setRunOpen(false)} />}
        </Section>
    );
}

const ACTIONS: Readonly<Record<Schema<"LoopResponse">, string>> = {
    continue: "keep the instance running",
    escalate: "notify people",
    quarantine: "quarantine the instance",
    shutdown: "shut the instance down",
};

function Deviations({instance: {deviation, unenforced}}: {readonly instance: Instance}): ReactElement | null {
    const {slug} = useWorkspace();

    if (deviation === undefined && unenforced === undefined) {
        return null;
    }

    return (
        <div className="mt-4 grid gap-2">
            {deviation !== undefined && (
                <Callout tone="warning">
                    The agent finished{" "}
                    <Link
                        to="/$workspace/operations/$operationId"
                        params={{workspace: slug, operationId: deviation.operationId}}
                        search={previous => ({env: previous.env})}
                        className="underline underline-offset-3"
                    >
                        an operation
                    </Link>{" "}
                    without contact, after Runtime had {deviation.state === "failed" ? "given it up" : "cancelled it"}.
                    The instance therefore runs <ReleaseName releaseId={deviation.releaseId} />, which is not the
                    release it should run. Deploy the release that you want to settle this.
                </Callout>
            )}
            {unenforced !== undefined && (
                <Callout tone="warning">
                    A loop policy asks Runtime to {ACTIONS[unenforced.action]} after prolonged noncompliance. The{" "}
                    {unenforced.provider} provider of this machine cannot do that, because it does not
                    support {unenforced.missing.join(" and ")}.
                </Callout>
            )}
        </div>
    );
}

type Migration = Schema<"InstanceMigration">;
type MigrationKind = Schema<"InstanceMigrationKind">;

const MIGRATION_LABELS: Readonly<Record<Schema<"InstanceMigrationState">, readonly [string, StatusTone]>> = {
    reserving: ["Reserving the destination", "moving"],
    stopping: ["Stopping the source", "moving"],
    copying: ["Copying data", "moving"],
    settling: ["Finishing the copy", "moving"],
    switching: ["Switching machines", "moving"],
    starting: ["Starting the destination", "moving"],
    started: ["Started, waiting for acceptance", "waiting"],
    accepted: ["Complete", "settled"],
    failed: ["Failed", "failed"],
    cancelled: ["Cancelled", "idle"],
};

function MigrationSection({instance}: {readonly instance: Instance}): ReactElement {
    const {id, can, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(instanceMigrationsQuery(id, instance.id));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const [choosing, setChoosing] = useState<MigrationKind>();
    const place = {scopeId: instance.applicationId, environmentId: instance.environmentId};
    const allowed: boolean = can("instance.control", place) && can("file.write", place);
    const migrations: readonly Migration[] = data ?? [];
    const names = new Map((agents.data ?? []).map(agent => [agent.id, agent.name]));

    return (
        <Section
            title="Machine"
            note="A relocation moves the instance and its data to another agent. A clone copies the data without
                stopping this instance."
            actions={allowed && instance.agentId !== undefined && !instance.desired.removed
                ? (
                    <>
                        <Button small onClick={() => setChoosing("relocate")}>Relocate</Button>
                        <Button small onClick={() => setChoosing("clone")}>Clone</Button>
                    </>
                )
                : undefined}
        >
            {error !== null && data === undefined && (
                <Failure error={error} subject="this instance's relocations" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={1} />}
            {data !== undefined && migrations.length === 0 && (
                <p className="py-2 text-ink-mute">This instance has not been moved or cloned.</p>
            )}
            {migrations.length > 0 && (
                <Ledger
                    label="Relocations and clones"
                    columns={["Kind", "State", "Source agent", "Destination", "Updated", ""]}
                >
                    {migrations.map(item => {
                        const [label, tone] = MIGRATION_LABELS[item.state];

                        const movable: boolean = allowed
                            && ["reserving", "stopping", "copying", "settling"].includes(item.state);

                        const acceptable: boolean = allowed && item.kind === "relocate" && item.state === "started";

                        return (
                            <tr key={item.id}>
                                <Cell>{item.kind === "relocate" ? "Relocation" : "Clone"}</Cell>
                                <Cell label="State">
                                    <Status tone={tone}>{label}</Status>
                                    {item.code !== undefined && (
                                        <span className="block font-mono text-note text-ink-mute">{item.code}</span>
                                    )}
                                </Cell>
                                <Cell label="Source agent">
                                    {names.get(item.sourceAgentId)
                                        ?? <span className="font-mono text-code">{item.sourceAgentId}</span>}
                                </Cell>
                                <Cell label="Destination">
                                    {names.get(item.targetAgentId)
                                        ?? <span className="font-mono text-code">{item.targetAgentId}</span>}
                                </Cell>
                                <Cell label="Updated"><Moment at={item.updatedAt} /></Cell>
                                <Cell>
                                    <span className="flex justify-end gap-1">
                                        {acceptable && <MigrationAction item={item} action="accept" />}
                                        {movable && item.state !== "cancelled" && (
                                            <MigrationAction item={item} action="cancel" />
                                        )}
                                    </span>
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            {choosing !== undefined && (
                <MigrationDialog
                    instance={instance}
                    kind={choosing}
                    onClose={() => setChoosing(undefined)}
                />
            )}
        </Section>
    );
}

interface MigrationActionProps {
    readonly item: Migration;
    readonly action: "accept" | "cancel";
}

function MigrationAction({item, action}: MigrationActionProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(action === "accept"
            ? api.POST("/workspaces/{workspaceId}/instance-migrations/{migrationId}/accept", {
                params: {path: {workspaceId: id, migrationId: item.id}},
            })
            : api.POST("/workspaces/{workspaceId}/instance-migrations/{migrationId}/cancel", {
                params: {path: {workspaceId: id, migrationId: item.id}},
            })),
        onSuccess: () => announce(action === "accept" ? "Move accepted" : "Migration cancelled"),
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "retained"]}),
        ]),
    });

    return (
        <Button
            small
            busy={mutation.isPending}
            tone={action === "accept" ? "primary" : "quiet"}
            onClick={() => mutation.mutate()}
        >
            {action === "accept" ? "Accept move" : "Cancel"}
        </Button>
    );
}

interface MigrationDialogProps {
    readonly instance: Instance;
    readonly kind: MigrationKind;
    readonly onClose: () => void;
}

function MigrationDialog({instance, kind, onClose}: MigrationDialogProps): ReactElement {
    const {id, holds} = useWorkspace();
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const [agent, setAgent] = useState("");
    const [name, setName] = useState(`${instance.name}-clone`);
    const client = useQueryClient();
    const announce = useToast();
    const options = (agents.data ?? []).filter(item => kind === "clone" || item.id !== instance.agentId);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/instance-migrations", {
            params: {path: {workspaceId: id}},
            body: {
                kind,
                instanceId: instance.id,
                targetAgentId: agent,
                ...(kind === "clone" && name.trim() !== "" ? {name: name.trim()} : {}),
            },
        })),
        onSuccess: () => {
            announce(kind === "relocate" ? "Relocation requested" : "Clone requested");
            onClose();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "target"]}),
        ]),
    });

    return (
        <Dialog
            open
            title={kind === "relocate" ? `Relocate ${instance.name}` : `Clone ${instance.name}`}
            onClose={onClose}
        >
            <Form
                action={kind === "relocate" ? "Relocate" : "Clone"}
                busy={mutation.isPending}
                blocked={agent === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Destination agent">
                    {links => (
                        <Select
                            {...links}
                            value={agent}
                            onChange={event => setAgent(event.target.value)}
                        >
                            <option value="">Choose a machine</option>
                            {options.map(item => (
                                <option key={item.id} value={item.id}>{item.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                {kind === "clone" && (
                    <Field label="Name of the clone" hint="The clone is a new replica beside this instance.">
                        {links => (
                            <Input {...links} value={name} onChange={event => setName(event.target.value)} />
                        )}
                    </Field>
                )}
                {kind === "relocate" && (
                    <Callout>
                        The source stops before its data is copied, and the instance starts on the destination once the
                        copy is verified. Files and volumes remain on the former machine until deleted.
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}

/** The policy as part of a sentence. */
function describePolicy(policy: Schema<"CrashPolicy"> | undefined): string {
    const text: string = describeCrash(policy);

    return `${text.charAt(0).toLowerCase()}${text.slice(1)}`;
}

interface MeterProps {
    readonly label: string;
    readonly used: number | undefined;
    readonly limit: number | undefined;
    /** Stands for the limit while it is not known or not set. */
    readonly absent: string;
    readonly format: (value: number) => string;
}

/** Measured use against what the machine enforces. */
function UseMeter({label, used, limit, absent, format}: MeterProps): ReactElement {
    const share: number = used === undefined || limit === undefined ? 0 : Math.min(100, (used / limit) * 100);

    return (
        <div className="grid content-start gap-1.5 border-t border-edge pt-3 pb-4">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="grid gap-2">
                <span className="flex flex-wrap items-baseline gap-x-2">
                    {used === undefined
                        ? <span className="text-lead font-semibold text-ink-mute">Not measured</span>
                        : <span className="text-lead font-semibold tabular-nums">{format(used)}</span>}
                    <span className="text-ink-soft">{limit === undefined ? absent : `of ${format(limit)}`}</span>
                </span>
                {used !== undefined && limit !== undefined && (
                    <span
                        role="meter"
                        aria-label={`${label} in use`}
                        aria-valuemin={0}
                        aria-valuemax={limit}
                        aria-valuenow={Math.min(used, limit)}
                        aria-valuetext={`${format(used)} of ${format(limit)}`}
                        className="block h-1.5 bg-rule"
                    >
                        <span
                            className={`block h-full ${share >= 90 ? "bg-warn-fill" : "bg-ink-soft"}`}
                            style={{width: `${share}%`}}
                        />
                    </span>
                )}
            </dd>
        </div>
    );
}

const OTHERS: readonly (readonly [LimitName, string])[] = [
    ["processes", "processes"],
    ["swapBytes", "swap"],
    ["ioWeight", "disk priority"],
];

interface SectionProps {
    readonly instance: Instance;
    readonly terms: SessionTerms;
}

const RANGES = [
    {value: "1", label: "Last hour"},
    {value: "6", label: "Last 6 hours"},
    {value: "24", label: "Last 24 hours"},
] as const;

const AGGREGATES: readonly {readonly value: Schema<"UsageAggregation">; readonly label: string}[] = [
    {value: "last", label: "Latest"},
    {value: "avg", label: "Average"},
    {value: "max", label: "Maximum"},
];

function series(
    points: readonly Schema<"Usage">[],
    pick: (usage: Schema<"Usage">) => number | undefined,
): ChartPoint[] {
    return points.flatMap(point => point.measuredAt === undefined
        ? []
        : [{at: point.measuredAt, value: pick(point)}]);
}

function liveLabel(state: StreamState): readonly [string, StatusTone] {
    switch (state.kind) {
        case "connecting":
            return ["Connecting live updates", "waiting"];
        case "live":
            return ["Live updates connected", "settled"];
        case "waiting":
            return ["Live updates interrupted, reconnecting", "unknown"];
        case "closed":
            return ["Live updates are unavailable", "idle"];
    }
}

function UseSection({instance, terms: {workload, pending, readable}}: SectionProps): ReactElement {
    const {id} = useWorkspace();
    const [hours, setHours] = useState<"1" | "6" | "24">("24");
    const [aggregate, setAggregate] = useState<Schema<"UsageAggregation">>("avg");
    const [live, setLive] = useState<Schema<"Usage">>();
    const [stream, setStream] = useState<StreamState>({kind: "connecting"});
    const bucket: Schema<"UsageBucket"> = hours === "1" ? "5m" : hours === "6" ? "15m" : "1h";
    const range = useMemo(() => ({windowHours: Number(hours), bucket, aggregate}), [hours, bucket, aggregate]);
    const {data, error, refetch} = useQuery(usageQuery(id, instance.id, range));

    useEffect(() => followUsage({
        workspaceId: id,
        instanceId: instance.id,
        onUsage: setLive,
        onState: setStream,
    }), [id, instance.id]);

    if (error !== null && data === undefined) {
        return (
            <Section title="Use and limits">
                <Failure error={error} subject="what this instance uses" retry={refetch} />
            </Section>
        );
    }

    if (data === undefined || pending) {
        return <Section title="Use and limits"><Pending rows={3} label="Loading use" /></Section>;
    }

    const current = live ?? data.current;
    const points = data.points ?? [];
    const {limits = {}, resources = {}} = workload ?? {};
    const others = OTHERS.filter(([name]) => (limits[name] ?? 0) > 0);
    const absent: string = workload === undefined ? "limit unknown" : "no limit";
    const interval = bucket === "5m" ? "five-minute" : bucket === "15m" ? "fifteen-minute" : "hourly";
    const combine = aggregate === "last" ? "latest sample" : aggregate === "avg" ? "average" : "maximum";

    return (
        <>
            <Section title="Use and limits">
                {current.measuredAt !== undefined && !current.fresh && (
                    <Callout tone="warning">
                        These values are out of date. They were measured <Moment at={current.measuredAt} />.
                    </Callout>
                )}
                <p className="mt-2 flex flex-wrap items-center gap-2 text-note text-ink-soft">
                    <Status tone={liveLabel(stream)[1]}>{liveLabel(stream)[0]}</Status>
                    {live !== undefined && live.measuredAt !== undefined && (
                        <span>Latest live measurement <Moment at={live.measuredAt} />.</span>
                    )}
                </p>
                <dl className="mt-3 grid gap-x-8 sm:grid-cols-3">
                    <UseMeter
                        label="CPU"
                        used={current.cpuMillis}
                        limit={limits.cpuMillis || resources.cpuMillis || undefined}
                        absent={absent}
                        format={formatCores}
                    />
                    <UseMeter
                        label="Memory"
                        used={current.memoryBytes}
                        limit={limits.memoryBytes || resources.memoryBytes || undefined}
                        absent={absent}
                        format={formatBytes}
                    />
                    <UseMeter
                        label="Disk"
                        used={current.diskBytes}
                        limit={limits.diskBytes || undefined}
                        absent={absent}
                        format={formatBytes}
                    />
                </dl>
                <div className="grid gap-0.5 text-note text-ink-mute">
                    {current.receivedBytesPerSecond !== undefined && current.sentBytesPerSecond !== undefined && (
                        <p>
                            Network: receiving {formatBytes(current.receivedBytesPerSecond)} and
                            sending {formatBytes(current.sentBytesPerSecond)} per second.
                        </p>
                    )}
                    {current.measuredAt !== undefined && current.cpuMillis === undefined && (
                        <p>The latest measurement did not include CPU use.</p>
                    )}
                    {others.length > 0 && (
                        <p>
                            Also enforced:{" "}
                            {others.map(([name, noun]) => `${formatLimit(name, limits[name])} ${noun}`).join(", ")}.
                        </p>
                    )}
                    {!readable && <p>The release sets the limits, and your roles do not allow you to read it.</p>}
                    {current.measuredAt === undefined && <p>The agent has not measured this instance yet.</p>}
                    {current.measuredAt !== undefined && current.fresh && (
                        <p>Measured <Moment at={current.measuredAt} />.</p>
                    )}
                </div>
            </Section>
            <Section
                title="Resource history"
                note={`Stored five-minute points from the last 24 hours, shown in ${interval} buckets by ${combine}.
                    Unknown values are gaps, not zero.`}
            >
                <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
                    <Choice label="History range" value={hours} options={RANGES} onChange={setHours} />
                    <Choice label="History summary" value={aggregate} options={AGGREGATES} onChange={setAggregate} />
                </div>
                <p className="mt-3 text-note text-ink-soft">
                    Showing {points.length} {points.length === 1 ? "bucket" : "buckets"} from{" "}
                    <Moment at={data.from} /> to <Moment at={data.to} />.
                </p>
                {points.length === 0
                    ? <p className="mt-3 text-ink-mute">No measurements were kept in this range.</p>
                    : (
                        <div className="mt-4 grid gap-x-8 gap-y-5 sm:grid-cols-2">
                            <ResourceChart
                                label="CPU"
                                points={series(points, point => point.cpuMillis)}
                                format={formatCores}
                            />
                            <ResourceChart
                                label="Memory"
                                points={series(points, point => point.memoryBytes)}
                                format={formatBytes}
                            />
                            <ResourceChart
                                label="Disk"
                                points={series(points, point => point.diskBytes)}
                                format={formatBytes}
                            />
                            <ResourceChart
                                label="Network received"
                                points={series(points, point => point.receivedBytesPerSecond)}
                                format={value => `${formatBytes(value)}/s`}
                            />
                        </div>
                    )}
            </Section>
        </>
    );
}

function PortSection({instance: {observed}, terms: {workload}}: SectionProps): ReactElement {
    const columns: readonly string[] = ["Name", "On the machine", "In the application"];

    const fixed: ReadonlySet<string> = new Set(
        (workload?.ports ?? []).filter(({host = 0}) => host > 0).map(({name}) => name),
    );

    return (
        <Section title="Ports">
            {observed.ports.length === 0
                ? <p className="py-2 text-ink-mute">The agent reports no open ports for this instance.</p>
                : (
                    <Ledger label="Ports" columns={workload === undefined ? columns : [...columns, "Chosen by"]}>
                        {observed.ports.map(({name, container, host, address, protocol = "tcp"}) => (
                            <tr key={name}>
                                <Cell><span className="font-medium">{name}</span></Cell>
                                <Cell label="On the machine">
                                    {host === undefined
                                        ? <span className="text-ink-mute">Not published</span>
                                        : (
                                            <code className="font-mono text-code font-semibold">
                                                {address === undefined ? host : `${address}:${host}`}
                                            </code>
                                        )}
                                </Cell>
                                <Cell label="In the application">
                                    <code className="font-mono text-code">{container}/{protocol}</code>
                                </Cell>
                                {workload !== undefined && (
                                    <Cell label="Chosen by">{fixed.has(name) ? "The configuration" : "The agent"}</Cell>
                                )}
                            </tr>
                        ))}
                    </Ledger>
                )}
        </Section>
    );
}
