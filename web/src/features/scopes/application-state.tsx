import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {deploymentsQuery, instancesQuery, targetsQuery} from "@/api/queries";
import {useEnvironment, useWorkspace, type Environment} from "@/app/workspace";
import {DeploymentTable} from "@/features/fleet/deployment-table";
import {TallyMark} from "@/features/fleet/fleet-table";
import {InstanceTable} from "@/features/fleet/instance-table";
import {useInstanceUsage} from "@/features/fleet/instance-usage";
import {LoopSummary} from "@/features/loop/loop-summary";
import {ReleaseName} from "@/features/releases/release-name";
import {nameProvider} from "@/features/sessions/session-access";
import {Button, buttonClass} from "@/ui/button";
import type {RowGroup} from "@/ui/data-table";
import {Icon} from "@/ui/icon";
import {Cell, Ledger} from "@/ui/ledger";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {ApplicationFacts} from "./application-facts";
import {PendingWork} from "./pending-work";
import {RestartDialog} from "./restart-dialog";
import {TargetDialog} from "./target-dialog";

type Target = Schema<"Target">;

interface StateProps {
    readonly node: ScopeNode;
    readonly onDeploy: (environment: Environment) => void;
}

export function ApplicationState({node, onDeploy}: StateProps): ReactElement {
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
            onDeploy={onDeploy}
        />
    );
}

interface ComparisonProps {
    readonly node: ScopeNode;
    readonly targets: readonly Target[];
}

/** Every environment side by side, which shows how far apart their releases are, and then every instance. */
function Comparison({node, targets}: ComparisonProps): ReactElement {
    const {id, environments, findEnvironment, holds} = useWorkspace();
    const selectEnvironment = useEnvironment();
    const deployments = useInfiniteQuery(deploymentsQuery(id, {applicationId: node.scope.id}));
    const instances = useQuery(instancesQuery(id, {applicationId: node.scope.id}));
    const usage = useInstanceUsage(undefined);

    function assignGroup({environmentId}: Schema<"Instance">): RowGroup {
        return {key: environmentId, label: findEnvironment(environmentId)?.name ?? "Removed environment"};
    }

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
            {holds("instance.read") && (
                <Section title="Instances" actions={<MonitoringLink node={node} />}>
                    <InstanceTable
                        query={instances}
                        hidden={["application", "environment"]}
                        usage={usage}
                        group={assignGroup}
                        empty="None yet. Choose an environment and deploy to it."
                    />
                </Section>
            )}
            <Section title="Recent deployments">
                <DeploymentTable
                    query={deployments}
                    limit={8}
                    hidden={["application"]}
                    empty={targets.some(target => target.activeReleaseId !== undefined)
                        ? "No deployments to show."
                        : `Nothing has been deployed. Choose an environment to deploy ${node.scope.name}.`}
                />
            </Section>
        </>
    );
}

/** Measurements of the same instances over time, on a page of their own. */
function MonitoringLink({node}: {readonly node: ScopeNode}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId: node.scope.id, view: "monitoring"}}
            search={previous => ({env: previous.env})}
            className={buttonClass("plain", true)}
        >
            <Icon name="activity" />
            Monitoring
        </Link>
    );
}

export function PlacementRule({target}: {readonly target: Target}): ReactElement {
    const labels: readonly [string, string][] = Object.entries(target.labels);

    return (
        <span>
            {nameProvider(target.provider)}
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

interface PlacementProps extends StateProps {
    readonly environment: Environment;
    readonly target: Target | undefined;
}

/** One environment: what runs, what is configured, what is pending, and then the instances themselves. */
function Placement({node, environment, target, onDeploy}: PlacementProps): ReactElement {
    const {id, can} = useWorkspace();
    const {scope} = node;
    const [editing, setEditorOpen] = useState(false);
    const [restarting, setRestartOpen] = useState(false);
    const filter = {applicationId: scope.id, environmentId: environment.id};
    const instances = useQuery({...instancesQuery(id, filter), enabled: target !== undefined});
    const deployments = useInfiniteQuery({...deploymentsQuery(id, filter), enabled: target !== undefined});
    const usage = useInstanceUsage(environment.id);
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

    const restartable: boolean = controllable
        && target.activeReleaseId !== undefined
        && current.some(item => item.desired.running && item.observed.state !== "managed");

    return (
        <>
            <ApplicationFacts
                node={node}
                environment={environment}
                target={target}
                instances={current}
                onAdjust={adjustable ? () => setEditorOpen(true) : undefined}
            />
            <PendingWork
                node={node}
                environment={environment}
                target={target}
                deployments={deployments.data?.pages[0]?.items ?? []}
                onDeploy={onDeploy}
            />
            <Section
                title="Instances"
                actions={(
                    <>
                        <MonitoringLink node={node} />
                        {restartable && (
                            <Button small icon="restart" onClick={() => setRestartOpen(true)}>Restart all</Button>
                        )}
                    </>
                )}
            >
                <InstanceTable
                    query={instances}
                    hidden={["application", "environment"]}
                    usage={usage}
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
                    empty={target.activeReleaseId === undefined
                        ? "Nothing has been deployed here."
                        : "No deployments to show."}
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
