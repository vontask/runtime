import {useQuery} from "@tanstack/react-query";
import {useEffect, useMemo, useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {usageQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import type {LimitName} from "@/features/configuration/workload-drafts";
import {formatLimit} from "@/features/configuration/workload-limits";
import {formatCores} from "@/features/fleet/capacity-bar";
import {ResourceChart, type ChartPoint} from "@/features/monitoring/resource-chart";
import {Choice, Select} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";

import type {StreamState} from "./console-stream";
import type {SessionTerms} from "./session-access";
import {followUsage} from "./usage-stream";

const OTHERS: readonly (readonly [LimitName, string])[] = [
    ["processes", "processes"],
    ["swapBytes", "swap"],
    ["ioWeight", "disk priority"],
];

const RANGES = [
    {value: "1", label: "Hour"},
    {value: "6", label: "6 hours"},
    {value: "24", label: "24 hours"},
] as const;

const AGGREGATES: readonly {readonly value: Schema<"UsageAggregation">; readonly label: string}[] = [
    {value: "last", label: "Latest"},
    {value: "avg", label: "Average"},
    {value: "max", label: "Maximum"},
];

const INTERVALS: Readonly<Record<Schema<"UsageBucket">, string>> = {
    "5m": "five minutes",
    "15m": "fifteen minutes",
    "1h": "one hour",
};

const SUMMARIES: Readonly<Record<Schema<"UsageAggregation">, string>> = {
    last: "latest measurement",
    avg: "average",
    max: "maximum",
};

function pickSeries(
    points: readonly Schema<"Usage">[],
    pick: (usage: Schema<"Usage">) => number | undefined,
): ChartPoint[] {
    return points.flatMap(point => point.measuredAt === undefined
        ? []
        : [{at: point.measuredAt, value: pick(point)}]);
}

function describeStream(state: StreamState): readonly [StatusTone, string] {
    switch (state.kind) {
        case "connecting":
            return ["waiting", "Connecting"];
        case "live":
            return ["settled", "Live"];
        case "waiting":
            return ["unknown", "Reconnecting"];
        case "closed":
            return ["idle", "Not live"];
    }
}

interface SectionProps {
    readonly instance: Schema<"Instance">;
    readonly terms: SessionTerms;
}

/** Each resource once: what is in use now, what the machine allows, and how it changed. */
export function UsageSection({instance, terms: {workload, pending, readable}}: SectionProps): ReactElement {
    const {id} = useWorkspace();
    const [hours, setPeriodHours] = useState<"1" | "6" | "24">("24");
    const [aggregate, setChartAggregate] = useState<Schema<"UsageAggregation">>("avg");
    const [live, setLiveUsage] = useState<Schema<"Usage">>();
    const [stream, setStreamState] = useState<StreamState>({kind: "connecting"});
    const bucket: Schema<"UsageBucket"> = hours === "1" ? "5m" : hours === "6" ? "15m" : "1h";
    const range = useMemo(() => ({windowHours: Number(hours), bucket, aggregate}), [hours, bucket, aggregate]);

    const {data, error, refetch} = useQuery({
        ...usageQuery(id, instance.id, range),
        // Another period keeps the charts on screen until its own have arrived.
        placeholderData: previous => previous,
    });

    useEffect(() => followUsage({
        workspaceId: id,
        instanceId: instance.id,
        onUsage: setLiveUsage,
        onState: setStreamState,
    }), [id, instance.id]);

    if (error !== null && data === undefined) {
        return (
            <Section title="Usage">
                <Failure error={error} subject="what this instance uses" retry={refetch} />
            </Section>
        );
    }

    if (data === undefined || pending) {
        return <Section title="Usage"><Pending rows={3} label="Loading usage" /></Section>;
    }

    const current = live ?? data.current;
    const points = data.points ?? [];
    const {limits = {}, resources = {}} = workload ?? {};
    const others = OTHERS.filter(([name]) => (limits[name] ?? 0) > 0);
    const absent: string = workload === undefined ? "limit unknown" : "no limit";
    const [tone, label] = describeStream(stream);

    return (
        <Section title="Usage">
            <div className="mb-3 flex flex-wrap items-center gap-x-4 gap-y-2">
                <Choice label="Period" value={hours} options={RANGES} onChange={setPeriodHours} />
                <div className="max-sm:hidden">
                    <Choice label="Summary" value={aggregate} options={AGGREGATES} onChange={setChartAggregate} />
                </div>
                <Select
                    aria-label="Summary"
                    className="w-32! sm:hidden"
                    value={aggregate}
                    onChange={event => setChartAggregate(event.target.value as Schema<"UsageAggregation">)}
                >
                    {AGGREGATES.map(({value, label: text}) => <option key={value} value={value}>{text}</option>)}
                </Select>
                <span className="text-note text-ink-soft sm:ml-auto"><Status tone={tone}>{label}</Status></span>
            </div>
            {current.measuredAt !== undefined && !current.fresh && (
                <div className="mb-3">
                    <Callout tone="warning">
                        These values are out of date. They were measured <Moment at={current.measuredAt} />.
                    </Callout>
                </div>
            )}
            <div className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
                <ResourceChart
                    label="CPU"
                    points={pickSeries(points, point => point.cpuMillis)}
                    format={formatCores}
                    current={{
                        value: current.cpuMillis,
                        limit: limits.cpuMillis || resources.cpuMillis || undefined,
                        absent,
                    }}
                />
                <ResourceChart
                    label="Memory"
                    points={pickSeries(points, point => point.memoryBytes)}
                    format={formatBytes}
                    current={{
                        value: current.memoryBytes,
                        limit: limits.memoryBytes || resources.memoryBytes || undefined,
                        absent,
                    }}
                />
                <ResourceChart
                    label="Disk"
                    points={pickSeries(points, point => point.diskBytes)}
                    format={formatBytes}
                    current={{value: current.diskBytes, limit: limits.diskBytes || undefined, absent}}
                />
                <ResourceChart
                    label="Network received"
                    points={pickSeries(points, point => point.receivedBytesPerSecond)}
                    format={value => `${formatBytes(value)}/s`}
                    current={{
                        value: current.receivedBytesPerSecond,
                        absent: current.sentBytesPerSecond === undefined
                            ? ""
                            : `sending ${formatBytes(current.sentBytesPerSecond)}/s`,
                    }}
                />
            </div>
            <p className="mt-3 max-w-3xl text-note text-ink-mute">
                {current.measuredAt === undefined
                    ? "The machine has not measured this instance yet."
                    : <>Measured <Moment at={current.measuredAt} />.</>}
                {points.length > 0
                    && ` Each point is the ${SUMMARIES[aggregate]} of ${INTERVALS[bucket]}. Gaps were not measured.`}
                {others.length > 0 && ` Also limited: ${others
                    .map(([name, noun]) => `${formatLimit(name, limits[name])} ${noun}`)
                    .join(", ")}.`}
                {!readable && " The release sets the limits, and your roles do not allow you to read it."}
            </p>
        </Section>
    );
}
