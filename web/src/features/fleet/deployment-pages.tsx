import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {
    agentsQuery,
    deploymentQuery,
    deploymentsQuery,
    instanceQuery,
    instancesQuery,
    operationQuery,
} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {DeploymentApproval} from "@/features/governance/deployment-approval";
import {useAddress} from "@/features/loop/address";
import {DeployDialog} from "@/features/releases/deploy-dialog";
import {ReleaseName} from "@/features/releases/release-name";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment, formatExact, formatSpan, useClock} from "@/ui/moment";
import {Callout, CodeNote, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Picker, type PickerOption} from "@/ui/picker";
import {Status} from "@/ui/status";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {countNoun} from "@/features/groups/group-text";
import {OUTCOMES as HOOK_OUTCOMES} from "@/features/hooks/hook-text";

import {assessDeployment, assessOperation} from "./condition";
import {CancelDialog} from "./cancel-dialog";
import {DeploymentTable, describeProgress} from "./deployment-table";
import {EventList} from "./event-list";
import {AgentLink} from "./instance-table";
import {ScopeLink} from "./scope-link";
import {verificationLabel} from "./takeover-provenance";

type DeploymentState = Schema<"DeploymentState">;

const STATES: readonly {readonly value: DeploymentState; readonly label: string}[] = [
    {value: "awaiting_approval", label: "Waiting for approval"},
    {value: "pending", label: "Waiting to start"},
    {value: "running", label: "In progress"},
    {value: "succeeded", label: "Succeeded"},
    {value: "failed", label: "Failed"},
    {value: "cancelled", label: "Cancelled"},
];

export function DeploymentsPage(): ReactElement {
    const {id, name, tree, environment} = useWorkspace();
    const [{state: wanted, scope, search = ""}, updateAddress] = useAddress();
    const state: DeploymentState | undefined = STATES.find(({value}) => value === wanted)?.value;
    const filtered: boolean = state !== undefined || scope !== undefined || search !== "";

    const applications: readonly PickerOption[] = [...tree.nodes.values()]
        .filter(node => node.scope.kind === "application")
        .map(node => ({value: node.scope.id, label: node.scope.name, note: describePath(node, name)}));

    const deployments = useInfiniteQuery(deploymentsQuery(id, {
        environmentId: environment?.id,
        ...(state === undefined ? {} : {state}),
        ...(scope === undefined ? {} : {applicationId: scope}),
    }));

    return (
        <Page
            title="Deployments"
            summary="A deployment makes running instances use the published configuration, a few at a time."
        >
            <Toolbar label="Deployment filters">
                <SearchField
                    label="Search deployments"
                    className="w-full sm:w-60"
                    value={search}
                    onChange={value => updateAddress({search: value})}
                />
                <Picker
                    aria-label={`Application: ${applications.find(({value}) => value === scope)?.label
                        ?? "All applications"}`}
                    className="sm:max-w-56"
                    value={scope ?? ""}
                    options={[{value: "", label: "All applications"}, ...applications]}
                    onChange={value => updateAddress({scope: value})}
                />
                <Select
                    aria-label="Outcome"
                    className="sm:max-w-48"
                    value={state ?? ""}
                    onChange={event => updateAddress({state: event.target.value})}
                >
                    <option value="">Any outcome</option>
                    {STATES.map(({value, label}) => <option key={value} value={value}>{label}</option>)}
                </Select>
                {filtered && (
                    <Button
                        small
                        tone="quiet"
                        onClick={() => updateAddress({state: undefined, scope: undefined, search: undefined})}
                    >
                        Clear filters
                    </Button>
                )}
            </Toolbar>
            <DeploymentTable
                query={deployments}
                search={search}
                hidden={environment === undefined ? [] : ["environment"]}
                empty={filtered
                    ? "No deployment matches these filters."
                    : "Nothing has been deployed yet. Open an application and choose Deploy to start."}
            />
        </Page>
    );
}

export function DeploymentPage(): ReactElement {
    const {id, slug, can, findScope, findEnvironment} = useWorkspace();
    const {deploymentId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(deploymentQuery(id, deploymentId));
    /** The release that the open dialog proposes. */
    const [proposed, setProposedRelease] = useState<string>();
    const now: number = useClock(1000);
    const [cancelling, setCancelOpen] = useState(false);

    const instances = useQuery({
        ...instancesQuery(id, {applicationId: data?.applicationId, environmentId: data?.environmentId}),
        enabled: data !== undefined,
    });

    if (error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-6"><Failure error={error} subject="this deployment" retry={refetch} /></div>
        );
    }

    if (data === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Pending /></div>;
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
            title={restart ? `Restart of ${name} in ${place}` : `Deployment of ${name} to ${place}`}
            crumbs={[<ScopeLink key="application" scopeId={applicationId} environmentId={environmentId} />]}
            summary={(
                <>
                    {state === "awaiting_approval" ? "Requested" : "Started"}{" "}
                    <Moment at={data.createdAt} /> by {data.author.name}
                    {state !== "awaiting_approval"
                        && `, ${describeSpan(state)} ${formatSpan(data.createdAt, data.finishedAt, now)}`}
                    {rollbackOf !== undefined && (
                        <>
                            . Restores the release that was active before{" "}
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
                        <Button onClick={() => setCancelOpen(true)}>
                            Cancel {restart ? "restart" : "deployment"}
                        </Button>
                    )}
                    {!live && previousReleaseId !== undefined && previousReleaseId !== releaseId && (
                        <Button icon="revert" onClick={() => setProposedRelease(previousReleaseId)}>Roll back</Button>
                    )}
                    {state === "failed" && !restart && node !== undefined && environment !== undefined && (
                        <Button tone="primary" icon="deployment" onClick={() => setProposedRelease(releaseId)}>
                            Deploy again
                        </Button>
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
                    {data.changeHooks !== undefined && ` ${HOOK_NOTES[data.changeHooks]}`}
                </p>
            )}
            {!data.live && data.changeHooks !== undefined && (
                <p className="mt-3 text-ink-soft">{HOOK_NOTES[data.changeHooks]}</p>
            )}
            {data.message !== undefined && data.message !== "" && state !== "awaiting_approval" && (
                <div className="mt-3">
                    <Callout tone={state === "failed" ? "failed" : "neutral"}>{data.message}</Callout>
                </div>
            )}
            {state === "awaiting_approval" && <DeploymentApproval deployment={data} />}
            {data.automaticRollback && live && state !== "awaiting_approval" && (
                <p className="mt-3 text-ink-soft">
                    If this fails after some instances have changed, those instances return to
                    the previous release by themselves.
                </p>
            )}
            {data.cancelling && live && (
                <p className="mt-3 text-ink-soft">
                    No further instances will start {restart ? "restarting" : "updating"}. An instance that is already
                    changing finishes first.
                </p>
            )}
            <Section title="Instances">
                {steps.length === 0 && <p className="py-2 text-ink-mute">No instance has been chosen for this deployment yet.</p>}
                <ol className="border-t border-edge">
                    {steps.map(step => (
                        <DeploymentStep
                            key={step.instanceId}
                            kind={data.kind}
                            step={step}
                            name={names.get(step.instanceId)}
                            place={{scopeId: applicationId, environmentId}}
                        />
                    ))}
                </ol>
            </Section>
            {state !== "awaiting_approval" && !restart && <DeploymentApproval deployment={data} />}
            {cancelling && (
                <CancelDialog deployment={data} onClose={() => setCancelOpen(false)} />
            )}
            {proposed !== undefined && node !== undefined && environment !== undefined && (
                <DeployDialog
                    node={node}
                    environment={environment}
                    releaseId={proposed}
                    onClose={() => setProposedRelease(undefined)}
                />
            )}
        </Page>
    );
}

/** What happens to the commands that an application runs after its files change. */
const HOOK_NOTES: Readonly<Record<Schema<"ChangeHookMode">, string>> = {
    skip: "Actions that are set to run after a file changes are skipped.",
    automatic: "Actions that are set to run after a file changes run by themselves.",
    deferred: "Actions that are set to run after a file changes wait until someone runs them.",
};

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
    readonly place: {readonly scopeId: string; readonly environmentId: string};
}

function DeploymentStep({kind, step, name, place}: StepProps): ReactElement {
    const {id, slug, can} = useWorkspace();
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
        <li className="border-b border-rule py-1.5">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <span className="w-36 max-sm:flex-1"><Status tone={tone}>{label}</Status></span>
                <span className="min-w-0 flex-1 font-medium break-all max-sm:-order-1 max-sm:basis-full">
                    <Link
                        to="/$workspace/instances/$instanceId"
                        params={{workspace: slug, instanceId}}
                        search={previous => ({env: previous.env})}
                        className="decoration-edge underline-offset-3 hover:underline"
                    >
                        {name ?? "Removed or not visible"}
                    </Link>
                </span>
                {state === "failed" && name !== undefined && can("console.read", {...place, instanceId}) && (
                    <Link
                        to="/$workspace/instances/$instanceId/$view"
                        params={{workspace: slug, instanceId, view: "console"}}
                        search={previous => ({env: previous.env})}
                        className="text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                    >
                        Open console
                    </Link>
                )}
                {operationId !== undefined && (
                    <>
                        <Link
                            to="/$workspace/operations/$operationId"
                            params={{workspace: slug, operationId}}
                            search={previous => ({env: previous.env})}
                            className="text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                        >
                            Full record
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
    takeover: "Use data from a removed instance for",
    remove: "Remove",
    erase: "Erase data of",
    import: "Import data into",
    "run-hooks": "Run change actions on",
};

const OUTCOMES: Readonly<Record<Schema<"OperationAttempt">["state"], string>> = {
    leased: "In progress",
    expired: "The machine stopped responding",
    succeeded: "Done",
    failed: "Failed",
    cancelled: "Cancelled",
};

/** What the agent recorded about an attempt whose result came too late, or never. */
function describeEvidence({phase, status}: Schema<"AttemptEvidence">): string {
    if (phase === "announced") {
        return "The machine began to change the instance and has not reported how that ended.";
    }

    switch (status) {
        case "succeeded":
            return "The machine finished the work after losing contact.";
        case "cancelled":
            return "The machine gave up before it changed the instance.";
        default:
            return "The machine recorded a failure after losing contact.";
    }
}

export function OperationPage(): ReactElement {
    const {id, slug, findEnvironment, findScope, holds} = useWorkspace();
    const {operationId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(operationQuery(id, operationId));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});

    const {data: instance} = useQuery({
        ...instanceQuery(id, data?.instanceId ?? ""),
        enabled: data !== undefined && holds("instance.read"),
    });

    const now: number = useClock(1000);

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-6"><Failure error={error} subject="this record" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Pending /></div>;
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
            title={`${VERBS[kind]} ${instance?.name ?? "an instance"}`}
            crumbs={[<ScopeLink key="application" scopeId={applicationId} environmentId={environmentId} />]}
            summary={(
                <>
                    {environment !== undefined && `In ${environment.name}. `}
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
                    <Callout tone={state === "failed" ? "failed" : "neutral"}>
                        {data.message}
                        {data.code !== undefined && <CodeNote code={data.code} />}
                    </Callout>
                </div>
            )}
            {data.rolledBack && (
                <p className="mt-3 text-ink-soft">The instance returned to the last release that worked.</p>
            )}
            {takenVolumes.length > 0 && (
                <Section
                    title="Data from a removed instance"
                    note="Volumes moved here from a removed instance, and whether the move was confirmed."
                >
                    <Ledger
                        label="Data from a removed instance"
                        columns={["Volume", "Came from", "Result", "Copied", "Confirmed"]}
                    >
                        {takenVolumes.map(item => (
                            <tr key={item.volume}>
                                <Cell>
                                    <span className="font-medium">{item.volume}</span>
                                    <span className="block text-note text-ink-mute">from {item.sourceVolume}</span>
                                </Cell>
                                <Cell label="Came from">
                                    {item.source === undefined
                                        ? <span className="text-ink-mute">No longer known</span>
                                        : (
                                            <>
                                                <span className="font-medium">
                                                    {item.source.instanceName ?? "Removed instance"}
                                                </span>
                                                <span className="block text-note text-ink-soft">
                                                    <AgentLink
                                                        agentId={item.source.agentId}
                                                        name={nameAgent(item.source.agentId)}
                                                    />
                                                    {`, copy ${item.source.placement}`}
                                                    {item.source.provider === undefined
                                                        ? ""
                                                        : `, runs with ${item.source.provider}`}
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
                                <Cell label="Result">
                                    <span className="font-medium">{verificationLabel(item.verification)}</span>
                                </Cell>
                                <Cell label="Copied"><Moment at={item.capturedAt} /></Cell>
                                <Cell label="Confirmed">
                                    {item.verifiedAt === undefined
                                        ? <span className="text-ink-mute">Not confirmed</span>
                                        : <Moment at={item.verifiedAt} />}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </Section>
            )}
            {data.changeHooks !== undefined && data.changeHooks.length > 0 && (
                <Section
                    title="Change hooks"
                    note="They run after the files are in place, so the files may have changed even if a hook
                        failed."
                >
                    <ul className="border-t border-edge">
                        {data.changeHooks.map(({name, state: outcome, files}) => (
                            <li key={name} className="flex flex-wrap items-center gap-x-4 border-b border-rule py-2">
                                <span className="w-36">
                                    <Status tone={HOOK_OUTCOMES[outcome].tone}>{HOOK_OUTCOMES[outcome].label}</Status>
                                </span>
                                <span className="min-w-0 flex-1 font-medium break-all">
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
            <Section title="What happened">
                {events.length === 0
                    ? (
                        <p className="py-2 text-ink-mute">
                            {state === "queued"
                                ? "Waiting for the machine to pick this up."
                                : "The machine reported nothing."}
                        </p>
                    )
                    : <EventList events={events} live={state === "leased"} />}
            </Section>
            {(attempts.length > 1 || attempts.some(attempt => attempt.evidence !== undefined)) && (
                <Section
                    title="Attempts"
                    note={"If a machine stops responding, Runtime tries again, "
                        + `up to ${countNoun(data.maxAttempts, "time")}.`}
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
                                        {attempt.evidence.status === "failed"
                                            && attempt.evidence.code !== undefined
                                            && <CodeNote code={attempt.evidence.code} />}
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
