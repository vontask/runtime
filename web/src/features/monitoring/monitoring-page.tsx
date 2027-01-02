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
import {Select} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useSettled} from "@/ui/settled";
import {Status, type StatusTone} from "@/ui/status";
import {SearchField, Toolbar} from "@/ui/toolbar";

const HEALTH: Readonly<Record<Schema<"MonitoringHealth">, readonly [string, StatusTone]>> = {
    running: ["Running", "settled"],
    stopped: ["Stopped", "idle"],
    managed: ["Files maintained", "settled"],
    failed: ["Failed", "failed"],
    transitional: ["Changing", "moving"],
    pending: ["Waiting", "waiting"],
    unreachable: ["Unreachable", "failed"],
    unknown: ["Unknown", "unknown"],
};

const CONCERNS: Readonly<Record<Schema<"MonitoringConcernCode">, string>> = {
    failed: "Failed",
    unreachable: "Unreachable",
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
    readonly format: (value: number) => string;
}

/** A sum over the instances with a current measurement. What it leaves out is said, so it never looks complete. */
function Measure({label, measure: {value, known, unknown}, format}: MeasureProps): ReactElement {
    return (
        <div className="border-t border-rule py-2">
            <dt className="text-ink-mute">{label}</dt>
            <dd>
                {value === undefined
                    ? <span className="text-ink-mute">Not measured</span>
                    : <span className="text-lead font-semibold tabular-nums">{format(value)}</span>}
                <span className="block text-note text-ink-mute">
                    {unknown === 0
                        ? `All ${countNoun(known, "instance")}`
                        : `${known} of ${countNoun(known + unknown, "instance")}`}
                </span>
            </dd>
        </div>
    );
}

function useMonitoring(scopeId: string | undefined) {
    const {id} = useWorkspace();
    const [applicationId, setApplicationId] = useState("");
    const [environmentId, setEnvironmentId] = useState("");
    const [provider, setProvider] = useState("");
    const [label, setLabel] = useState("");
    const chosenProvider: string = useSettled(provider.trim());
    const chosenLabel: string = useSettled(label.trim());

    const query = useInfiniteQuery(monitoringOverviewQuery(id, {
        ...(scopeId === undefined ? {} : {scopeId}),
        ...(applicationId === "" ? {} : {applicationId}),
        ...(environmentId === "" ? {} : {environmentId}),
        ...(chosenProvider === "" ? {} : {provider: chosenProvider}),
        ...(chosenLabel === "" ? {} : {label: chosenLabel}),
    }));

    const filters = {
        applicationId, environmentId, provider, label,
        setApplicationId, setEnvironmentId, setProvider, setLabel,
        active: [applicationId, environmentId, provider, label].some(value => value !== ""),
        clear: () => {
            setApplicationId("");
            setEnvironmentId("");
            setProvider("");
            setLabel("");
        },
    };

    return {query, filters};
}

function FilterBar({filters}: {readonly filters: ReturnType<typeof useMonitoring>["filters"]}): ReactElement {
    const {tree, environments} = useWorkspace();
    const applications = listApplications(tree.root);

    return (
        <Toolbar label="Filters">
            <Select
                aria-label="Application"
                className="w-48!"
                value={filters.applicationId}
                onChange={event => filters.setApplicationId(event.target.value)}
            >
                <option value="">All applications</option>
                {applications.map(({scope}) => <option key={scope.id} value={scope.id}>{scope.name}</option>)}
            </Select>
            <Select
                aria-label="Environment"
                className="w-44!"
                value={filters.environmentId}
                onChange={event => filters.setEnvironmentId(event.target.value)}
            >
                <option value="">All environments</option>
                {environments.map(({id, name}) => <option key={id} value={id}>{name}</option>)}
            </Select>
            <SearchField
                label="Provider"
                placeholder="Provider, such as docker"
                className="w-52"
                value={filters.provider}
                onChange={filters.setProvider}
            />
            <SearchField
                label="Label, written as name=value"
                placeholder="Label, such as region=asia"
                className="w-56"
                value={filters.label}
                onChange={filters.setLabel}
            />
            {filters.active && <Button tone="quiet" onClick={filters.clear}>Clear filters</Button>}
        </Toolbar>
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
                ? <span className="text-ink-mute">Not measured</span>
                : <span className={usage.fresh ? "" : "text-ink-mute"}>{format(value)}</span>;
        },
    };
}

/** Which instances the sums leave out. */
function describeCoverage({stale, neverMeasured}: Overview["counts"]): string {
    const parts: readonly string[] = [
        ...(stale === 0 ? [] : [`${stale} with a measurement that is out of date`]),
        ...(neverMeasured === 0 ? [] : [`${neverMeasured} without any`]),
    ];

    return parts.length === 0
        ? "Added up over every instance."
        : `Added up over current measurements only. Left out: ${parts.join(", and ")}.`;
}

function MonitoringContent({scopeId}: {readonly scopeId?: string}): ReactElement {
    const {slug, holds} = useWorkspace();
    // A reader without instance.read cannot see members; the page says so rather than showing empty zeros.
    const {query, filters} = useMonitoring(scopeId);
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
                <FilterBar filters={filters} />
                <Failure error={error} subject="monitoring" retry={refetch} />
            </>
        );
    }

    const overview: Overview | undefined = data?.pages[0];

    // The filters stay while another answer loads, so a field that somebody types in keeps its focus.
    if (data === undefined || overview === undefined) {
        return (
            <>
                <FilterBar filters={filters} />
                <Pending rows={5} label="Loading monitoring" />
            </>
        );
    }

    const members: readonly Member[] = data.pages.flatMap(page => page.members);
    const {counts, usage, attention} = overview;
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
            <FilterBar filters={filters} />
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
                <Section title="Use now" note={describeCoverage(counts)}>
                    <dl className="grid grid-cols-2 gap-x-6 md:grid-cols-5">
                        <Measure label="CPU" measure={usage.cpu} format={formatCores} />
                        <Measure label="Memory" measure={usage.memory} format={formatBytes} />
                        <Measure label="Disk" measure={usage.disk} format={formatBytes} />
                        <Measure label="Network received" measure={usage.received} format={formatRate} />
                        <Measure label="Network sent" measure={usage.sent} format={formatRate} />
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
                                <Status tone={item.severity === "critical" ? "failed" : "warning"}>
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
                            title={filters.active ? "No instance matches" : "No instances yet"}
                            action={filters.active && <Button onClick={filters.clear}>Clear filters</Button>}
                        >
                            {filters.active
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
