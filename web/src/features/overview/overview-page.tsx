import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {listApplications} from "@/api/access";
import type {Schema} from "@/api/client";
import {
    agentsQuery,
    capacityQuery,
    deploymentsQuery,
    draftsQuery,
    instancesQuery,
    loopTargetsQuery,
    proposalsQuery,
    targetsQuery,
    workspaceQuery,
} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {assessDeployment, assessInstance, needsAttention} from "@/features/fleet/condition";
import {describeProgress} from "@/features/fleet/deployment-table";
import {FleetTable} from "@/features/fleet/fleet-table";
import {ScopeLink} from "@/features/fleet/scope-link";
import {WorkspacePluginWidgets} from "@/features/extensions/placement/plugin-slot";
import {useConcerned} from "@/features/loop/loop-use";
import {ReleaseName} from "@/features/releases/release-name";
import {buttonClass} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Glyph, Status} from "@/ui/status";

import {collectConcerns, type Concern} from "./concerns";

interface StepProps {
    readonly done: boolean;
    readonly title: string;
    readonly detail: string;
    readonly link: ReactNode;
}

function SetupStep({done, title, detail, link}: StepProps): ReactElement {
    return (
        <li className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-rule py-3.5">
            <Glyph tone={done ? "settled" : "waiting"} />
            <div className="min-w-0 flex-1 basis-64">
                <p className={done ? "text-ink-mute" : "font-semibold"}>
                    {title}
                    {done && <span className="sr-only"> (done)</span>}
                </p>
                {!done && <p className="text-ink-soft">{detail}</p>}
            </div>
            {!done && link}
        </li>
    );
}

interface StartProps {
    readonly agents: number;
    readonly revision: number;
}

/** The first run of a workspace. Each step is judged from what exists, so it can be done in any order or elsewhere. */
function GettingStarted({agents, revision}: StartProps): ReactElement {
    const {slug, tree, environments} = useWorkspace();
    const applications: number = listApplications(tree.root).length;
    const [application] = listApplications(tree.root);
    const rootId: string = tree.root?.scope.id ?? "";

    const next = ([
        ["environment", environments.length > 0],
        ["agent", agents > 0],
        ["application", applications > 0],
        ["configuration", revision > 0],
    ] as const).find(([, done]) => !done)?.[0];

    return (
        <Section title="Set up this workspace">
            <ol className="border-t border-edge">
                <SetupStep
                    done={environments.length > 0}
                    title="Create an environment"
                    detail="Applications run in environments, such as Production, and their configuration can differ in
                        each one."
                    link={(
                        <Link
                            to="/$workspace/settings/$section"
                            params={{workspace: slug, section: "environments"}}
                            className={buttonClass(next === "environment" ? "primary" : "plain")}
                        >
                            Create
                        </Link>
                    )}
                />
                <SetupStep
                    done={agents > 0}
                    title="Enrol an agent"
                    detail="An agent is a background service on a managed machine. It connects out to Runtime and
                        starts the applications you deploy."
                    link={(
                        <Link
                            to="/$workspace/agents"
                            params={{workspace: slug}}
                            className={buttonClass(next === "agent" ? "primary" : "plain")}
                        >
                            Enrol
                        </Link>
                    )}
                />
                <SetupStep
                    done={applications > 0}
                    title="Add an application"
                    detail="An application is one thing you run, such as a bot, a website, or a game server."
                    link={(
                        <Link
                            to="/$workspace/scopes/$scopeId/$view"
                            params={{workspace: slug, scopeId: rootId, view: "state"}}
                            className={buttonClass(next === "application" ? "primary" : "plain")}
                        >
                            Add
                        </Link>
                    )}
                />
                <SetupStep
                    done={revision > 0}
                    title="Publish its configuration"
                    detail="Describe how it runs and add its files. Nothing changes on a machine until you deploy."
                    link={application !== undefined && (
                        <Link
                            to="/$workspace/scopes/$scopeId/$view"
                            params={{workspace: slug, scopeId: application.scope.id, view: "configuration"}}
                            className={buttonClass(next === "configuration" ? "primary" : "plain")}
                        >
                            Configure {application.scope.name}
                        </Link>
                    )}
                />
            </ol>
        </Section>
    );
}

function ConcernRow({concern}: {readonly concern: Concern}): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {tone, title, detail, subject} = concern;

    return (
        <li className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 border-b border-rule py-2.5 md:grid-cols-[auto_minmax(0,18rem)_minmax(0,1fr)]">
            <span className="mt-[5px]"><Glyph tone={tone} /></span>
            <p className="min-w-0">
                {subject.kind === "agent"
                    ? (
                        <Link
                            to="/$workspace/agents/$agentId"
                            params={{workspace: slug, agentId: subject.agentId}}
                            search={previous => ({env: previous.env})}
                            className="font-medium decoration-edge underline-offset-3 hover:underline"
                        >
                            {subject.name}
                        </Link>
                    )
                    : (
                        <>
                            <ScopeLink scopeId={subject.applicationId} environmentId={subject.environmentId} />
                            <span className="text-ink-mute"> in {findEnvironment(subject.environmentId)?.name}</span>
                        </>
                    )}
            </p>
            <div className="min-w-0 max-md:col-start-2">
                <p>
                    {subject.kind === "deployment"
                        ? (
                            <Link
                                to="/$workspace/deployments/$deploymentId"
                                params={{workspace: slug, deploymentId: subject.deploymentId}}
                                search={previous => ({env: previous.env})}
                                className="underline decoration-edge underline-offset-3 hover:decoration-ink"
                            >
                                {title}
                            </Link>
                        )
                        : title}
                </p>
                {detail !== undefined && <p className="max-w-3xl break-words text-ink-soft">{detail}</p>}
            </div>
        </li>
    );
}

function Rollouts({items}: {readonly items: readonly Schema<"Deployment">[]}): ReactElement | null {
    const {slug, findEnvironment} = useWorkspace();

    if (items.length === 0) {
        return null;
    }

    return (
        <Section title="In progress">
            <ul className="border-t border-edge">
                {items.map(deployment => {
                    const {tone, label} = assessDeployment(deployment);

                    return (
                        <li key={deployment.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-rule py-2.5">
                            <Link
                                to="/$workspace/deployments/$deploymentId"
                                params={{workspace: slug, deploymentId: deployment.id}}
                                search={previous => ({env: previous.env})}
                                className="font-medium decoration-edge underline-offset-3 hover:underline"
                            >
                                <Status tone={tone}>{label}</Status>
                            </Link>
                            <span>
                                <ScopeLink
                                    scopeId={deployment.applicationId}
                                    environmentId={deployment.environmentId}
                                />
                                <span className="text-ink-mute"> in {findEnvironment(deployment.environmentId)?.name}</span>
                            </span>
                            <ReleaseName releaseId={deployment.releaseId} />
                            <span className="text-ink-soft">{describeProgress(deployment.progress)}</span>
                        </li>
                    );
                })}
            </ul>
        </Section>
    );
}

function DraftList(): ReactElement | null {
    const {id, slug, holds} = useWorkspace();
    const {data} = useInfiniteQuery({...draftsQuery(id, "open"), enabled: holds("config.read")});
    const drafts: readonly Schema<"Draft">[] = (data?.pages[0]?.items ?? []).filter(draft => draft.changeCount > 0);

    if (drafts.length === 0) {
        return null;
    }

    return (
        <Section title="Waiting to be published">
            <ul className="border-t border-edge">
                {drafts.slice(0, 5).map(draft => (
                    <li key={draft.id} className="flex flex-wrap items-center gap-x-3 border-b border-rule py-2.5">
                        <Icon name="draft" className="text-ink-mute" />
                        <Link
                            to="/$workspace/drafts/$draftId"
                            params={{workspace: slug, draftId: draft.id}}
                            search={previous => ({env: previous.env})}
                            className="font-medium decoration-edge underline-offset-3 hover:underline"
                        >
                            {draft.title}
                        </Link>
                        <span className="text-ink-soft">
                            {draft.changeCount === 1 ? "1 change" : `${draft.changeCount} changes`} by{" "}
                            {draft.author.name},{" "}
                            <Moment at={draft.updatedAt} />
                        </span>
                    </li>
                ))}
            </ul>
        </Section>
    );
}

/** Someone has to decide these, so they come before drafts, which only wait for their author. */
function ProposalQueue(): ReactElement | null {
    const {id, slug, holds} = useWorkspace();

    const {data} = useInfiniteQuery({
        ...proposalsQuery(id, {state: "open", readiness: true}),
        enabled: holds("config.read"),
    });

    const proposals: readonly Schema<"Proposal">[] = data?.pages[0]?.items ?? [];

    if (proposals.length === 0) {
        return null;
    }

    return (
        <Section title="Proposals to decide">
            <ul className="border-t border-edge">
                {proposals.slice(0, 5).map(({id: proposalId, reason, submitter, createdAt, readiness}) => (
                    <li key={proposalId} className="flex flex-wrap items-center gap-x-3 border-b border-rule py-2.5">
                        <Glyph tone="waiting" />
                        <Link
                            to="/$workspace/proposals/$proposalId"
                            params={{workspace: slug, proposalId}}
                            search={previous => ({env: previous.env})}
                            className="line-clamp-1 min-w-0 font-medium decoration-edge underline-offset-3 hover:underline"
                        >
                            {reason}
                        </Link>
                        <span className="text-ink-soft">
                            by {submitter.name}, <Moment at={createdAt} />{readiness?.ready === true && ", approved"}
                        </span>
                    </li>
                ))}
            </ul>
        </Section>
    );
}

function describeHealth(workspace: Workspace, instances: readonly Schema<"Instance">[]): string {
    const wanted: readonly Schema<"Instance">[] = instances
        .filter(({desired}) => desired.running && !desired.removed);

    const healthy: number = wanted.filter(item => !needsAttention(assessInstance(item).tone)).length;
    const place: string = workspace.environment === undefined ? "" : ` in ${workspace.environment.name}`;

    if (wanted.length === 0) {
        return `Nothing is meant to be running${place}.`;
    }

    if (wanted.length === 1) {
        return healthy === 1
            ? `The instance${place} matches its desired state.`
            : `The instance${place} does not match its desired state.`;
    }

    return healthy === wanted.length
        ? `All ${wanted.length} instances${place} match their desired state.`
        : `${healthy} of ${wanted.length} instances${place} match their desired state.`;
}

const LIVE_STATES: ReadonlySet<Schema<"DeploymentState">> = new Set(["awaiting_approval", "pending", "running"]);

export function OverviewPage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {id, name, tree, environment, environments, holds} = workspace;
    const environmentId: string | undefined = environment?.id;
    const readable: boolean = holds("instance.read");
    const instances = useQuery({...instancesQuery(id, {environmentId}), enabled: readable});
    const targets = useQuery({...targetsQuery(id), enabled: readable});
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const capacity = useQuery({...capacityQuery(id), enabled: holds("agent.read")});
    const deployments = useInfiniteQuery({...deploymentsQuery(id, {environmentId}), enabled: holds("operation.read")});
    const details = useQuery(workspaceQuery(id));
    const watched: boolean = useConcerned({node: tree.root, environmentId});
    const suspended = useInfiniteQuery({...loopTargetsQuery(id, {environmentId, suspended: true}), enabled: watched});
    const recent: readonly Schema<"Deployment">[] = deployments.data?.pages.flatMap(page => page.items) ?? [];

    const failure: Error | null = instances.error
        ?? targets.error
        ?? agents.error
        ?? capacity.error
        ?? deployments.error;

    if (failure !== null) {
        return (
            <Page title={name}>
                <Failure
                    error={failure}
                    subject="the state of this workspace"
                    retry={() => Promise.all([
                        instances.refetch(),
                        targets.refetch(),
                        agents.refetch(),
                        capacity.refetch(),
                        deployments.refetch(),
                    ])}
                />
            </Page>
        );
    }

    if ([instances, targets, agents, capacity, deployments, details].some(query => query.isLoading)) {
        return <Page title={name}><Pending rows={6} /></Page>;
    }

    const concerns: readonly Concern[] = collectConcerns({
        instances: instances.data ?? [],
        agents: agents.data ?? [],
        demands: (capacity.data?.unsatisfied ?? []).filter(demand => environmentId === undefined
            || demand.environmentId === environmentId),
        deployments: recent,
        names: new Map((agents.data ?? []).map(agent => [agent.id, agent.name])),
        suspended: suspended.data?.pages[0]?.items ?? [],
    });

    const revision: number = details.data?.revision ?? 0;
    const applications: number = listApplications(tree.root).length;

    const complete: boolean = environments.length > 0
        && applications > 0
        && revision > 0
        && (agents.data?.length ?? 1) > 0;

    const branches = tree.root?.children ?? [];

    return (
        <Page title={name} summary={complete ? describeHealth(workspace, instances.data ?? []) : undefined}>
            {!complete && <GettingStarted agents={agents.data?.length ?? 0} revision={revision} />}
            {(complete || concerns.length > 0) && (
                <Section title={concerns.length === 0 ? "Nothing needs attention" : "Needs attention"}>
                    {concerns.length === 0
                        ? (
                            <p className="text-ink-soft">
                                Every instance matches its desired state, and every agent is reporting.
                            </p>
                        )
                        : (
                            <ul className="border-t border-edge">
                                {concerns.map(concern => <ConcernRow key={concern.key} concern={concern} />)}
                            </ul>
                        )}
                </Section>
            )}
            <Rollouts items={recent.filter(({state}) => LIVE_STATES.has(state))} />
            <ProposalQueue />
            {environments.length > 0 && branches.length > 0 && readable && (
                <Section title="Everything">
                    <FleetTable
                        nodes={branches}
                        targets={targets.data ?? []}
                        renderName={({scope}) => <ScopeLink scopeId={scope.id} />}
                    />
                </Section>
            )}
            <DraftList />
            {tree.root !== undefined && (
                <WorkspacePluginWidgets scopeId={tree.root.scope.id} scopeName={name} />
            )}
        </Page>
    );
}
