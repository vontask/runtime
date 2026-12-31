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
import {Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";

const HEALTH: Readonly<Record<Schema<"MonitoringHealth">, readonly [string, StatusTone]>> = {
    running: ["Running", "settled"],
    stopped: ["Stopped", "idle"],
    managed: ["Files maintained", "settled"],
    failed: ["Failed", "failed"],
    transitional: ["Transitional", "moving"],
    pending: ["Waiting", "waiting"],
    unreachable: ["Unreachable", "failed"],
    unknown: ["Unknown", "unknown"],
};

const CONCERNS: Readonly<Record<Schema<"MonitoringConcernCode">, string>> = {
    failed: "Failed",
    unreachable: "Unreachable",
    unknown: "State unknown",
    stale: "Stale measurement",
    unmeasured: "Not measured",
    pending: "Waiting for placement",
    transitioning: "Starting",
};

function formatRate(bytes: number): string {
    return `${formatBytes(bytes)}/s`;
}

function formatOptional(value: number | undefined, format: (number: number) => string): string {
    return value === undefined ? "Not measured" : format(value);
}

function Measure({
    label,
    measure,
    unit,
    format,
}: {
    readonly label: string;
    readonly measure: Schema<"MonitoringMeasure">;
    readonly unit: string;
    readonly format: (value: number) => string;
}): ReactElement {
    return (
        <div className="border-t border-rule py-2.5">
            <dt className="font-medium">{label}</dt>
            <dd className="mt-0.5">
                {measure.value === undefined
                    ? <span className="text-ink-mute">Not measured</span>
                    : (
                        <span className="tabular-nums">
                            {format(measure.value)}{unit === "" ? "" : ` ${unit}`} summed
                        </span>
                    )}
                <span className="block text-note text-ink-soft">
                    {countNoun(measure.known, "fresh known instance")}, {countNoun(measure.unknown, "instance")} not
                    included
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
    const [applied, setApplied] = useState({applicationId: "", environmentId: "", provider: "", label: ""});

    const query = useInfiniteQuery(monitoringOverviewQuery(id, {
        ...(scopeId === undefined ? {} : {scopeId}),
        ...(applied.applicationId === "" ? {} : {applicationId: applied.applicationId}),
        ...(applied.environmentId === "" ? {} : {environmentId: applied.environmentId}),
        ...(applied.provider === "" ? {} : {provider: applied.provider}),
        ...(applied.label === "" ? {} : {label: applied.label}),
    }));

    const filters = {
        applicationId, environmentId, provider, label,
        setApplicationId, setEnvironmentId, setProvider, setLabel,
        apply: () => setApplied({applicationId, environmentId, provider, label}),
    };

    return {query, filters};
}

function FilterBar({filters}: {readonly filters: ReturnType<typeof useMonitoring>["filters"]}): ReactElement {
    const {tree, environments} = useWorkspace();
    const applications = listApplications(tree.root);

    return (
        <form
            className="grid gap-3 border-t border-edge pt-4 sm:grid-cols-2 lg:grid-cols-5"
            onSubmit={event => {
                event.preventDefault();
                filters.apply();
            }}
        >
            <Field label="Application">
                {links => (
                    <Select
                        {...links}
                        value={filters.applicationId}
                        onChange={event => filters.setApplicationId(event.target.value)}
                    >
                        <option value="">Every application</option>
                        {applications.map(({scope}) => (
                            <option key={scope.id} value={scope.id}>{scope.name}</option>
                        ))}
                    </Select>
                )}
            </Field>
            <Field label="Environment">
                {links => (
                    <Select
                        {...links}
                        value={filters.environmentId}
                        onChange={event => filters.setEnvironmentId(event.target.value)}
                    >
                        <option value="">Every environment</option>
                        {environments.map(environment => (
                            <option key={environment.id} value={environment.id}>{environment.name}</option>
                        ))}
                    </Select>
                )}
            </Field>
            <Field label="Provider">
                {links => (
                    <Input
                        {...links}
                        value={filters.provider}
                        placeholder="Any provider"
                        onChange={event => filters.setProvider(event.target.value)}
                    />
                )}
            </Field>
            <Field label="Label" hint="Written as name=value.">
                {links => (
                    <Input
                        {...links}
                        value={filters.label}
                        placeholder="region=asia"
                        onChange={event => filters.setLabel(event.target.value)}
                    />
                )}
            </Field>
            <div className="flex items-end">
                <Button type="submit">Apply filters</Button>
            </div>
        </form>
    );
}

function MonitoringContent({scopeId}: {readonly scopeId?: string}): ReactElement {
    const {slug, holds} = useWorkspace();
    // A reader without instance.read cannot see members; the page says so rather than showing empty zeros.
    const {query, filters} = useMonitoring(scopeId);
    const {data, error, refetch, fetchNextPage, hasNextPage, isFetchingNextPage, isLoading} = query;

    if (!holds("instance.read")) {
        return (
            <Empty title="You cannot read instance monitoring">
                Monitoring needs the instance.read permission on the instances you want to see.
            </Empty>
        );
    }

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="monitoring" retry={refetch} />;
    }

    if (isLoading || data === undefined) {
        return <Pending rows={5} label="Loading monitoring" />;
    }

    const overview = data.pages[0];

    if (overview === undefined) {
        return <Pending rows={5} label="Loading monitoring" />;
    }

    const members = data.pages.flatMap(page => page.members);
    const {counts, usage, attention} = overview;
    const scopeName = overview.scope.name;

    return (
        <>
            <FilterBar filters={filters} />
            {overview.incomplete && (
                <div className="mt-4">
                    <Callout tone="warning">
                        Some instances that match {scopeName} are not visible to you. The counts, sums, and members
                        below cover only what you can read.
                    </Callout>
                </div>
            )}
            <Section title="Health" note={`Visible members of ${scopeName}. Each instance is counted once.`}>
                <dl className="grid grid-cols-2 gap-x-6 sm:grid-cols-3 lg:grid-cols-4">
                    <div className="border-t border-rule py-2">
                        <dt className="text-ink-soft">All instances</dt>
                        <dd className="text-lead font-semibold tabular-nums">{counts.total}</dd>
                    </div>
                    {(["running", "stopped", "managed", "failed", "transitional", "pending", "unreachable",
                        "unknown"] as const).map(key => (
                        <div key={key} className="border-t border-rule py-2">
                            <dt className="text-ink-soft">{HEALTH[key][0]}</dt>
                            <dd className="text-lead font-semibold tabular-nums">{counts[key]}</dd>
                        </div>
                    ))}
                </dl>
            </Section>
            <Section
                title="Use now"
                note="Sums include fresh, known measurements only. Stale and unknown values are excluded and counted
                    separately."
            >
                <div className="grid gap-x-8 sm:grid-cols-2 lg:grid-cols-3">
                    <dl className="grid content-start">
                        <Measure label="CPU" measure={usage.cpu} unit="cores" format={formatCores} />
                        <Measure label="Memory" measure={usage.memory} unit="" format={formatBytes} />
                        <Measure label="Disk" measure={usage.disk} unit="" format={formatBytes} />
                        <Measure label="Network received" measure={usage.received} unit="" format={formatRate} />
                        <Measure label="Network sent" measure={usage.sent} unit="" format={formatRate} />
                    </dl>
                    <dl className="grid content-start">
                        <div className="border-t border-rule py-2.5">
                            <dt className="font-medium">Fresh measurements</dt>
                            <dd className="tabular-nums">{counts.fresh}</dd>
                        </div>
                        <div className="border-t border-rule py-2.5">
                            <dt className="font-medium">Stale measurements</dt>
                            <dd className="tabular-nums">{counts.stale}</dd>
                        </div>
                        <div className="border-t border-rule py-2.5">
                            <dt className="font-medium">Never measured</dt>
                            <dd className="tabular-nums">{counts.neverMeasured}</dd>
                        </div>
                    </dl>
                </div>
            </Section>
            <Section
                title="What needs attention"
                note="Failures, unreachable and unknown instances come before stale use and waiting members."
            >
                {attention.length === 0
                    ? (
                        <p className="border-t border-edge py-3 text-ink-soft">
                            Nothing needs attention among the members you can see.
                        </p>
                    )
                    : (
                        <ul className="border-t border-edge">
                            {attention.map(item => (
                                <li
                                    key={item.instanceId}
                                    className="flex flex-wrap items-start gap-x-3 gap-y-1 border-b border-rule py-2.5"
                                >
                                    <Status tone={item.severity === "critical" ? "failed" : "warning"}>
                                        {CONCERNS[item.code]}
                                    </Status>
                                    <Link
                                        to="/$workspace/instances/$instanceId"
                                        params={{workspace: slug, instanceId: item.instanceId}}
                                        className="font-medium decoration-edge underline-offset-3 hover:underline"
                                    >
                                        {item.name}
                                    </Link>
                                    <span className="min-w-0 basis-full text-ink-soft sm:basis-auto">{item.message}</span>
                                </li>
                            ))}
                        </ul>
                    )}
            </Section>
            <Section
                title="Members"
                note={"Compared by current use, with what needs attention first. Every value keeps its time " +
                    "and freshness."}
            >
                {members.length === 0
                    ? (
                        <p className="border-t border-edge py-3 text-ink-soft">
                            No instances match this target and these filters.
                        </p>
                    )
                    : (
                        <Ledger
                            label="Monitoring members"
                            columns={[
                                "Instance", "Health", "Concern", "CPU", "Memory", "Disk", "Network", "Latest use",
                            ]}
                        >
                            {members.map(member => (
                                <tr key={member.instanceId}>
                                    <Cell>
                                        <Link
                                            to="/$workspace/instances/$instanceId"
                                            params={{workspace: slug, instanceId: member.instanceId}}
                                            className="font-medium decoration-edge underline-offset-3 hover:underline"
                                        >
                                            {member.name}
                                        </Link>
                                        {member.provider !== undefined && (
                                            <span className="block text-note text-ink-mute">{member.provider}</span>
                                        )}
                                    </Cell>
                                    <Cell label="Health">
                                        <Status tone={HEALTH[member.health][1]}>{HEALTH[member.health][0]}</Status>
                                    </Cell>
                                    <Cell label="Concern">
                                        {member.concern === undefined
                                            ? <span className="text-ink-mute">None</span>
                                            : (
                                                <span>
                                                    <span className="block font-medium">{CONCERNS[member.concern.code]}</span>
                                                    <span className="block text-note text-ink-mute">{member.concern.message}</span>
                                                </span>
                                            )}
                                    </Cell>
                                    <Cell label="CPU">{formatOptional(member.usage.cpuMillis, formatCores)}</Cell>
                                    <Cell label="Memory">{formatOptional(member.usage.memoryBytes, formatBytes)}</Cell>
                                    <Cell label="Disk">{formatOptional(member.usage.diskBytes, formatBytes)}</Cell>
                                    <Cell label="Network">
                                        {member.usage.receivedBytesPerSecond === undefined
                                            || member.usage.sentBytesPerSecond === undefined
                                            ? <span className="text-ink-mute">Not measured</span>
                                            : (
                                                <span className="text-note">
                                                    {formatRate(member.usage.receivedBytesPerSecond)} in,{" "}
                                                    {formatRate(member.usage.sentBytesPerSecond)} out
                                                </span>
                                            )}
                                    </Cell>
                                    <Cell label="Latest use">
                                        {member.usage.measuredAt === undefined
                                            ? <span className="text-ink-mute">Never measured</span>
                                            : (
                                                <span>
                                                    <Moment at={member.usage.measuredAt} />
                                                    <span className="block text-note text-ink-mute">
                                                        {member.usage.fresh ? "Fresh" : "Stale, not current"}
                                                    </span>
                                                </span>
                                            )}
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                    )}
                {hasNextPage && (
                    <Button
                        className="mt-4"
                        busy={isFetchingNextPage}
                        onClick={() => void fetchNextPage()}
                    >
                        Load more members
                    </Button>
                )}
            </Section>
        </>
    );
}

export function MonitoringPage(): ReactElement {
    return (
        <Page
            title="Monitoring"
            summary="Health and resource use of the whole workspace, with the members that need attention first."
        >
            <MonitoringContent />
        </Page>
    );
}

export function MonitoringPanel({scopeId}: {readonly scopeId: string}): ReactElement {
    return <MonitoringContent scopeId={scopeId} />;
}
