import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, type Schema, unwrap} from "@/api/client";
import {
    workflowNextRunsQuery,
    workflowQuery,
    workflowRunQuery,
    workflowRunsQuery,
    workflowSchedulesQuery,
} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Dialog} from "@/ui/dialog";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment, formatExact} from "@/ui/moment";
import {Callout, CodeNote, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {CancelDialog, DeleteDialog, ScheduleRemoval, StartDialog} from "./confirm-dialogs";
import {ScheduleDialog} from "./schedule-dialog";
import {WorkflowDialog} from "./workflow-dialog";
import {
    describeCron,
    describeStep,
    formatSeconds,
    RESULT_STATES,
    RUN_STATES,
    STEP_KINDS,
    TRIGGERS,
} from "./workflow-text";

type Workflow = Schema<"Workflow">;
type WorkflowRun = Schema<"WorkflowRun">;
type WorkflowSchedule = Schema<"WorkflowSchedule">;
type WorkflowStep = Schema<"WorkflowStep">;

const LIVE: ReadonlySet<Schema<"WorkflowRunState">> = new Set(["queued", "running"]);

const LINK = "font-medium decoration-edge underline-offset-3 hover:underline";

/** Starts a further run for the instances that failed, and opens it. */
function useRetry() {
    const {id, slug} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    return useMutation({
        mutationFn: (runId: string) => unwrap(api.POST("/workspaces/{workspaceId}/workflow-runs/{runId}/retry", {
            params: {path: {workspaceId: id, runId}},
            body: {},
        })),
        onSuccess: async run => {
            await navigate({
                to: "/$workspace/workflow-runs/$runId",
                params: {workspace: slug, runId: run.id},
                search: previous => ({env: previous.env}),
            });

            announce("Started again for the instances that failed");

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
        onError: error => announce(error.message, true),
    });
}

function describeLimits({timeoutSeconds = 300, retries = 0}: WorkflowStep): string {
    const attempts: string = retries === 0 ? "" : `, then ${countNoun(retries, "further attempt")}`;

    return `Up to ${formatSeconds(timeoutSeconds)} for each instance${attempts}`;
}

function describeBatches({batchSize, failureLimit}: Pick<Workflow, "batchSize" | "failureLimit">): string {
    const limit: string = failureLimit === 0
        ? "Failures do not stop the run."
        : `The run stops once ${countNoun(failureLimit, "instance")} ${failureLimit === 1 ? "has" : "have"} failed.`;

    return `Each step works on up to ${countNoun(batchSize, "instance")} at the same time. ${limit}`;
}

type Question = "start" | "edit" | "delete";

export function WorkflowPage(): ReactElement {
    const {id, can} = useWorkspace();
    const {workflowId = ""} = useParams({strict: false});
    const {data: workflow, error, refetch} = useQuery(workflowQuery(id, workflowId));
    const [question, setQuestion] = useState<Question>();

    if (error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-6"><Failure error={error} subject="this workflow" retry={refetch} /></div>
        );
    }

    if (workflow === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Pending /></div>;
    }

    const {name, description = "", enabled, scopeId, author} = workflow;
    const permitted: boolean = can("schedule.manage", {scopeId});
    const close = (): void => setQuestion(undefined);

    return (
        <Page
            title={name}
            crumbs={[]}
            summary={(
                <>
                    {description !== "" && <span className="block text-ink">{description}</span>}
                    Managed in <ScopeLink scopeId={scopeId} />. Last changed <Moment at={workflow.updatedAt} /> by{" "}
                    {author.name}.
                </>
            )}
            actions={permitted && (
                <>
                    <Menu trigger={<Button icon="more" aria-label="Workflow actions" />}>
                        <Item icon="draft" onSelect={() => setQuestion("edit")}>Edit</Item>
                        <Divider />
                        <Item icon="remove" danger onSelect={() => setQuestion("delete")}>Delete</Item>
                    </Menu>
                    <Button tone="primary" icon="start" disabled={!enabled} onClick={() => setQuestion("start")}>
                        Run now
                    </Button>
                </>
            )}
        >
            {!enabled && (
                <div className="mb-4">
                    <Callout>
                        This workflow is paused. Nobody can run it, and its schedules start nothing until someone edits
                        it and enables it again.
                    </Callout>
                </div>
            )}
            <div className="grid gap-x-8 gap-y-6 lg:grid-cols-2">
                <StepList workflow={workflow} />
                <TargetList workflow={workflow} />
            </div>
            <ScheduleSection workflowId={workflowId} permitted={permitted} />
            <RunSection workflowId={workflowId} permitted={permitted} />
            {question === "start" && <StartDialog workflow={workflow} onClose={close} />}
            {question === "edit" && <WorkflowDialog workflow={workflow} onClose={close} />}
            {question === "delete" && <DeleteDialog workflow={workflow} onClose={close} />}
        </Page>
    );
}

function StepList({workflow}: {readonly workflow: Workflow}): ReactElement {
    return (
        <section>
            <h2 className="mb-1.5 text-lead font-semibold">Steps</h2>
            <ol className="border-t border-edge">
                {workflow.steps.map((step, index) => (
                    <li key={index} className="flex gap-3 border-b border-rule py-2">
                        <span className="w-5 shrink-0 text-right text-ink-mute">{index + 1}</span>
                        <div className="min-w-0">
                            <p className="font-medium break-words">{describeStep(step)}</p>
                            {step.kind !== "wait" && (
                                <p className="text-note text-ink-mute">{describeLimits(step)}</p>
                            )}
                        </div>
                    </li>
                ))}
            </ol>
            <p className="mt-2 text-note text-ink-mute">{describeBatches(workflow)}</p>
        </section>
    );
}

function TargetList({workflow}: {readonly workflow: Workflow}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <section>
            <h2 className="mb-1.5 text-lead font-semibold">Runs on</h2>
            <ul className="border-t border-edge">
                {workflow.targets.map(({kind, id, name}) => (
                    <li key={`${kind}:${id}`} className="flex flex-wrap gap-x-2 border-b border-rule py-2">
                        {kind === "scope"
                            ? <>All instances of <ScopeLink scopeId={id} /></>
                            : (
                                <Link
                                    to="/$workspace/instances/$instanceId"
                                    params={{workspace: slug, instanceId: id}}
                                    search={previous => ({env: previous.env})}
                                    className={LINK}
                                >
                                    {name ?? "Removed or not visible"}
                                </Link>
                            )}
                    </li>
                ))}
            </ul>
            <p className="mt-2 text-note text-ink-mute">
                Each run uses the instances that exist when it starts, and acts on each of them once.
            </p>
        </section>
    );
}

interface PartProps {
    readonly workflowId: string;
    readonly permitted: boolean;
}

interface ScheduleQuestion {
    readonly kind: "edit" | "delete" | "preview";
    readonly schedule: WorkflowSchedule;
}

function ScheduleSection({workflowId, permitted}: PartProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(workflowSchedulesQuery(id, workflowId));
    const [creating, setCreateOpen] = useState(false);
    const [question, setQuestion] = useState<ScheduleQuestion>();
    const close = (): void => setQuestion(undefined);

    const columns: readonly Column<WorkflowSchedule>[] = [
        {
            key: "time",
            label: "When",
            render: ({cron, timeZone}) => (
                <>
                    <span className="block font-medium">{describeCron(cron) ?? "Custom times"}</span>
                    <span className="text-note text-ink-mute">
                        <code className="font-mono">{cron}</code>, {timeZone}
                    </span>
                </>
            ),
        },
        {
            key: "state",
            label: "State",
            render: ({enabled}) => (
                <Status tone={enabled ? "settled" : "idle"}>{enabled ? "Enabled" : "Paused"}</Status>
            ),
        },
        {
            key: "next",
            label: "Next run",
            render: ({nextRunAt, enabled}) => nextRunAt === undefined || !enabled
                ? <span className="text-ink-mute">None</span>
                : <Moment at={nextRunAt} />,
        },
        {
            key: "overlap",
            label: "If still running",
            above: "md",
            render: ({overlap}) => overlap === "cancel" ? "Cancel the previous run" : "Skip the new run",
        },
        {
            key: "missed",
            label: "If missed",
            above: "lg",
            render: ({missedRun}) => missedRun === "run_once" ? "Run once afterwards" : "Wait for the next time",
        },
    ];

    return (
        <Section
            title="Schedules"
            note="Times when this workflow runs by itself."
            actions={permitted && <Button icon="add" onClick={() => setCreateOpen(true)}>New schedule</Button>}
        >
            {error !== null && <Failure error={error} subject="schedules" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={2} />}
            {data?.items.length === 0 && (
                <p className="py-2 text-ink-mute">None yet, so this workflow only runs when someone starts it.</p>
            )}
            {data !== undefined && data.items.length > 0 && (
                <DataTable
                    label="Schedules"
                    rows={data.items}
                    columns={columns}
                    identify={schedule => schedule.id}
                    describe={({cron}) => `the schedule ${describeCron(cron) ?? cron}`}
                    menu={schedule => (
                        <>
                            <Item onSelect={() => setQuestion({kind: "preview", schedule})}>Show the next runs</Item>
                            {permitted && (
                                <>
                                    <Item icon="draft" onSelect={() => setQuestion({kind: "edit", schedule})}>
                                        Edit
                                    </Item>
                                    <Divider />
                                    <Item icon="remove" danger onSelect={() => setQuestion({kind: "delete", schedule})}>
                                        Delete
                                    </Item>
                                </>
                            )}
                        </>
                    )}
                />
            )}
            {creating && <ScheduleDialog workflowId={workflowId} onClose={() => setCreateOpen(false)} />}
            {question?.kind === "edit" && (
                <ScheduleDialog workflowId={workflowId} schedule={question.schedule} onClose={close} />
            )}
            {question?.kind === "delete" && <ScheduleRemoval schedule={question.schedule} onClose={close} />}
            {question?.kind === "preview" && <PreviewDialog schedule={question.schedule} onClose={close} />}
        </Section>
    );
}

interface PreviewProps {
    readonly schedule: WorkflowSchedule;
    readonly onClose: () => void;
}

function PreviewDialog({schedule, onClose}: PreviewProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(workflowNextRunsQuery(id, schedule.id, 5));

    return (
        <Dialog
            open
            title="Next runs"
            summary={`${describeCron(schedule.cron) ?? schedule.cron}, ${schedule.timeZone}. Shown in your time zone.`}
            onClose={onClose}
        >
            <div className="overflow-y-auto px-5 pt-1 pb-5">
                {error !== null && <Failure error={error} subject="the next runs" retry={refetch} />}
                {data === undefined && error === null && <Pending rows={3} />}
                {data?.items.length === 0 && <p className="text-ink-mute">No run is coming up.</p>}
                {data !== undefined && (
                    <ol className="grid gap-1">
                        {data.items.map(item => <li key={item}>{formatExact(item)}</li>)}
                    </ol>
                )}
            </div>
        </Dialog>
    );
}

function RunSection({workflowId, permitted}: PartProps): ReactElement {
    const {id, slug} = useWorkspace();
    const query = useInfiniteQuery({...workflowRunsQuery(id, {workflowId}), refetchInterval: 4000});
    const [cancelled, setCancelledId] = useState<string>();
    const retry = useRetry();
    const navigate = useNavigate();
    const runs: readonly WorkflowRun[] = query.data?.pages.flatMap(page => page.items) ?? [];

    const columns: readonly Column<WorkflowRun>[] = [
        {
            key: "started",
            label: "Started",
            render: run => (
                <Link
                    data-resource
                    to="/$workspace/workflow-runs/$runId"
                    params={{workspace: slug, runId: run.id}}
                    search={previous => ({env: previous.env})}
                    className={LINK}
                >
                    <Moment at={run.startedAt ?? run.createdAt} />
                </Link>
            ),
        },
        {
            key: "state",
            label: "Outcome",
            render: run => (
                <>
                    <Status tone={RUN_STATES[run.state].tone}>
                        {run.cancelling && LIVE.has(run.state) ? "Cancelling" : RUN_STATES[run.state].label}
                    </Status>
                    {run.message !== undefined && run.message !== "" && (
                        <span className="block max-w-md text-note text-ink-soft">{run.message}</span>
                    )}
                </>
            ),
        },
        {key: "total", label: "Instances", numeric: true, render: ({total}) => total},
        {
            key: "trigger",
            label: "Started by",
            render: ({trigger, author}) => (
                <>{author.name} <span className="text-ink-mute">({TRIGGERS[trigger].toLowerCase()})</span></>
            ),
        },
    ];

    return (
        <Section title="Runs">
            {query.error !== null && <Failure error={query.error} subject="runs" retry={query.refetch} />}
            {query.isPending && <Pending rows={3} />}
            {query.isSuccess && runs.length === 0 && (
                <p className="py-2 text-ink-mute">This workflow has not run yet.</p>
            )}
            {runs.length > 0 && (
                <DataTable
                    label="Runs"
                    rows={runs}
                    columns={columns}
                    identify={run => run.id}
                    describe={run => `the run of ${formatExact(run.startedAt ?? run.createdAt)}`}
                    menu={run => (
                        <>
                            <Item
                                onSelect={() => void navigate({
                                    to: "/$workspace/workflow-runs/$runId",
                                    params: {workspace: slug, runId: run.id},
                                    search: previous => ({env: previous.env}),
                                })}
                            >
                                Open
                            </Item>
                            {permitted && run.state === "failed" && (
                                <Item icon="restart" onSelect={() => retry.mutate(run.id)}>Retry failed instances</Item>
                            )}
                            {permitted && LIVE.has(run.state) && !run.cancelling && (
                                <Item icon="stop" danger onSelect={() => setCancelledId(run.id)}>Cancel run</Item>
                            )}
                        </>
                    )}
                />
            )}
            <More query={query} />
            {cancelled !== undefined && <CancelDialog runId={cancelled} onClose={() => setCancelledId(undefined)} />}
        </Section>
    );
}

export function WorkflowRunPage(): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {runId = ""} = useParams({strict: false});
    const [cancelling, setCancelOpen] = useState(false);
    const retry = useRetry();

    const {data: run, error, refetch} = useQuery({
        ...workflowRunQuery(id, runId),
        refetchInterval: query => LIVE.has(query.state.data?.state ?? "succeeded") ? 2000 : false,
    });

    const {data: workflow} = useQuery({...workflowQuery(id, run?.workflowId ?? ""), enabled: run !== undefined});

    if (error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-6"><Failure error={error} subject="this run" retry={refetch} /></div>
        );
    }

    if (run === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Pending /></div>;
    }

    const {targets = [], results = [], steps = [], retryOf, state, trigger, author, message = "", total} = run;
    const live: boolean = LIVE.has(state);
    const permitted: boolean = workflow !== undefined && can("schedule.manage", {scopeId: workflow.scopeId});
    const unsuccessful: boolean = results.some(result => result.state === "failed" || result.state === "refused");
    const name: string = workflow?.name ?? "Workflow";

    return (
        <Page
            title={`Run of ${formatExact(run.startedAt ?? run.createdAt)}`}
            crumbs={[
                <Link
                    key="workflow"
                    to="/$workspace/workflows/$workflowId"
                    params={{workspace: slug, workflowId: run.workflowId}}
                    search={previous => ({env: previous.env})}
                    className="hover:text-ink hover:underline"
                >
                    {name}
                </Link>,
            ]}
            summary={(
                <>
                    {name}, started by {author.name}
                    {trigger === "schedule" && " on a schedule"}
                    {retryOf !== undefined && (
                        <>
                            {" "}for the instances that failed in{" "}
                            <Link
                                to="/$workspace/workflow-runs/$runId"
                                params={{workspace: slug, runId: retryOf}}
                                search={previous => ({env: previous.env})}
                                className="underline decoration-edge underline-offset-3"
                            >
                                an earlier run
                            </Link>
                        </>
                    )}
                </>
            )}
            actions={permitted && (
                <>
                    {live && !run.cancelling && <Button onClick={() => setCancelOpen(true)}>Cancel run</Button>}
                    {!live && unsuccessful && (
                        <Button icon="restart" busy={retry.isPending} onClick={() => retry.mutate(runId)}>
                            Retry failed instances
                        </Button>
                    )}
                </>
            )}
        >
            <div role="status" className="flex flex-wrap items-center gap-x-5 gap-y-1 border-y border-rule py-2">
                <span className="font-semibold">
                    <Status tone={RUN_STATES[state].tone}>
                        {run.cancelling && live ? "Cancelling" : RUN_STATES[state].label}
                    </Status>
                </span>
                <span className="text-ink-soft">{countNoun(total, "instance")}</span>
                {run.finishedAt !== undefined && (
                    <span className="text-ink-soft">Finished <Moment at={run.finishedAt} /></span>
                )}
            </div>
            {message !== "" && (
                <div className="mt-3"><Callout tone={state === "failed" ? "warning" : "neutral"}>{message}</Callout></div>
            )}
            {run.cancelling && live && (
                <p className="mt-3 text-ink-soft">
                    No further work starts. Anything a machine has already begun still finishes.
                </p>
            )}
            {steps.length === 0 && (
                <p className="mt-4 text-ink-mute">
                    {live ? "No step has started yet." : "The run ended before its first step."}
                </p>
            )}
            {steps.map(step => (
                <StepResults
                    key={step.position}
                    step={step}
                    results={results.filter(result => result.position === step.position)}
                    targets={targets}
                />
            ))}
            {targets.length > 0 && <TargetSection targets={targets} />}
            {cancelling && <CancelDialog runId={runId} onClose={() => setCancelOpen(false)} />}
        </Page>
    );
}

interface ResultsProps {
    readonly step: Schema<"WorkflowStepResult">;
    readonly results: readonly Schema<"WorkflowInstanceResult">[];
    readonly targets: readonly Schema<"WorkflowRunTarget">[];
}

function StepResults({step, results, targets}: ResultsProps): ReactElement {
    const {slug} = useWorkspace();
    const {position, kind, state, message = ""} = step;
    const names = new Map(targets.map(target => [target.instanceId, target.name]));

    return (
        <Section
            title={`Step ${position + 1}: ${STEP_KINDS[kind].toLowerCase()}`}
            actions={<Status tone={RESULT_STATES[state].tone}>{RESULT_STATES[state].label}</Status>}
        >
            {message !== "" && <p className="mb-2 text-ink-soft">{message}</p>}
            {results.length > 0 && (
                <Ledger
                    label={`Results of step ${position + 1}`}
                    columns={["Instance", "Outcome", "Attempts", "Details"]}
                >
                    {results.map(result => (
                        <tr key={result.instanceId}>
                            <Cell>
                                <Link
                                    to="/$workspace/instances/$instanceId"
                                    params={{workspace: slug, instanceId: result.instanceId}}
                                    search={previous => ({env: previous.env})}
                                    className={LINK}
                                >
                                    {names.get(result.instanceId) ?? "Removed or not visible"}
                                </Link>
                            </Cell>
                            <Cell label="Outcome">
                                <Status tone={RESULT_STATES[result.state].tone}>
                                    {RESULT_STATES[result.state].label}
                                </Status>
                            </Cell>
                            <Cell label="Attempts">{result.attempt}</Cell>
                            <Cell label="Details"><ResultDetail result={result} /></Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
        </Section>
    );
}

function ResultDetail({result}: {readonly result: Schema<"WorkflowInstanceResult">}): ReactElement {
    const {slug} = useWorkspace();
    const {message, code, operationId, deploymentId, backupId} = result;
    const quiet = "underline decoration-edge underline-offset-3 hover:decoration-ink";

    return (
        <span className="flex max-w-xl flex-wrap gap-x-3">
            {message !== undefined && message !== ""
                ? <span className="break-words">{message}</span>
                : code !== undefined && code !== "" && (
                    <span>No explanation was recorded.<CodeNote code={code} /></span>
                )}
            {operationId !== undefined && (
                <Link
                    to="/$workspace/operations/$operationId"
                    params={{workspace: slug, operationId}}
                    search={previous => ({env: previous.env})}
                    className={quiet}
                >
                    What the machine did
                </Link>
            )}
            {deploymentId !== undefined && (
                <Link
                    to="/$workspace/deployments/$deploymentId"
                    params={{workspace: slug, deploymentId}}
                    search={previous => ({env: previous.env})}
                    className={quiet}
                >
                    Open the deployment
                </Link>
            )}
            {backupId !== undefined && (
                <Link
                    to="/$workspace/backups"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className={quiet}
                >
                    See backups
                </Link>
            )}
        </span>
    );
}

function TargetSection({targets}: {readonly targets: readonly Schema<"WorkflowRunTarget">[]}): ReactElement {
    return (
        <Section title="Why these instances" note="The list was fixed when the run started.">
            <Ledger label="Instances of this run" columns={["Instance", "Application", "Chosen through"]}>
                {targets.map(target => (
                    <tr key={target.instanceId}>
                        <Cell><span className="font-medium">{target.name}</span></Cell>
                        <Cell label="Application">
                            <ScopeLink scopeId={target.applicationId} environmentId={target.environmentId} />
                        </Cell>
                        <Cell label="Chosen through">
                            {target.origins.map(({kind, name}) => kind === "instance"
                                ? "The instance itself"
                                : name ?? "A place you cannot see").join(", ")}
                        </Cell>
                    </tr>
                ))}
            </Ledger>
        </Section>
    );
}
