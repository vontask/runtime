import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, deploymentQuery, deploymentsQuery, instancesQuery, operationQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {DeploymentApproval} from "@/features/governance/deployment-approval";
import {DeployDialog} from "@/features/releases/deploy-dialog";
import {ReleaseName} from "@/features/releases/release-name";
import {Button} from "@/ui/button";
import {Choice} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment, formatExact, formatSpan, useClock} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {countNoun} from "@/features/groups/group-text";
import {MODES, OUTCOMES as HOOK_OUTCOMES} from "@/features/hooks/hook-text";

import {assessDeployment, assessOperation} from "./condition";
import {DeploymentTable, describeProgress} from "./deployment-table";
import {EventList} from "./event-list";
import {AgentLink} from "./instance-table";
import {ScopeLink} from "./scope-link";
import {verificationLabel} from "./takeover-provenance";

type StateFilter = Schema<"DeploymentState"> | "any";

const STATES: readonly {readonly value: StateFilter; readonly label: string}[] = [
    {value: "any", label: "All"},
    {value: "awaiting_approval", label: "Awaiting approval"},
    {value: "running", label: "Rolling out"},
    {value: "failed", label: "Failed"},
    {value: "succeeded", label: "Deployed"},
];

export function DeploymentsPage(): ReactElement {
    const {id, environment} = useWorkspace();
    const [state, setStateFilter] = useState<StateFilter>("any");

    const deployments = useInfiniteQuery(deploymentsQuery(id, {
        environmentId: environment?.id,
        ...(state === "any" ? {} : {state}),
    }));

    return (
        <Page title="Deployments">
            <div className="mb-3"><Choice label="Outcome" value={state} options={STATES} onChange={setStateFilter} /></div>
            <DeploymentTable
                query={deployments}
                hidden={environment === undefined ? [] : ["environment"]}
                empty={state === "any"
                    ? "Nothing has been deployed. Open an application, choose an environment, and deploy it."
                    : "No deployments match."}
            />
        </Page>
    );
}

export function DeploymentPage(): ReactElement {
    const {id, slug, can, findScope, findEnvironment} = useWorkspace();
    const {deploymentId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(deploymentQuery(id, deploymentId));
    const [returning, setReturnOpen] = useState(false);
    const now: number = useClock(1000);
    const client = useQueryClient();
    const announce = useToast();

    const cancellation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/deployments/{deploymentId}/cancel", {
            params: {path: {workspaceId: id, deploymentId}},
        })),
        onSuccess: () => client.invalidateQueries({queryKey: [id, "deployment"]}),
        onError: failure => announce(failure.message, true),
    });

    const instances = useQuery({
        ...instancesQuery(id, {applicationId: data?.applicationId, environmentId: data?.environmentId}),
        enabled: data !== undefined,
    });

    if (error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this deployment" retry={refetch} /></div>
        );
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    const {applicationId, environmentId, releaseId, previousReleaseId, state, progress, rollbackOf, steps = []} = data;
    const restart: boolean = data.kind === "restart";
    const {tone, label} = assessDeployment(data);
    const node: ScopeNode | undefined = findScope(applicationId);
    const environment = findEnvironment(environmentId);
    const name: string = node?.scope.name ?? (restart ? "an application" : "Deployment");
    const place: string = environment?.name ?? "an archived environment";
    const live: boolean = state === "awaiting_approval" || state === "pending" || state === "running";
    const permission = restart ? "instance.control" : "deployment.create";
    const permitted: boolean = can(permission, {scopeId: applicationId, environmentId});
    const names = new Map((instances.data ?? []).map(instance => [instance.id, instance.name]));

    return (
        <Page
            title={restart ? `Restart ${name} in ${place}` : `${name} to ${place}`}
            trail={(
                <>
                    {restart ? "Restart" : "Deployment"} of{" "}
                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                </>
            )}
            summary={(
                <>
                    {state === "awaiting_approval" ? "Requested" : "Started"}{" "}
                    <Moment at={data.createdAt} /> by {data.author.name}
                    {state !== "awaiting_approval"
                        && `, ${describeSpan(state)} ${formatSpan(data.createdAt, data.finishedAt, now)}`}
                    {rollbackOf !== undefined && (
                        <>
                            . Returns the release that was active before{" "}
                            <Link
                                to="/$workspace/deployments/$deploymentId"
                                params={{workspace: slug, deploymentId: rollbackOf}}
                                search={previous => ({env: previous.env})}
                                className="underline decoration-edge underline-offset-3"
                            >
                                a failed deployment
                            </Link>
                        </>
                    )}
                </>
            )}
            actions={permitted && (
                <>
                    {live && !data.cancelling && (
                        <Button busy={cancellation.isPending} onClick={() => cancellation.mutate()}>Cancel</Button>
                    )}
                    {!live && previousReleaseId !== undefined && previousReleaseId !== releaseId && (
                        <Button icon="revert" onClick={() => setReturnOpen(true)}>Roll back</Button>
                    )}
                </>
            )}
        >
            <div role="status" className="flex flex-wrap items-center gap-x-5 gap-y-2 border-y border-rule py-3">
                <span className="text-lead font-semibold"><Status tone={tone}>{label}</Status></span>
                <Progress progress={progress} />
                <span className="flex items-center gap-2">
                    {previousReleaseId !== undefined && (
                        <>
                            <ReleaseName releaseId={previousReleaseId} />
                            <span aria-hidden="true">→</span>
                            <span className="sr-only">to</span>
                        </>
                    )}
                    <ReleaseName releaseId={releaseId} />
                </span>
            </div>
            {data.live && (
                <p className="mt-3 text-ink-soft">
                    Files are replaced while the application keeps running.
                    {data.changeHooks !== undefined && ` Change hooks: ${MODES[data.changeHooks].toLowerCase()}.`}
                </p>
            )}
            {!data.live && data.changeHooks !== undefined && (
                <p className="mt-3 text-ink-soft">Change hooks: {MODES[data.changeHooks].toLowerCase()}.</p>
            )}
            {data.message !== undefined && data.message !== "" && state !== "awaiting_approval" && (
                <div className="mt-3">
                    <Callout tone={state === "failed" ? "warning" : "neutral"}>{data.message}</Callout>
                </div>
            )}
            {state === "awaiting_approval" && <DeploymentApproval deployment={data} />}
            {data.automaticRollback && live && state !== "awaiting_approval" && (
                <p className="mt-3 text-ink-soft">
                    If this fails after other instances have changed, the previous release is restored automatically.
                </p>
            )}
            {data.cancelling && live && (
                <p className="mt-3 text-ink-soft">
                    No further instances will start {restart ? "restarting" : "updating"}. An instance already changing
                    its files or process finishes first.
                </p>
            )}
            <Section title="Instances">
                {steps.length === 0 && <p className="py-2 text-ink-mute">No instance is part of this deployment yet.</p>}
                <ol className="border-t border-edge">
                    {steps.map(step => (
                        <DeploymentStep
                            key={step.instanceId}
                            kind={data.kind}
                            step={step}
                            name={names.get(step.instanceId)}
                        />
                    ))}
                </ol>
            </Section>
            {state !== "awaiting_approval" && !restart && <DeploymentApproval deployment={data} />}
            {returning && node !== undefined && environment !== undefined && previousReleaseId !== undefined && (
                <DeployDialog
                    node={node}
                    environment={environment}
                    releaseId={previousReleaseId}
                    onClose={() => setReturnOpen(false)}
                />
            )}
        </Page>
    );
}

function describeSpan(state: Schema<"DeploymentState">): string {
    return state === "pending" || state === "running" ? "running for" : "took";
}

function pickColour(index: number, succeeded: number, failed: number): string {
    if (index < succeeded) {
        return "bg-ink";
    }

    return index < succeeded + failed ? "bg-fail-fill" : "bg-rule";
}

/** One segment for each instance while they can be told apart, and a plain bar beyond that. */
function Progress({progress}: {readonly progress: Schema<"DeploymentProgress">}): ReactElement {
    const {total, succeeded, failed} = progress;

    if (total === 0 || total > 40) {
        return <span className="text-ink-soft">{describeProgress(progress)}</span>;
    }

    return (
        <span className="flex items-center gap-2.5 text-ink-soft">
            <span aria-hidden="true" className="flex gap-[3px]">
                {Array.from({length: total}, (_, index) => {
                    const colour: string = pickColour(index, succeeded, failed);

                    return <span key={index} className={`progress-segment h-3.5 w-2 -skew-x-[18deg] ${colour}`} />;
                })}
            </span>
            {describeProgress(progress)}
        </span>
    );
}

interface StepProps {
    readonly kind: Schema<"DeploymentKind">;
    readonly step: Schema<"DeploymentStep">;
    readonly name: string | undefined;
}

function DeploymentStep({kind, step, name}: StepProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {operationId, state, message, instanceId} = step;
    const {tone, label} = assessDeployment({kind, state, cancelling: false});
    const [expanded, setExpansion] = useState<boolean>();
    // Work in progress and failures explain themselves without being asked.
    const open: boolean = expanded ?? (state === "running" || state === "failed");

    const {data} = useQuery({
        ...operationQuery(id, operationId ?? ""),
        enabled: open && operationId !== undefined,
    });

    return (
        <li className="border-b border-rule py-2.5">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <span className="w-36 max-sm:flex-1"><Status tone={tone}>{label}</Status></span>
                <span className="min-w-0 flex-1 font-mono text-code font-semibold break-all max-sm:-order-1 max-sm:basis-full">{name ?? instanceId.slice(0, 8)}</span>
                {operationId !== undefined && (
                    <>
                        <Link
                            to="/$workspace/operations/$operationId"
                            params={{workspace: slug, operationId}}
                            search={previous => ({env: previous.env})}
                            className="text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                        >
                            Operation
                        </Link>
                        <Button
                            small
                            tone="quiet"
                            icon={open ? "down" : "right"}
                            aria-expanded={open}
                            aria-label={`Events for ${name ?? "this instance"}`}
                            onClick={() => setExpansion(!open)}
                        />
                    </>
                )}
            </div>
            {message !== undefined && message !== "" && <p className="mt-1 text-ink-soft sm:pl-40">{message}</p>}
            {open && data?.events !== undefined && (
                <div className="mt-2 sm:pl-40"><EventList events={data.events} live={state === "running"} /></div>
            )}
        </li>
    );
}

const VERBS: Readonly<Record<Schema<"OperationKind">, string>> = {
    deploy: "Deploy",
    start: "Start",
    stop: "Stop",
    restart: "Restart",
    reinstall: "Reinstall",
    takeover: "Take over a volume for",
    remove: "Remove",
    erase: "Erase data of",
    import: "Import data into",
    "run-hooks": "Run hooks on",
};

const OUTCOMES: Readonly<Record<Schema<"OperationAttempt">["state"], string>> = {
    leased: "In progress",
    expired: "Agent stopped responding",
    succeeded: "Done",
    failed: "Failed",
    cancelled: "Cancelled",
};

/** What the agent recorded about an attempt whose result came too late, or never. */
function describeEvidence({phase, status, code}: Schema<"AttemptEvidence">): string {
    if (phase === "announced") {
        return "The agent began to change the instance and has not reported how that ended.";
    }

    switch (status) {
        case "succeeded":
            return "The agent finished the work after losing contact.";
        case "cancelled":
            return "The agent gave up before it changed the instance.";
        default:
            return `The agent recorded a failure after losing contact${code === undefined ? "" : ` (${code})`}.`;
    }
}

export function OperationPage(): ReactElement {
    const {id, slug, findEnvironment, findScope, holds} = useWorkspace();
    const {operationId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(operationQuery(id, operationId));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const now: number = useClock(1000);

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this operation" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    const {
        kind, state, applicationId, environmentId, agentId, deploymentId, attempts = [], events = [],
        takenVolumes = [],
    } = data;

    const {tone, label} = assessOperation(data);
    const environment = findEnvironment(environmentId);

    function nameAgent(target: string): string | undefined {
        return agents.data?.find(agent => agent.id === target)?.name;
    }

    return (
        <Page
            title={`${VERBS[kind]} one instance`}
            trail={<><ScopeLink scopeId={applicationId} environmentId={environmentId} /> in {environment?.name}</>}
            summary={(
                <>
                    Requested <Moment at={data.createdAt} /> by {data.author.name}
                    {agentId !== undefined && <> on <AgentLink agentId={agentId} name={nameAgent(agentId)} /></>}
                    {deploymentId !== undefined && (
                        <>
                            , part of{" "}
                            <Link
                                to="/$workspace/deployments/$deploymentId"
                                params={{workspace: slug, deploymentId}}
                                search={previous => ({env: previous.env})}
                                className="underline decoration-edge underline-offset-3"
                            >
                                a deployment
                            </Link>
                        </>
                    )}
                </>
            )}
        >
            <div role="status" className="flex flex-wrap items-center gap-x-5 gap-y-2 border-y border-rule py-3">
                <span className="text-lead font-semibold"><Status tone={tone}>{label}</Status></span>
                {data.startedAt !== undefined && (
                    <span className="text-ink-soft">{formatSpan(data.startedAt, data.finishedAt, now)}</span>
                )}
                {data.releaseId !== undefined && <ReleaseName releaseId={data.releaseId} />}
            </div>
            {(data.message !== undefined && data.message !== "") && (
                <div className="mt-3">
                    <Callout tone={state === "failed" ? "warning" : "neutral"}>
                        {data.message}
                        {data.code !== undefined && <code className="ml-2 font-mono text-note">{data.code}</code>}
                    </Callout>
                </div>
            )}
            {data.rolledBack && (
                <p className="mt-3 text-ink-soft">The instance returned to its last working release.</p>
            )}
            {takenVolumes.length > 0 && (
                <Section
                    title="Taken volumes"
                    note="Each adopted volume names the removed instance and placement it came from, and whether the
                        exchange was confirmed."
                >
                    <Ledger
                        label="Taken volumes"
                        columns={["Volume", "Source", "Verification", "Captured", "Verified"]}
                    >
                        {takenVolumes.map(item => (
                            <tr key={item.volume}>
                                <Cell>
                                    <span className="font-mono text-code font-semibold">{item.volume}</span>
                                    <span className="block text-note text-ink-mute">from {item.sourceVolume}</span>
                                </Cell>
                                <Cell label="Source">
                                    {item.source === undefined
                                        ? <span className="text-ink-mute">Source unavailable</span>
                                        : (
                                            <>
                                                <span className="font-medium">
                                                    {item.source.instanceName ?? "Removed instance"}
                                                </span>
                                                <span className="block font-mono text-note break-all text-ink-mute">
                                                    {item.source.instanceId}
                                                </span>
                                                <span className="block text-note text-ink-soft">
                                                    <AgentLink
                                                        agentId={item.source.agentId}
                                                        name={nameAgent(item.source.agentId)}
                                                    />
                                                    {`, placement ${item.source.placement}`}
                                                    {item.source.provider === undefined
                                                        ? ""
                                                        : `, ${item.source.provider}`}
                                                </span>
                                                {item.source.applicationId !== undefined
                                                    && item.source.environmentId !== undefined && (
                                                    <span className="block text-note text-ink-soft">
                                                        {findScope(item.source.applicationId)?.scope.name
                                                            ?? "Removed or not visible"}
                                                        {" in "}
                                                        {findEnvironment(item.source.environmentId)?.name
                                                            ?? "a removed environment"}
                                                    </span>
                                                )}
                                            </>
                                        )}
                                </Cell>
                                <Cell label="Verification">
                                    <span className="font-medium">{verificationLabel(item.verification)}</span>
                                </Cell>
                                <Cell label="Captured"><Moment at={item.capturedAt} /></Cell>
                                <Cell label="Verified">
                                    {item.verifiedAt === undefined
                                        ? <span className="text-ink-mute">Not verified</span>
                                        : <Moment at={item.verifiedAt} />}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </Section>
            )}
            {data.changeHooks !== undefined && data.changeHooks.length > 0 && (
                <Section title="Change hooks" note="Reported apart from the files, which may have been applied anyway.">
                    <ul className="border-t border-edge">
                        {data.changeHooks.map(({name, state: outcome, files}) => (
                            <li key={name} className="flex flex-wrap items-center gap-x-4 border-b border-rule py-2">
                                <span className="w-36">
                                    <Status tone={HOOK_OUTCOMES[outcome].tone}>{HOOK_OUTCOMES[outcome].label}</Status>
                                </span>
                                <span className="min-w-0 flex-1 font-mono text-code font-semibold break-all">
                                    {name}
                                </span>
                                {files > 0 && (
                                    <span className="text-ink-mute">{countNoun(files, "file")} matched</span>
                                )}
                            </li>
                        ))}
                    </ul>
                </Section>
            )}
            <Section title="Events">
                {events.length === 0
                    ? (
                        <p className="py-2 text-ink-mute">
                            {state === "queued"
                                ? "Waiting for the agent to pick this up."
                                : "The agent reported no events."}
                        </p>
                    )
                    : <EventList events={events} live={state === "leased"} />}
            </Section>
            {(attempts.length > 1 || attempts.some(attempt => attempt.evidence !== undefined)) && (
                <Section
                    title="Attempts"
                    note={`An agent that stops responding loses its attempt. At most ${data.maxAttempts} are made.`}
                >
                    <ol className="border-t border-edge">
                        {attempts.map(attempt => (
                            <li key={attempt.attempt} className="flex flex-wrap gap-x-4 border-b border-rule py-2">
                                <span className="font-medium">Attempt {attempt.attempt}</span>
                                <span>{OUTCOMES[attempt.state]}</span>
                                <span className="text-ink-mute">{formatExact(attempt.startedAt)}</span>
                                {attempt.message !== undefined && <span className="basis-full text-ink-soft">{attempt.message}</span>}
                                {attempt.evidence !== undefined && (
                                    <span className="basis-full text-ink-soft">
                                        {describeEvidence(attempt.evidence)}{" "}
                                        <span className="text-ink-mute">
                                            Reported <Moment at={attempt.evidence.receivedAt} />.
                                        </span>
                                    </span>
                                )}
                            </li>
                        ))}
                    </ol>
                </Section>
            )}
        </Page>
    );
}
