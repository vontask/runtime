import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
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
import {useWorkspace} from "@/app/workspace";
import {assessDeployment, matchHealth, type HealthFilter} from "@/features/fleet/condition";
import {describeProgress} from "@/features/fleet/deployment-table";
import {FleetTable} from "@/features/fleet/fleet-table";
import {ScopeLink} from "@/features/fleet/scope-link";
import {WorkspacePluginWidgets} from "@/features/extensions/placement/plugin-slot";
import {useConcerned} from "@/features/loop/loop-use";
import {ReleaseName} from "@/features/releases/release-name";
import {Button, buttonClass} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Glyph, Status, type StatusTone} from "@/ui/status";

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
            <ol className="border-t border-rule">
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
                    title="Add a machine"
                    detail="A small service on each machine connects out to Runtime and starts the applications that you
                        deploy there."
                    link={(
                        <Link
                            to="/$workspace/agents"
                            params={{workspace: slug}}
                            className={buttonClass(next === "agent" ? "primary" : "plain")}
                        >
                            Add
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

const CONCERN_LINK = "underline decoration-edge underline-offset-3 hover:decoration-ink";

/** The title leads to what it is about: a deployment, one instance, or the list of the instances concerned. */
function ConcernTitle({concern: {title, subject}}: {readonly concern: Concern}): ReactElement {
    const {slug} = useWorkspace();

    if (subject.kind === "deployment") {
        return (
            <Link
                to="/$workspace/deployments/$deploymentId"
                params={{workspace: slug, deploymentId: subject.deploymentId}}
                search={previous => ({env: previous.env})}
                className={CONCERN_LINK}
            >
                {title}
            </Link>
        );
    }

    const [instanceId, ...others] = subject.kind === "application" ? subject.instanceIds ?? [] : [];

    if (instanceId === undefined || subject.kind !== "application") {
        return <>{title}</>;
    }

    return others.length === 0
        ? (
            <Link
                to="/$workspace/instances/$instanceId"
                params={{workspace: slug, instanceId}}
                search={previous => ({env: previous.env})}
                className={CONCERN_LINK}
            >
                {title}
            </Link>
        )
        : (
            <Link
                to="/$workspace/instances"
                params={{workspace: slug}}
                search={previous => ({env: previous.env, state: "attention", scope: subject.applicationId})}
                className={CONCERN_LINK}
            >
                {title}
            </Link>
        );
}

function ConcernRow({concern}: {readonly concern: Concern}): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {tone, detail, subject} = concern;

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
                    <ConcernTitle concern={concern} />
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
            <ul className="border-t border-rule">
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
        <Section title="Unpublished changes">
            <ul className="border-t border-rule">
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
        <Section title="Change requests to decide">
            <ul className="border-t border-rule">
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

const COUNTS: readonly (readonly [HealthFilter, string, StatusTone | undefined])[] = [
    ["any", "All instances", undefined],
    ["attention", "Need attention", "warning"],
    ["running", "Running", "settled"],
    ["stopped", "Stopped", "idle"],
];

const COUNT_LINK = "flex h-full flex-col gap-0.5 bg-sheet px-4 py-3 hover:bg-hover";

interface CountProps {
    readonly instances: readonly Schema<"Instance">[];
    readonly agents: readonly Schema<"Agent">[] | undefined;
}

/** How the workspace is, where every number opens the list that it counts. */
function HealthCounts({instances, agents}: CountProps): ReactElement {
    const {slug} = useWorkspace();
    const machines: readonly Schema<"Agent">[] = (agents ?? []).filter(({state}) => state !== "revoked");
    const reporting: number = machines.filter(({state}) => state === "online").length;

    return (
        <ul
            aria-label="Instances and machines"
            className="mb-7 grid grid-cols-2 gap-px overflow-hidden rounded-md border border-rule bg-rule md:flex
                md:*:flex-1"
        >
            {COUNTS.map(([filter, label, tone]) => {
                const count: number = instances.filter(instance => matchHealth(instance, filter)).length;

                return (
                    <li key={filter} className="max-md:first:col-span-2">
                        <Link
                            to="/$workspace/instances"
                            params={{workspace: slug}}
                            search={previous => ({env: previous.env, ...(filter === "any" ? {} : {state: filter})})}
                            className={COUNT_LINK}
                        >
                            <span className="text-name font-semibold tabular-nums">{count}</span>
                            <span className="inline-flex items-center gap-1.5 text-ink-soft">
                                {tone !== undefined && <Glyph tone={count === 0 ? "idle" : tone} />}
                                {label}
                            </span>
                        </Link>
                    </li>
                );
            })}
            {agents !== undefined && (
                <li>
                    <Link
                        to="/$workspace/agents"
                        params={{workspace: slug}}
                        search={previous => ({env: previous.env})}
                        className={COUNT_LINK}
                    >
                        <span className="text-name font-semibold tabular-nums">
                            {reporting}
                            {reporting < machines.length && (
                                <span className="text-ink-mute"> of {machines.length}</span>
                            )}
                        </span>
                        <span className="inline-flex items-center gap-1.5 text-ink-soft">
                            <Glyph tone={reporting < machines.length ? "warning" : "settled"} />
                            Machines online
                        </span>
                    </Link>
                </li>
            )}
        </ul>
    );
}

interface ConcernProps {
    readonly concerns: readonly Concern[];
    /** Whether everything that could raise a concern has been read. */
    readonly complete: boolean;
    readonly failed: boolean;
}

const SHOWN = 8;

function ConcernSection({concerns, complete, failed}: ConcernProps): ReactElement {
    const {holds} = useWorkspace();
    const [expanded, setExpanded] = useState(false);

    if (concerns.length === 0 && !complete) {
        return <Section title="Needs attention">{!failed && <Pending rows={3} />}</Section>;
    }

    if (concerns.length === 0) {
        return (
            <Section title="Nothing needs attention">
                <p className="text-ink-soft">
                    Every instance runs as configured{holds("agent.read") && ", and every machine is reporting"}.
                </p>
            </Section>
        );
    }

    return (
        <Section title="Needs attention">
            <ul className="border-t border-rule">
                {concerns.slice(0, expanded ? undefined : SHOWN)
                    .map(concern => <ConcernRow key={concern.key} concern={concern} />)}
            </ul>
            {!expanded && concerns.length > SHOWN && (
                <div className="mt-3">
                    <Button onClick={() => setExpanded(true)}>Show all {concerns.length}</Button>
                </div>
            )}
        </Section>
    );
}

const LIVE_STATES: ReadonlySet<Schema<"DeploymentState">> = new Set(["awaiting_approval", "pending", "running"]);

export function OverviewPage(): ReactElement {
    const {id, name, tree, environment, environments, holds} = useWorkspace();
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

    // Each part shows as soon as it is known, and a part that cannot be read does not hide the others.
    const sources = [
        [instances, "the instances"],
        [targets, "the applications"],
        [agents, "the machines"],
        [capacity, "the free capacity"],
        [deployments, "the deployments"],
        [suspended, "the live changes"],
    ] as const;

    const failures = sources.filter(([query]) => query.error !== null && query.data === undefined);

    const concerns: readonly Concern[] = collectConcerns({
        instances: instances.data ?? [],
        agents: agents.data ?? [],
        demands: (capacity.data?.unsatisfied ?? []).filter(demand => environmentId === undefined
            || demand.environmentId === environmentId),
        deployments: recent,
        names: new Map((agents.data ?? []).map(agent => [agent.id, agent.name])),
        suspended: suspended.data?.pages[0]?.items ?? [],
    });

    // Setup steps appear only once their state is known, so they do not flash on every visit.
    const known: boolean = details.data !== undefined && !agents.isLoading;
    const revision: number = details.data?.revision ?? 0;

    const ready: boolean = environments.length > 0
        && listApplications(tree.root).length > 0
        && revision > 0
        && (agents.data?.length ?? 1) > 0;

    const branches = tree.root?.children ?? [];

    return (
        <Page title={name}>
            {known && !ready && <GettingStarted agents={agents.data?.length ?? 0} revision={revision} />}
            {failures.map(([{error, refetch}, subject]) => error !== null && (
                <div key={subject} className="mb-4"><Failure error={error} subject={subject} retry={refetch} /></div>
            ))}
            {!readable && (
                <Empty title="You cannot see the instances of this workspace">
                    Somebody who manages access here can give you a role that includes them.
                </Empty>
            )}
            {instances.data !== undefined && (instances.data.length > 0 || ready) && (
                <HealthCounts instances={instances.data} agents={agents.data} />
            )}
            <div
                className="grid gap-x-10 gap-y-7 lg:has-[>aside:not(:empty)]:grid-cols-[minmax(0,1fr)_20rem]
                    [&>aside:empty]:hidden"
            >
                <div className="min-w-0">
                    {readable && ((known && ready) || concerns.length > 0) && (
                        <ConcernSection
                            concerns={concerns}
                            complete={sources.every(([query]) => !query.isLoading && query.error === null)}
                            failed={failures.length > 0}
                        />
                    )}
                    <Rollouts items={recent.filter(({state}) => LIVE_STATES.has(state))} />
                </div>
                <aside aria-label="Waiting for a decision" className="min-w-0">
                    <ProposalQueue />
                    <DraftList />
                </aside>
            </div>
            {environments.length > 0 && branches.length > 0 && targets.data !== undefined && (
                <div className="mt-7">
                    <Section title="Applications">
                        <FleetTable
                            nodes={branches}
                            targets={targets.data}
                            renderName={({scope}) => <ScopeLink scopeId={scope.id} />}
                        />
                    </Section>
                </div>
            )}
            {tree.root !== undefined && (
                <WorkspacePluginWidgets scopeId={tree.root.scope.id} scopeName={name} />
            )}
        </Page>
    );
}
