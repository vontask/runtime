import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {CodeView} from "@/ui/code";

import {formatBytes} from "./layers";

interface FactProps {
    readonly label: string;
    readonly children: ReactNode;
}

function Fact({label, children}: FactProps): ReactElement {
    return (
        <div className="grid gap-x-4 border-b border-rule py-2 sm:grid-cols-[9rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words">{children}</dd>
        </div>
    );
}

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

/** The resolved workload passed the server's validation, so its documented fields have their documented types. */
export function WorkloadSummary({workload}: {readonly workload: Schema<"WorkloadDocument">}): ReactElement {
    const {image, command, mount, ports = [], environment = {}, resources, readiness, stopSeconds, live} = (
        workload as Schema<"Workload">
    );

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
