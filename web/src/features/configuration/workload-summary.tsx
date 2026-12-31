import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {CodeView} from "@/ui/code";

import {formatBytes} from "./layers";
import {describeCrash} from "./workload-crash";
import {LIMIT_NAMES, type LimitName} from "./workload-drafts";
import {findOrigin, type Contribution} from "./workload-layers";
import {formatLimit} from "./workload-limits";
import {writeSize} from "./workload-values";

interface FactProps {
    readonly label: string;
    /** The layer that decided it. */
    readonly origin?: string | undefined;
    readonly children: ReactNode;
}

function Fact({label, origin, children}: FactProps): ReactElement {
    return (
        <div className="grid gap-x-4 border-b border-rule py-2 sm:grid-cols-[9rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className={`min-w-0 break-words ${origin === undefined ? "" : "flex flex-wrap items-baseline"}`}>
                {children}
                {origin !== undefined && <OriginNote label={origin} />}
            </dd>
        </div>
    );
}

function OriginNote({label}: {readonly label: string}): ReactElement {
    return <span className="ml-2 text-note text-ink-mute">from {label}</span>;
}

const LIMIT_PHRASES: Readonly<Record<LimitName, string>> = {
    memoryBytes: "memory",
    cpuMillis: "of CPU",
    diskBytes: "disk",
    processes: "processes",
    swapBytes: "swap",
    ioWeight: "disk priority",
};

export function describeReadiness(readiness: Schema<"Readiness"> | undefined): string {
    const limit: string = readiness?.timeoutSeconds === undefined ? "" : `, within ${readiness.timeoutSeconds} s`;

    switch (readiness?.kind) {
        case "tcp":
            return `Port ${readiness.port ?? "?"} accepts connections${limit}`;
        case "http":
            return `Port ${readiness.port ?? "?"} answers ${readiness.path ?? "/"}${limit}`;
        default:
            return `The process is running${limit}`;
    }
}

export function describeResources({memoryBytes = 0, cpuMillis = 0}: Schema<"Resources">): string {
    const parts: readonly string[] = [
        ...(memoryBytes > 0 ? [`${formatBytes(memoryBytes)} memory`] : []),
        ...(cpuMillis > 0 ? [`${cpuMillis / 1000} CPU`] : []),
    ];

    return parts.length === 0 ? "Nothing reserved" : parts.join(", ");
}

interface VolumeProps {
    readonly volumes: readonly Schema<"Volume">[];
}

function VolumeList({volumes}: VolumeProps): ReactElement {
    return (
        <ul>
            {volumes.map(({name, mount, sizeBytes = 0}) => (
                <li key={name} className="flex flex-wrap items-baseline gap-x-3">
                    <span className="font-medium">{name}</span>
                    <code className="min-w-0 font-mono text-code break-all">{mount}</code>
                    <span className="text-ink-mute">{sizeBytes > 0 ? `Up to ${writeSize(sizeBytes)}` : "No size limit"}</span>
                </li>
            ))}
        </ul>
    );
}

interface SummaryProps {
    /** It passed the server's validation, so its documented fields have their documented types. */
    readonly workload: Schema<"WorkloadDocument">;
    /** The layers it was combined from, where they are known, to say where limits, volumes, and policies come from. */
    readonly contributions?: readonly Contribution[] | undefined;
}

export function WorkloadSummary({workload, contributions = []}: SummaryProps): ReactElement {
    const {image, command, mount, ports = [], environment = {}, resources, readiness, stopSeconds, live} = (
        workload as Schema<"Workload">
    );

    const {limits = {}, volumes = [], crash} = workload as Schema<"Workload">;
    const limited: readonly LimitName[] = LIMIT_NAMES.filter(name => (limits[name] ?? 0) > 0);

    function nameOrigin(...path: readonly string[]): string | undefined {
        return findOrigin(contributions, path)?.label;
    }

    const variables: readonly [string, string][] = Object.entries(environment);

    return (
        <>
            <dl className="border-t border-edge">
                {image !== undefined && <Fact label="Image"><code className="font-mono text-code">{image}</code></Fact>}
                {command !== undefined && command.length > 0 && (
                    <Fact label="Command"><code className="font-mono text-code">{command.join(" ")}</code></Fact>
                )}
                {mount !== undefined && (
                    <Fact label="Files appear at"><code className="font-mono text-code">{mount}</code></Fact>
                )}
                {ports.length > 0 && (
                    <Fact label="Ports">
                        {ports.map(port => (
                            <span key={port.name} className="mr-4 inline-block">
                                {port.name}{" "}
                                <code className="font-mono text-code">
                                    {port.container}/{port.protocol ?? "tcp"}
                                </code>
                                {port.host !== undefined && port.host > 0 && ` on host port ${port.host}`}
                            </span>
                        ))}
                    </Fact>
                )}
                <Fact label="Reserves">{describeResources(resources ?? {})}</Fact>
                <Fact label="Limited to">
                    {limited.map(name => (
                        <span key={name} className="block">
                            {formatLimit(name, limits[name])} {LIMIT_PHRASES[name]}
                            {contributions.length > 0 && <OriginNote label={nameOrigin("limits", name) ?? ""} />}
                        </span>
                    ))}
                    {limited.length === 0 && (
                        <span className="text-ink-mute">
                            {describeResources(resources ?? {}) === "Nothing reserved"
                                ? "No limits on memory, CPU, or disk"
                                : "What it reserves"}
                        </span>
                    )}
                </Fact>
                {volumes.length > 0 && (
                    <Fact label="Volumes" origin={nameOrigin("volumes")}><VolumeList volumes={volumes} /></Fact>
                )}
                <Fact label="After a crash" origin={nameOrigin("crash")}>{describeCrash(crash)}</Fact>
                <Fact label="Ready when">{describeReadiness(readiness)}</Fact>
                {stopSeconds !== undefined && <Fact label="Time to stop">{stopSeconds} s</Fact>}
                <Fact label="While deploying">
                    {live === true ? "Keeps running as files change" : "Stops, then starts with the new files"}
                </Fact>
                {variables.length > 0 && (
                    <Fact label="Environment">
                        {variables.map(([name, value]) => (
                            <code key={name} className="block font-mono text-code break-all">{name}={value}</code>
                        ))}
                    </Fact>
                )}
            </dl>
            <details className="mt-4">
                <summary className="w-fit text-ink-soft hover:text-ink">Show as JSON</summary>
                <div className="mt-2">
                    <CodeView
                        label="Resolved workload"
                        path="workload.json"
                        value={JSON.stringify(workload, null, 2)}
                    />
                </div>
            </details>
        </>
    );
}
