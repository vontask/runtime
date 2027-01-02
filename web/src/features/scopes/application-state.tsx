import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {deploymentsQuery, instancesQuery, targetsQuery} from "@/api/queries";
import {useEnvironment, useWorkspace, type Environment} from "@/app/workspace";
import {assessInstance} from "@/features/fleet/condition";
import {DeploymentTable} from "@/features/fleet/deployment-table";
import {TallyMark} from "@/features/fleet/fleet-table";
import {InstanceTable} from "@/features/fleet/instance-table";
import {LoopSummary} from "@/features/loop/loop-summary";
import {ReleaseName} from "@/features/releases/release-name";
import {Button, buttonClass} from "@/ui/button";
import {Cell, Ledger} from "@/ui/ledger";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Pair} from "@/ui/pair";
import {Status, type StatusTone} from "@/ui/status";

import {RestartDialog} from "./restart-dialog";
import {TargetDialog} from "./target-dialog";

type Target = Schema<"Target">;

export function ApplicationState({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, slug, environments, environment, can} = useWorkspace();
    const {scope} = node;
    const targets = useQuery(targetsQuery(id, {applicationId: scope.id}));

    if (environments.length === 0) {
        return (
            <Empty
                title="No environments yet"
                action={can("environment.manage") && (
                    <Link
                        to="/$workspace/settings/$section"
                        params={{workspace: slug, section: "environments"}}
                        className={buttonClass("primary")}
                    >
                        Create an environment
                    </Link>
                )}
            >
                An application runs in an environment, such as Production or Staging.
            </Empty>
        );
    }

    if (targets.error !== null) {
        return <Failure error={targets.error} subject={`how ${scope.name} runs`} retry={targets.refetch} />;
    }

    if (targets.data === undefined) {
        return <Pending />;
    }

    if (environment === undefined) {
        return <Comparison node={node} targets={targets.data} />;
    }

    return (
        <Placement
            key={environment.id}
            node={node}
            environment={environment}
            target={targets.data.find(target => target.environmentId === environment.id)}
        />
    );
}

interface ComparisonProps {
    readonly node: ScopeNode;
    readonly targets: readonly Target[];
}

/** Every environment side by side, which is the only view that shows how far apart their releases are. */
function Comparison({node, targets}: ComparisonProps): ReactElement {
    const {id, environments} = useWorkspace();
    const selectEnvironment = useEnvironment();
    const deployments = useInfiniteQuery(deploymentsQuery(id, {applicationId: node.scope.id}));
    const instances = useQuery(instancesQuery(id, {applicationId: node.scope.id}));

    return (
        <>
            <Ledger label="Environments" columns={["Environment", "Instances", "Release", "Runs with"]}>
                {environments.map(environment => {
                    const target: Target | undefined = targets.find(item => item.environmentId === environment.id);

                    return (
                        <tr key={environment.id}>
                            <Cell>
                                <button
                                    type="button"
                                    onClick={() => selectEnvironment(environment)}
                                    className="font-medium decoration-edge underline-offset-3 hover:underline"
                                >
                                    {environment.name}
                                </button>
                            </Cell>
                            <Cell label="Instances">
                                {target === undefined
                                    ? <span className="text-ink-mute">Not set up</span>
                                    : (
                                        <TallyMark
                                            targets={[target]}
                                            instances={(instances.data ?? []).filter(instance =>
                                                instance.environmentId === environment.id)}
                                        />
                                    )}
                            </Cell>
                            <Cell label="Release">
                                {target !== undefined && <ReleaseName releaseId={target.activeReleaseId} />}
                            </Cell>
                            <Cell label="Runs with">{target !== undefined && <PlacementRule target={target} />}</Cell>
                        </tr>
                    );
                })}
            </Ledger>
            <Section title="Recent deployments">
                <DeploymentTable
                    query={deployments}
                    limit={8}
                    hidden={["application"]}
                    empty={`Nothing has been deployed. Choose an environment to deploy ${node.scope.name}.`}
                />
            </Section>
        </>
    );
}

export function PlacementRule({target}: {readonly target: Target}): ReactElement {
    const labels: readonly [string, string][] = Object.entries(target.labels);

    return (
        <span>
            <span className="font-mono text-code">{target.provider}</span>
            {labels.length > 0 && (
                <span className="text-ink-soft">
                    {" "}on machines with{" "}
                    <span className="font-mono text-code">
                        {labels.map(([key, value]) => `${key}=${value}`).join(", ")}
                    </span>
                </span>
            )}
        </span>
    );
}

interface StateProps {
    readonly label: string;
    readonly wanted: ReactNode;
    readonly seen: ReactNode;
    readonly equal: boolean;
    readonly moving: boolean;
}

function StateRow({label, wanted, seen, equal, moving}: StateProps): ReactElement {
    return (
        <div className="flex min-h-11 flex-wrap items-center gap-x-4 gap-y-1 border-b border-rule py-1.5">
            <dt className="w-24 text-ink-mute">{label}</dt>
            <dd className="min-w-0">
                <Pair label={label} wanted={wanted} seen={seen} equal={equal} moving={moving} />
            </dd>
        </div>
    );
}

interface PlacementProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly target: Target | undefined;
}

function Placement({node, environment, target}: PlacementProps): ReactElement {
    const {id, can} = useWorkspace();
    const {scope} = node;
    const [editing, setEditorOpen] = useState(false);
    const [restarting, setRestartOpen] = useState(false);
    const filter = {applicationId: scope.id, environmentId: environment.id};
    const instances = useQuery({...instancesQuery(id, filter), enabled: target !== undefined});
    const deployments = useInfiniteQuery({...deploymentsQuery(id, filter), enabled: target !== undefined});
    const controllable: boolean = can("instance.control", {scopeId: scope.id, environmentId: environment.id});
    const adjustable: boolean = can("target.write", {scopeId: scope.id, environmentId: environment.id});

    const dialog: ReactNode = editing && (
        <TargetDialog node={node} environment={environment} target={target} onClose={() => setEditorOpen(false)} />
    );

    if (target === undefined) {
        return (
            <>
                <Empty
                    title={`${scope.name} is not set up in ${environment.name}`}
                    action={adjustable && (
                        <Button tone="primary" onClick={() => setEditorOpen(true)}>Set up {environment.name}</Button>
                    )}
                >
                    Choose how many instances to run and which machines may run them.
                </Empty>
                {dialog}
            </>
        );
    }

    const current: readonly Schema<"Instance">[] = (instances.data ?? []).filter(item => !item.desired.removed);
    const ready: number = current.filter(item => assessInstance(item).tone === "settled").length;

    const restartable: boolean = controllable
        && target.activeReleaseId !== undefined
        && current.some(item => item.desired.running && item.observed.state !== "managed");

    const moving: boolean = current.some(item => item.operationId !== undefined);
    const unready: StatusTone = moving ? "moving" : "warning";
    const readyTone: StatusTone = ready === target.replicas ? "settled" : unready;
    const releases = new Set(current.map(item => item.observed.releaseId));
    const [only] = releases;
    const aligned: boolean = instances.data === undefined || (releases.size <= 1 && only === target.activeReleaseId);

    return (
        <>
            <dl className="-mt-4">
                <StateRow
                    label="Instances"
                    wanted={target.replicas}
                    seen={target.replicas === 0 && ready === 0
                        ? <span className="text-ink-mute">None wanted</span>
                        : <Status tone={readyTone}>{ready} ready</Status>}
                    equal={ready === target.replicas}
                    moving={moving}
                />
                <StateRow
                    label="Release"
                    wanted={<ReleaseName releaseId={target.activeReleaseId} />}
                    seen={releases.size > 1
                        ? `${releases.size} different releases`
                        : <ReleaseName releaseId={aligned ? target.activeReleaseId : only} />}
                    equal={aligned || current.length === 0}
                    moving={moving}
                />
                <div className="flex min-h-11 flex-wrap items-center gap-x-4 border-b border-rule py-1.5">
                    <dt className="w-24 text-ink-mute">Runs with</dt>
                    <dd className="flex min-w-0 flex-1 items-center justify-between gap-3">
                        <PlacementRule target={target} />
                        {adjustable && (
                            <Button small tone="quiet" onClick={() => setEditorOpen(true)}>Change</Button>
                        )}
                    </dd>
                </div>
            </dl>
            <Section
                title="Instances"
                actions={restartable && (
                    <Button small icon="restart" onClick={() => setRestartOpen(true)}>Restart {scope.name}</Button>
                )}
            >
                <InstanceTable
                    query={instances}
                    hidden={["application", "environment"]}
                    empty={target.replicas === 0
                        ? "None yet. Raise the instance count to run this application."
                        : "An instance appears once a machine has room for it."}
                />
            </Section>
            <LoopSummary node={node} environmentId={environment.id} live={target.live} />
            <Section title="Deployments">
                <DeploymentTable
                    query={deployments}
                    limit={8}
                    hidden={["application", "environment"]}
                    empty="Nothing has been deployed here."
                />
            </Section>
            {dialog}
            {restarting && (
                <RestartDialog
                    node={node}
                    environment={environment}
                    target={target}
                    onClose={() => setRestartOpen(false)}
                />
            )}
        </>
    );
}
