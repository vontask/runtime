import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {listApplications} from "@/api/access";
import {type Schema} from "@/api/client";
import {monitoringOverviewQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {formatCores} from "@/features/fleet/capacity-bar";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useSettled} from "@/ui/settled";
import {Status, type StatusTone} from "@/ui/status";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {readSearch, type MonitoringSearch} from "./monitoring-search";

const HEALTH: Readonly<Record<Schema<"MonitoringHealth">, readonly [string, StatusTone]>> = {
    running: ["Running", "settled"],
    stopped: ["Stopped", "idle"],
    managed: ["Files maintained", "settled"],
    failed: ["Failed", "failed"],
    transitional: ["Changing", "moving"],
    pending: ["Waiting", "waiting"],
    unreachable: ["Not reporting", "unknown"],
    unknown: ["Unknown", "unknown"],
};

const CONCERNS: Readonly<Record<Schema<"MonitoringConcernCode">, string>> = {
    failed: "Failed",
    unreachable: "Not reporting",
    unknown: "State unknown",
    stale: "Measurement out of date",
    unmeasured: "Not measured",
    pending: "Waiting for a machine",
    transitioning: "Starting",
};

function formatRate(bytes: number): string {
    return `${formatBytes(bytes)}/s`;
}

interface MeasureProps {
    readonly label: string;
    readonly measure: Schema<"MonitoringMeasure">;
    readonly counted: boolean;
    readonly format: (value: number) => string;
}

/** A sum over the instances with a current measurement. Without a count, the section has already given it. */
function Measure({label, measure, counted, format}: MeasureProps): ReactElement {
    const {value} = measure;

    return (
        <div className="border-t border-rule py-2">
            <dt className="text-ink-mute">{label}</dt>
            <dd>
                {value === undefined
                    ? <Unmeasured />
                    : <span className="text-lead font-semibold tabular-nums">{format(value)}</span>}
                {counted && <span className="block text-note text-ink-mute">{describeCoverage(measure)}</span>}
            </dd>
        </div>
    );
}

function Unmeasured(): ReactElement {
    return <span className="text-ink-mute">–<span className="sr-only">Not measured</span></span>;
}

/** How many of the instances a sum contains, so it never looks complete when it is not. */
function describeCoverage({known, unknown}: Schema<"MonitoringMeasure">): string {
    return unknown === 0
        ? `All ${countNoun(known, "instance")}`
        : `${known} of ${countNoun(known + unknown, "instance")}`;
}

function useMonitoring(scopeId: string | undefined) {
    const {id, tree, environment, findScope} = useWorkspace();
    const [text, setSearchText] = useState("");
    const settled: string = useSettled(text.trim());
    const applications = listApplications(scopeId === undefined ? tree.root : findScope(scopeId));
    const wanted: MonitoringSearch = readSearch(settled, applications.map(({scope}) => scope));
    const [only, ...others] = wanted.applications;
    const applicationId: string | undefined = others.length === 0 ? only?.id : undefined;

    const query = useInfiniteQuery({
        ...monitoringOverviewQuery(id, {
            ...(scopeId === undefined ? {} : {scopeId}),
            ...(applicationId === undefined ? {} : {applicationId}),
            ...(environment === undefined ? {} : {environmentId: environment.id}),
            ...(wanted.provider === undefined ? {} : {provider: wanted.provider}),
            ...(wanted.label === undefined ? {} : {label: wanted.label}),
        }),
        enabled: !wanted.unclear,
    });

    return {query, filter: {text, setSearchText, wanted}};
}

type Filter = ReturnType<typeof useMonitoring>["filter"];

function FilterBar({filter: {text, setSearchText, wanted}}: {readonly filter: Filter}): ReactElement {
    return (
        <>
            <Toolbar label="Filters">
                <SearchField
                    label="Search by application, label, or provider"
                    placeholder="Application, region=asia, or docker"
                    className="w-80"
                    value={text}
                    onChange={setSearchText}
                />
            </Toolbar>
            {wanted.unclear && wanted.applications.length > 0 && (
                <div className="flex flex-wrap items-center gap-2 py-3">
                    <span className="text-ink-soft">Which application?</span>
                    {wanted.applications.slice(0, 12).map(({id, name}) => (
                        <Button key={id} small onClick={() => setSearchText(`${name}${wanted.rest}`)}>{name}</Button>
                    ))}
                </div>
            )}
            {wanted.unclear && wanted.applications.length === 0 && (
                <Empty
                    title="Nothing matches"
                    action={<Button onClick={() => setSearchText("")}>Clear filters</Button>}
                >
                    Search for an application, a provider, or a label such as region=asia.
                </Empty>
            )}
        </>
    );
}

type Overview = Schema<"MonitoringOverview">;
type Member = Overview["members"][number];

const INSTANCE_LINK = "font-medium decoration-edge underline-offset-3 hover:underline";

/** Trouble first. */
const HEALTH_ORDER = [
    "failed", "unreachable", "unknown", "pending", "transitional", "running", "managed", "stopped",
] as const satisfies readonly Schema<"MonitoringHealth">[];

function measureColumn(
    key: string,
    label: string,
    read: (usage: Member["usage"]) => number | undefined,
    format: (value: number) => string,
): Column<Member> {
    return {
        key,
        label,
        numeric: true,
        sort: ({usage}) => read(usage),
        render: ({usage}) => {
            const value: number | undefined = read(usage);

            return value === undefined
                ? <Unmeasured />
                : <span className={usage.fresh ? "" : "text-ink-mute"}>{format(value)}</span>;
        },
    };
}

/** What most of the values have in common, which is then said once. */
function mostCommon(texts: readonly string[]): string {
    const counts = new Map<string, number>();

    texts.forEach(text => counts.set(text, (counts.get(text) ?? 0) + 1));

    return [...counts].sort(([, left], [, right]) => right - left)[0]?.[0] ?? "";
}

function MonitoringContent({scopeId}: {readonly scopeId?: string}): ReactElement {
    const {slug, holds} = useWorkspace();
    // A reader without instance.read cannot see members; the page says so rather than showing empty zeros.
    const {query, filter} = useMonitoring(scopeId);
    const {data, error, refetch, fetchNextPage, hasNextPage, isFetchingNextPage} = query;

    if (!holds("instance.read")) {
        return (
            <Empty title="You cannot see instances here">
                Somebody who manages access here can give you a role that includes them.
            </Empty>
        );
    }

    if (error !== null && data === undefined) {
        return (
            <>
                <FilterBar filter={filter} />
                <Failure error={error} subject="monitoring" retry={refetch} />
            </>
        );
    }

    if (filter.wanted.unclear) {
        return <FilterBar filter={filter} />;
    }

    const overview: Overview | undefined = data?.pages[0];

    // The filters stay while another answer loads, so a field that somebody types in keeps its focus.
    if (data === undefined || overview === undefined) {
        return (
            <>
                <FilterBar filter={filter} />
                <Pending rows={5} label="Loading monitoring" />
            </>
        );
    }

    const members: readonly Member[] = data.pages.flatMap(page => page.members);
    const {counts, usage, attention} = overview;
    const measures = [usage.cpu, usage.memory, usage.disk, usage.received, usage.sent];
    const shared: string = mostCommon(measures.map(describeCoverage));
    const scopeName = overview.scope.name;

    const columns: readonly Column<Member>[] = [
        {
            key: "instance",
            label: "Instance",
            sort: ({name}) => name,
            render: ({instanceId, name}) => (
                <Link
                    to="/$workspace/instances/$instanceId"
                    params={{workspace: slug, instanceId}}
                    search={previous => ({env: previous.env})}
                    className={INSTANCE_LINK}
                >
                    {name}
                </Link>
            ),
        },
        {
            key: "health",
            label: "Health",
            sort: ({health, concern}) => (concern === undefined ? 10 : 0) + HEALTH_ORDER.indexOf(health),
            render: ({health}) => <Status tone={HEALTH[health][1]}>{HEALTH[health][0]}</Status>,
        },
        measureColumn("cpu", "CPU", ({cpuMillis}) => cpuMillis, formatCores),
        measureColumn("memory", "Memory", ({memoryBytes}) => memoryBytes, formatBytes),
        measureColumn("disk", "Disk", ({diskBytes}) => diskBytes, formatBytes),
        measureColumn("received", "Received", ({receivedBytesPerSecond}) => receivedBytesPerSecond, formatRate),
        measureColumn("sent", "Sent", ({sentBytesPerSecond}) => sentBytesPerSecond, formatRate),
        {
            key: "measured",
            label: "Measured",
            sort: ({usage: {measuredAt}}) => measuredAt,
            render: ({usage: {measuredAt, fresh}}) => measuredAt === undefined
                ? <span className="text-ink-mute">Never</span>
                : (
                    <span className={fresh ? "" : "text-warn"}>
                        <Moment at={measuredAt} />{!fresh && ", out of date"}
                    </span>
                ),
        },
    ];

    return (
        <>
            <FilterBar filter={filter} />
            {overview.incomplete && (
                <div className="mt-4">
                    <Callout tone="warning">
                        Some instances that match {scopeName} are not visible to you. Everything below covers only
                        those that you can see.
                    </Callout>
                </div>
            )}
            <div className="mt-5">
                <Section title="Health">
                    <p className="flex flex-wrap gap-x-5 gap-y-1.5 border-y border-rule py-2.5">
                        <span className="font-medium">{countNoun(counts.total, "instance")}</span>
                        {HEALTH_ORDER.filter(key => counts[key] > 0).map(key => (
                            <Status key={key} tone={HEALTH[key][1]}>
                                {counts[key]} {HEALTH[key][0].toLowerCase()}
                            </Status>
                        ))}
                    </p>
                </Section>
            </div>
            <div className="mt-7">
                <Section title="Use now" note={`Measured on ${shared.charAt(0).toLowerCase()}${shared.slice(1)}.`}>
                    <dl className="grid grid-cols-2 gap-x-6 md:grid-cols-5">
                        <Measure
                            label="CPU"
                            measure={usage.cpu}
                            counted={describeCoverage(usage.cpu) !== shared}
                            format={formatCores}
                        />
                        <Measure
                            label="Memory"
                            measure={usage.memory}
                            counted={describeCoverage(usage.memory) !== shared}
                            format={formatBytes}
                        />
                        <Measure
                            label="Disk"
                            measure={usage.disk}
                            counted={describeCoverage(usage.disk) !== shared}
                            format={formatBytes}
                        />
                        <Measure
                            label="Network received"
                            measure={usage.received}
                            counted={describeCoverage(usage.received) !== shared}
                            format={formatRate}
                        />
                        <Measure
                            label="Network sent"
                            measure={usage.sent}
                            counted={describeCoverage(usage.sent) !== shared}
                            format={formatRate}
                        />
                    </dl>
                </Section>
            </div>
            {attention.length > 0 && (
                <Section title="Needs attention">
                    <ul className="border-t border-rule">
                        {attention.map(item => (
                            <li
                                key={item.instanceId}
                                className="grid gap-x-4 gap-y-0.5 border-b border-rule py-2
                                    md:grid-cols-[13rem_14rem_minmax(0,1fr)]"
                            >
                                <Status tone={item.code === "unreachable" || item.code === "unknown"
                                    ? "unknown"
                                    : item.severity === "critical" ? "failed" : "warning"}>
                                    {CONCERNS[item.code]}
                                </Status>
                                <Link
                                    to="/$workspace/instances/$instanceId"
                                    params={{workspace: slug, instanceId: item.instanceId}}
                                    search={previous => ({env: previous.env})}
                                    className={INSTANCE_LINK}
                                >
                                    {item.name}
                                </Link>
                                <span className="min-w-0 text-ink-soft">{item.message}</span>
                            </li>
                        ))}
                    </ul>
                </Section>
            )}
            <Section title="Instances">
                {members.length === 0
                    ? (
                        <Empty
                            title={filter.text !== "" ? "No instance matches" : "No instances yet"}
                            action={filter.text !== "" && (
                                <Button onClick={() => filter.setSearchText("")}>Clear filters</Button>
                            )}
                        >
                            {filter.text !== ""
                                ? "Nothing here matches these filters."
                                : "Instances appear here once an application has been deployed."}
                        </Empty>
                    )
                    : (
                        <DataTable
                            label="Use of each instance"
                            rows={members}
                            identify={({instanceId}) => instanceId}
                            describe={({name}) => name}
                            order="health"
                            columns={columns}
                        />
                    )}
                {hasNextPage && (
                    <Button
                        className="mt-4"
                        busy={isFetchingNextPage}
                        onClick={() => void fetchNextPage()}
                    >
                        Load more
                    </Button>
                )}
            </Section>
        </>
    );
}

export function MonitoringPage(): ReactElement {
    return (
        <Page title="Monitoring">
            <MonitoringContent />
        </Page>
    );
}

export function MonitoringPanel({scopeId}: {readonly scopeId: string}): ReactElement {
    return <MonitoringContent scopeId={scopeId} />;
}
