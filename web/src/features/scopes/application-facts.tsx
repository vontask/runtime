import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {effectiveQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {describeResources} from "@/features/configuration/workload-summary";
import {TallyMark} from "@/features/fleet/fleet-table";
import {countNoun} from "@/features/groups/group-text";
import {ReleaseName} from "@/features/releases/release-name";
import {nameProvider} from "@/features/sessions/session-access";
import {Button} from "@/ui/button";

type Instance = Schema<"Instance">;

interface FactProps {
    readonly label: string;
    /** A second line that explains the first. */
    readonly note?: ReactNode;
    readonly action?: ReactNode;
    readonly children: ReactNode;
}

function Fact({label, note, action, children}: FactProps): ReactElement {
    return (
        <div className="flex items-start gap-x-4 border-b border-rule py-2">
            <dt className="w-26 shrink-0 text-ink-mute">{label}</dt>
            <dd className="min-w-0 flex-1 break-words">
                {children}
                {note !== undefined && <div className="text-note text-ink-soft">{note}</div>}
            </dd>
            {action !== undefined && <dd className="-my-0.5 shrink-0">{action}</dd>}
        </div>
    );
}

interface FactsProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly target: Schema<"Target">;
    readonly instances: readonly Instance[];
    /** Undefined where the reader may not change how the application runs. */
    readonly onAdjust: (() => void) | undefined;
}

/** What an application runs in one environment, and how much of it is running. */
export function ApplicationFacts(props: FactsProps): ReactElement {
    const {node, environment, target, instances, onAdjust} = props;
    const {id, holds} = useWorkspace();

    const {data: effective} = useQuery({
        ...effectiveQuery(id, {scopeId: node.scope.id, environmentId: environment.id}),
        enabled: holds("config.read"),
    });

    const {image, ports = [], resources} = (effective?.workload ?? {}) as Schema<"Workload">;
    const labels: readonly string[] = Object.entries(target.labels).map(([key, value]) => `${key}=${value}`);

    // An instance that has not started yet runs nothing, which the count of ready instances already says.
    const running = new Set(instances.flatMap(({observed: {releaseId}}) => releaseId ?? []));

    const behind: number = instances
        .filter(({observed: {releaseId}}) => releaseId !== undefined && releaseId !== target.activeReleaseId)
        .length;

    return (
        <dl className="-mt-2 grid lg:grid-cols-2 lg:gap-x-10">
            <Fact label="Runs" note={image === undefined ? undefined : describeResources(resources ?? {})}>
                {image === undefined
                    ? nameProvider(target.provider)
                    : <code className="font-mono text-code break-all">{image}</code>}
            </Fact>
            <Fact
                label="Instances"
                action={onAdjust !== undefined && <Button small tone="quiet" onClick={onAdjust}>Change</Button>}
            >
                <TallyMark targets={[target]} instances={instances} />
            </Fact>
            <Fact
                label="Release"
                note={behind === 0
                    ? undefined
                    : `${countNoun(behind, "instance")} ${behind === 1 ? "runs" : "run"} ${running.size > 2
                        ? "other releases"
                        : "another release"}`}
            >
                {target.activeReleaseId === undefined
                    ? <span className="text-ink-mute">Not deployed yet</span>
                    : <ReleaseName releaseId={target.activeReleaseId} />}
            </Fact>
            <Fact
                label="Machines"
                note={labels.length === 0 ? undefined : <span className="font-mono text-code">{labels.join(", ")}</span>}
            >
                {labels.length === 0 ? "Any machine" : "Machines with these labels"}, with{" "}
                {nameProvider(target.provider)}
            </Fact>
            {effective !== undefined && <ConfigurationFact node={node} effective={effective} />}
            {ports.length > 0 && (
                <Fact label="Ports">
                    {ports.map(({name, container, protocol = "tcp"}) => (
                        <span key={name} className="mr-4 inline-block">
                            {name} <span className="font-mono text-code">{container}/{protocol}</span>
                        </span>
                    ))}
                </Fact>
            )}
        </dl>
    );
}

interface ConfigurationProps {
    readonly node: ScopeNode;
    readonly effective: Schema<"Effective">;
}

/** How much is configured, and how much of it comes from the groups around the application. */
function ConfigurationFact({node, effective: {files, variables}}: ConfigurationProps): ReactElement {
    const {slug, name: root} = useWorkspace();
    const {id: scopeId} = node.scope;
    const total: number = files.length + variables.length;

    /** The scopes that contribute to each file and each variable. */
    const origins: readonly ReadonlySet<string>[] = [
        ...files.map(({provenance}) => new Set(provenance.map(layer => layer.scopeId))),
        ...variables.map(({provenance}) => new Set([provenance.scopeId])),
    ];

    const inherited: number = origins.filter(places => !places.has(scopeId)).length;

    const sources: readonly string[] = traceLineage(node).slice(0, -1)
        .filter(({scope}) => origins.some(places => places.has(scope.id)))
        .map(({scope}) => scope.kind === "root" ? root : scope.name);

    return (
        <Fact
            label="Configuration"
            note={inherited === 0 || sources.length === 0
                ? undefined
                : `${inherited === total ? "All" : inherited} inherited from ${new Intl.ListFormat("en-AU")
                    .format(sources)}`}
        >
            <Link
                to="/$workspace/scopes/$scopeId/$view"
                params={{workspace: slug, scopeId, view: "configuration"}}
                search={previous => ({env: previous.env})}
                className="underline decoration-edge underline-offset-3 hover:decoration-ink"
            >
                {total === 0
                    ? "Nothing configured yet"
                    : `${countNoun(files.length, "file")}, ${countNoun(variables.length, "variable")}`}
            </Link>
        </Fact>
    );
}
