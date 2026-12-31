import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {manifestQuery, usageQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {describeCrash} from "@/features/configuration/workload-crash";
import type {LimitName} from "@/features/configuration/workload-drafts";
import {formatLimit} from "@/features/configuration/workload-limits";
import {writeSize} from "@/features/configuration/workload-values";
import {formatCores} from "@/features/fleet/capacity-bar";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {CrashList} from "./crash-list";

type Instance = Schema<"Instance">;

interface Terms {
    /** What the running release asks for. Undefined while loading, without a release, or without access to it. */
    readonly workload: Schema<"Workload"> | undefined;
    readonly pending: boolean;
    readonly error: Error | null;
    readonly retry: () => unknown;
    readonly readable: boolean;
}

/** The release that runs decides the limits. One that is still being deployed enforces nothing yet. */
function useTerms({applicationId, environmentId, desired, observed}: Instance): Terms {
    const {id, can} = useWorkspace();
    const readable: boolean = can("release.read", {scopeId: applicationId, environmentId});
    const releaseId: string | undefined = observed.releaseId ?? desired.releaseId;
    const enabled: boolean = readable && releaseId !== undefined;
    const {data, error, refetch} = useQuery({...manifestQuery(id, releaseId ?? ""), enabled});

    return {workload: data?.workload, pending: enabled && data === undefined, error, retry: refetch, readable};
}

export function OverviewView({instance}: {readonly instance: Instance}): ReactElement {
    const terms: Terms = useTerms(instance);
    const {workload, pending, error, retry, readable} = terms;
    const volumes: readonly Schema<"Volume">[] = workload?.volumes ?? [];

    return (
        <>
            <UseSection instance={instance} terms={terms} />
            <PortSection instance={instance} terms={terms} />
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
    readonly terms: Terms;
}

function UseSection({instance, terms: {workload, pending, readable}}: SectionProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(usageQuery(id, instance.id));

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

    const {current} = data;
    const {limits = {}, resources = {}} = workload ?? {};
    const others = OTHERS.filter(([name]) => (limits[name] ?? 0) > 0);
    const absent: string = workload === undefined ? "limit unknown" : "no limit";

    return (
        <Section title="Use and limits">
            {current.measuredAt !== undefined && !current.fresh && (
                <Callout tone="warning">
                    These values are out of date. They were measured <Moment at={current.measuredAt} />.
                </Callout>
            )}
            <dl className="mt-2 grid gap-x-8 sm:grid-cols-3">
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
                        {observed.ports.map(({name, container, host, protocol = "tcp"}) => (
                            <tr key={name}>
                                <Cell><span className="font-medium">{name}</span></Cell>
                                <Cell label="On the machine">
                                    {host === undefined
                                        ? <span className="text-ink-mute">Not published</span>
                                        : <code className="font-mono text-code font-semibold">{host}</code>}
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
