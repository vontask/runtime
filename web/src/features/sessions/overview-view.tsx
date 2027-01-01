import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {usageQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {describeCrash} from "@/features/configuration/workload-crash";
import type {LimitName} from "@/features/configuration/workload-drafts";
import {formatLimit} from "@/features/configuration/workload-limits";
import {writeSize} from "@/features/configuration/workload-values";
import {formatCores} from "@/features/fleet/capacity-bar";
import {REASONS} from "@/features/hooks/hook-text";
import {HooksDialog} from "@/features/hooks/hooks-dialog";
import {ReleaseName} from "@/features/releases/release-name";
import {Button} from "@/ui/button";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {CrashList} from "./crash-list";
import {MetricSection} from "./metric-section";
import {useTerms, type SessionTerms} from "./session-access";

type Instance = Schema<"Instance">;

export function OverviewView({instance}: {readonly instance: Instance}): ReactElement {
    const terms: SessionTerms = useTerms(instance);
    const {workload, pending, error, retry, readable} = terms;
    const volumes: readonly Schema<"Volume">[] = workload?.volumes ?? [];

    return (
        <>
            <Deviations instance={instance} />
            <PendingSection instance={instance} />
            <UseSection instance={instance} terms={terms} />
            <MetricSection instance={instance} />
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
