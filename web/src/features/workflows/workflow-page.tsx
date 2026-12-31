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
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment, formatExact} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";

type Workflow = Schema<"Workflow">;
type WorkflowRun = Schema<"WorkflowRun">;
type WorkflowSchedule = Schema<"WorkflowSchedule">;
type WorkflowStep = Schema<"WorkflowStep">;

const LIVE: ReadonlySet<Schema<"WorkflowRunState">> = new Set(["queued", "running"]);

export function describeStep(step: WorkflowStep): string {
    switch (step.kind) {
        case "power":
            return `Power ${step.action ?? "action"}`;
        case "command":
            return `Command ${step.command ?? ""}`;
        case "backup":
            return step.label === undefined || step.label === "" ? "Backup" : `Backup ${step.label}`;
        case "deploy":
            return `Deploy release ${step.releaseId ?? ""}`;
        case "wait":
            return `Wait ${step.seconds ?? 0} s`;
    }
}

export function runTone(state: Schema<"WorkflowRunState">): StatusTone {
    switch (state) {
        case "succeeded":
            return "settled";
        case "running":
            return "moving";
        case "queued":
            return "waiting";
        case "failed":
            return "failed";
        case "cancelled":
            return "idle";
        case "skipped":
            return "unknown";
    }
}

export function resultTone(state: Schema<"WorkflowResultState">): StatusTone {
    switch (state) {
        case "succeeded":
            return "settled";
        case "running":
            return "moving";
        case "pending":
            return "waiting";
        case "failed":
        case "refused":
            return "failed";
        default:
            return "idle";
    }
}

export function stepTone(state: Schema<"WorkflowStepState">): StatusTone {
    switch (state) {
        case "succeeded":
            return "settled";
        case "running":
            return "moving";
        case "pending":
            return "waiting";
        case "failed":
            return "failed";
        default:
            return "idle";
    }
}

export function WorkflowPage(): ReactElement {
    const {id, slug} = useWorkspace();
    const {workflowId = ""} = useParams({strict: false});
    const workflow = useQuery(workflowQuery(id, workflowId));
    const schedules = useQuery(workflowSchedulesQuery(id, workflowId));
    const runs = useInfiniteQuery({...workflowRunsQuery(id, {workflowId}), refetchInterval: 4000});
    const [creating, setCreateOpen] = useState(false);
    const [previewId, setPreviewId] = useState<string | undefined>(undefined);
    const [busy, setBusy] = useState<string | undefined>(undefined);
    const client = useQueryClient();
    const announce = useToast();
    const navigate = useNavigate();

    const start = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/workflows/{workflowId}/runs", {
            params: {path: {workspaceId: id, workflowId}},
            body: {},
        })),
        onSuccess: run => {
            announce("Workflow run queued.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
            void navigate({to: "/$workspace/workflow-runs/$runId", params: {workspace: slug, runId: run.id}});
        },
        onError: error => announce(error instanceof Error ? error.message : "The run could not start.", true),
    });

    const cancel = useMutation({
        mutationFn: (runId: string) => unwrap(api.POST(
            "/workspaces/{workspaceId}/workflow-runs/{runId}/cancel",
            {params: {path: {workspaceId: id, runId}}},
        )),
        onMutate: runId => setBusy(runId),
        onSettled: () => setBusy(undefined),
        onSuccess: () => {
            announce("Cancellation recorded.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
        },
        onError: error => announce(error instanceof Error ? error.message : "The run could not be cancelled.", true),
    });

    const retry = useMutation({
        mutationFn: (runId: string) => unwrap(api.POST(
            "/workspaces/{workspaceId}/workflow-runs/{runId}/retry",
            {params: {path: {workspaceId: id, runId}}, body: {}},
        )),
        onSuccess: run => {
            announce("Retry queued.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
            void navigate({to: "/$workspace/workflow-runs/$runId", params: {workspace: slug, runId: run.id}});
        },
        onError: error => announce(error instanceof Error ? error.message : "The retry could not start.", true),
    });

    const removeSchedule = useMutation({
        mutationFn: (scheduleId: string) => unwrap(api.DELETE(
            "/workspaces/{workspaceId}/workflow-schedules/{scheduleId}",
            {params: {path: {workspaceId: id, scheduleId}}},
        )),
        onSuccess: () => {
            announce("Schedule deleted.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
        },
        onError: error => announce(error instanceof Error ? error.message : "The schedule could not be deleted.", true),
    });

    if (workflow.error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={workflow.error} subject="this workflow" retry={workflow.refetch} />
            </div>
        );
    }

    if (workflow.data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    const current: Workflow = workflow.data;
    const runItems: readonly WorkflowRun[] | undefined = runs.data?.pages.flatMap(page => page.items);
    const scheduleItems: readonly WorkflowSchedule[] = schedules.data?.items ?? [];

    return (
        <Page
            title={current.name}
            trail={<>Workflow in <ScopeLink scopeId={current.scopeId} /></>}
            summary={(
                <>
                    {current.description !== undefined && current.description !== "" && `${current.description} `}
                    Created by {current.author.name}. Targets resolve when a run starts; each step is authorised for
                    every instance as the author when it runs.
                </>
            )}
            actions={(
                <>
                    <Button
                        tone="primary"
                        icon="start"
                        busy={start.isPending}
                        disabled={!current.enabled}
                        onClick={() => start.mutate()}
                    >
                        Run now
                    </Button>
                </>
            )}
        >
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-y border-rule py-3">
                <Status tone={current.enabled ? "settled" : "idle"}>
                    {current.enabled ? "Enabled" : "Paused"}
                </Status>
                <span className="text-ink-soft">Batch size {current.batchSize}</span>
                <span className="text-ink-soft">
                    Failure limit {current.failureLimit === 0 ? "none" : current.failureLimit}
                </span>
                <span className="text-ink-soft">Updated <Moment at={current.updatedAt} /></span>
            </div>

            <div className="mt-6 grid gap-8 lg:grid-cols-2">
                <Section title="Steps">
                    <ol className="border-t border-edge">
                        {current.steps.map((step, index) => (
                            <li
                                key={index}
                                className="flex flex-wrap items-baseline gap-x-3 gap-y-1 border-b border-rule py-2.5"
                            >
                                <span className="font-mono text-note text-ink-mute">{index + 1}</span>
                                <span className="font-medium">{describeStep(step)}</span>
                                <span className="text-note text-ink-mute">
                                    timeout {step.timeoutSeconds ?? 300} s
                                    {step.retries === 1 && ", 1 retry"}
                                    {step.retries !== undefined && step.retries > 1 && `, ${step.retries} retries`}
                                </span>
                            </li>
                        ))}
                    </ol>
                </Section>
                <Section title="Targets">
                    <ul className="border-t border-edge">
                        {current.targets.map(target => (
                            <li
                                key={`${target.kind}:${target.id}`}
                                className="flex flex-wrap items-baseline gap-x-2 border-b border-rule py-2.5"
                            >
                                <span className="text-ink-mute">{target.kind === "scope" ? "Scope" : "Instance"}</span>
                                {target.kind === "scope"
                                    ? <ScopeLink scopeId={target.id} />
                                    : (
                                        <Link
                                            to="/$workspace/instances/$instanceId"
                                            params={{workspace: slug, instanceId: target.id}}
                                            className="font-medium decoration-edge underline-offset-3 hover:underline"
                                        >
                                            {target.name ?? target.id}
                                        </Link>
                                    )}
                                {target.kind === "scope" && target.name !== undefined && target.name !== "" && (
                                    <span className="text-note text-ink-mute">{target.name}</span>
                                )}
                            </li>
                        ))}
                    </ul>
                    <p className="mt-2 text-note text-ink-mute">
                        An instance matched by several targets appears once in each run. New members of a group are
                        included from the next run.
                    </p>
                </Section>
            </div>

            <Section
                title="Schedules"
                note="Times use the schedule's own time zone. Overlapping and missed runs follow the rules shown."
                actions={<Button icon="add" onClick={() => setCreateOpen(true)}>New schedule</Button>}
            >
                {schedules.error !== null && (
                    <Failure error={schedules.error} subject="schedules" retry={schedules.refetch} />
                )}
                {schedules.data === undefined && schedules.error === null && <Pending rows={2} />}
                {schedules.data !== undefined && scheduleItems.length === 0 && (
                    <p className="py-2 text-ink-mute">No schedule runs this workflow automatically.</p>
                )}
                {scheduleItems.length > 0 && (
                    <Ledger
                        label="Schedules"
                        columns={["Cron", "Time zone", "State", "Overlap", "Missed", "Next run", ""]}
                    >
                        {scheduleItems.map(schedule => (
                            <tr key={schedule.id}>
                                <Cell><span className="font-mono text-code">{schedule.cron}</span></Cell>
                                <Cell label="Time zone">{schedule.timeZone}</Cell>
                                <Cell label="State">
                                    <Status tone={schedule.enabled ? "settled" : "idle"}>
                                        {schedule.enabled ? "Enabled" : "Disabled"}
                                    </Status>
                                </Cell>
                                <Cell label="Overlap">{schedule.overlap === "cancel" ? "Cancel earlier" : "Skip"}</Cell>
                                <Cell label="Missed">
                                    {schedule.missedRun === "run_once" ? "Catch up once" : "Skip"}
                                </Cell>
                                <Cell label="Next run">
                                    {schedule.nextRunAt === undefined
                                        ? <span className="text-ink-mute">None</span>
                                        : <Moment at={schedule.nextRunAt} />}
                                </Cell>
                                <Cell>
                                    <span className="flex gap-1">
                                        <Button
                                            small
                                            onClick={() => setPreviewId(
                                                previewId === schedule.id ? undefined : schedule.id,
                                            )}
                                        >
                                            Next runs
                                        </Button>
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="remove"
                                            aria-label="Delete schedule"
                                            onClick={() => removeSchedule.mutate(schedule.id)}
                                        />
                                    </span>
                                    {previewId === schedule.id && (
                                        <NextRuns workspaceId={id} scheduleId={schedule.id} />
                                    )}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>

            <Section
                title="Runs"
                note="Every run keeps the targets it resolved when it started and a result for each step and instance."
            >
                {runs.error !== null && <Failure error={runs.error} subject="runs" retry={runs.refetch} />}
                {runs.data === undefined && runs.error === null && <Pending rows={3} />}
                {runItems !== undefined && runItems.length === 0 && (
                    <p className="py-2 text-ink-mute">This workflow has not run yet.</p>
                )}
                {runItems !== undefined && runItems.length > 0 && (
                    <Ledger label="Runs" columns={["Run", "Trigger", "State", "Instances", "Started", "Code", ""]}>
                        {runItems.map(run => (
                            <tr key={run.id}>
                                <Cell>
                                    <Link
                                        to="/$workspace/workflow-runs/$runId"
                                        params={{workspace: slug, runId: run.id}}
                                        className="font-mono text-code decoration-edge underline-offset-3
                                            hover:underline"
                                    >
                                        {run.id.slice(0, 8)}
                                    </Link>
                                </Cell>
                                <Cell label="Trigger">{run.trigger}</Cell>
                                <Cell label="State"><Status tone={runTone(run.state)}>{run.state}</Status></Cell>
                                <Cell label="Instances">{run.total}</Cell>
                                <Cell label="Started"><Moment at={run.startedAt ?? run.createdAt} /></Cell>
                                <Cell label="Code">{run.code ?? ""}</Cell>
                                <Cell>
                                    <span className="flex gap-1">
                                        {LIVE.has(run.state) && !run.cancelling && (
                                            <Button
                                                small
                                                busy={busy === run.id}
                                                onClick={() => cancel.mutate(run.id)}
                                            >
                                                Cancel
                                            </Button>
                                        )}
                                        {run.state === "failed" && (
                                            <Button small onClick={() => retry.mutate(run.id)}>Retry failed</Button>
                                        )}
                                    </span>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
                {runs.data !== undefined && <More query={runs} />}
            </Section>

            {creating && <ScheduleCreateDialog workflowId={workflowId} onClose={() => setCreateOpen(false)} />}
        </Page>
    );
}

interface NextRunsProps {
    readonly workspaceId: string;
    readonly scheduleId: string;
}

function NextRuns({workspaceId, scheduleId}: NextRunsProps): ReactElement {
    const query = useQuery(workflowNextRunsQuery(workspaceId, scheduleId, 5));

    if (query.error !== null) {
        return <span className="mt-1 block text-note text-fail">Could not preview the next runs.</span>;
    }

    if (query.data === undefined) {
        return <span className="mt-1 block text-note text-ink-mute">Loading next runs…</span>;
    }

    return (
        <ol className="mt-2 block space-y-0.5 text-note text-ink-soft">
            {query.data.items.map(item => (
                <li key={item} className="whitespace-nowrap">{formatExact(item)}</li>
            ))}
        </ol>
    );
}

interface ScheduleDialogProps {
    readonly workflowId: string;
    readonly onClose: () => void;
}

function ScheduleCreateDialog({workflowId, onClose}: ScheduleDialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [cron, setCron] = useState("0 3 * * *");
    const [timeZone, setTimeZone] = useState("UTC");
    const [missedRun, setMissedRun] = useState<Schema<"WorkflowMissedRun">>("skip");
    const [overlap, setOverlap] = useState<Schema<"WorkflowOverlap">>("skip");
    const [enabled, setEnabled] = useState(true);

    const create = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/workflows/{workflowId}/schedules", {
            params: {path: {workspaceId: id, workflowId}},
            body: {cron, timeZone, missedRun, overlap, enabled},
        })),
        onSuccess: () => {
            announce("Schedule created.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
            onClose();
        },
        onError: error => announce(error instanceof Error ? error.message : "The schedule could not be created.", true),
    });

    return (
        <Dialog
            open
            title="New schedule"
            summary="Five cron fields: minute, hour, day of month, month, day of week."
            onClose={onClose}
        >
            <Form
                action="Create"
                busy={create.isPending}
                error={create.error}
                onSubmit={() => create.mutate()}
                onCancel={onClose}
            >
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Cron">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={cron}
                                onChange={event => setCron(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Time zone" hint="An IANA name, such as Europe/Berlin.">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={timeZone}
                                onChange={event => setTimeZone(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
                <Field label="Overlapping run" hint="What happens when a run is still active at the next time.">
                    {links => (
                        <Select
                            {...links}
                            value={overlap}
                            onChange={event => setOverlap(event.target.value as Schema<"WorkflowOverlap">)}
                        >
                            <option value="skip">Skip the new occurrence</option>
                            <option value="cancel">Cancel the active run and start</option>
                        </Select>
                    )}
                </Field>
                <Field label="Missed run" hint="What happens when the server was unavailable at the scheduled time.">
                    {links => (
                        <Select
                            {...links}
                            value={missedRun}
                            onChange={event => setMissedRun(event.target.value as Schema<"WorkflowMissedRun">)}
                        >
                            <option value="skip">Skip it and wait for the next time</option>
                            <option value="run_once">Run once when the server returns</option>
                        </Select>
                    )}
                </Field>
                <Checkbox label="Enabled" checked={enabled} onChange={setEnabled} />
            </Form>
        </Dialog>
    );
}

export function WorkflowRunPage(): ReactElement {
    const {id, slug} = useWorkspace();
    const {runId = ""} = useParams({strict: false});

    const run = useQuery({
        ...workflowRunQuery(id, runId),
        refetchInterval: query => {
            const state = query.state.data?.state;

            return state === "queued" || state === "running" ? 2000 : false;
        },
    });

    const client = useQueryClient();
    const announce = useToast();
    const navigate = useNavigate();

    const workflow = useQuery({
        ...workflowQuery(id, run.data?.workflowId ?? ""),
        enabled: run.data !== undefined,
    });

    const [busy, setBusy] = useState(false);

    const cancel = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/workflow-runs/{runId}/cancel", {
            params: {path: {workspaceId: id, runId}},
        })),
        onMutate: () => setBusy(true),
        onSettled: () => setBusy(false),
        onSuccess: () => {
            announce("Cancellation recorded.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
        },
        onError: error => announce(error instanceof Error ? error.message : "The run could not be cancelled.", true),
    });

    const retry = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/workflow-runs/{runId}/retry", {
            params: {path: {workspaceId: id, runId}},
            body: {},
        })),
        onSuccess: created => {
            announce("Retry queued.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
            void navigate({to: "/$workspace/workflow-runs/$runId", params: {workspace: slug, runId: created.id}});
        },
        onError: error => announce(error instanceof Error ? error.message : "The retry could not start.", true),
    });

    if (run.error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={run.error} subject="this workflow run" retry={run.refetch} />
            </div>
        );
    }

    if (run.data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    const value: WorkflowRun = run.data;
    const targets = value.targets ?? [];
    const results = value.results ?? [];
    const steps = value.steps ?? [];
    const names: ReadonlyMap<string, string> = new Map(targets.map(target => [target.instanceId, target.name]));
    const live: boolean = LIVE.has(value.state);
    const canRetry: boolean = results.some(result => result.state === "failed" || result.state === "refused");

    return (
        <Page
            title={`Run ${value.id.slice(0, 8)}`}
            trail={(
                <>
                    {workflow.data === undefined
                        ? "Workflow run"
                        : (
                            <Link
                                to="/$workspace/workflows/$workflowId"
                                params={{workspace: slug, workflowId: value.workflowId}}
                                className="decoration-edge underline-offset-3 hover:underline"
                            >
                                {workflow.data.name}
                            </Link>
                        )}
                    {" "}run
                </>
            )}
            summary={(
                <>
                    {value.trigger} run started by {value.author.name}. Targets were fixed when the run started.
                </>
            )}
            actions={(
                <>
                    {live && !value.cancelling && (
                        <Button busy={busy} onClick={() => cancel.mutate()}>Cancel</Button>
                    )}
                    {canRetry && <Button onClick={() => retry.mutate()}>Retry failed</Button>}
                </>
            )}
        >
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-y border-rule py-3">
                <span className="text-lead font-semibold">
                    <Status tone={runTone(value.state)}>{value.state}</Status>
                </span>
                <span className="text-ink-soft">{value.total} instances</span>
                <span className="text-ink-soft">Batch size {value.batchSize}</span>
                <span className="text-ink-soft">
                    Failure limit {value.failureLimit === 0 ? "none" : value.failureLimit}
                </span>
                <span className="text-ink-soft">Created <Moment at={value.createdAt} /></span>
                {value.finishedAt !== undefined && (
                    <span className="text-ink-soft">Finished <Moment at={value.finishedAt} /></span>
                )}
            </div>
            {value.message !== undefined && value.message !== "" && (
                <div className="mt-3">
                    <Callout tone={value.state === "failed" ? "warning" : "neutral"}>{value.message}</Callout>
                </div>
            )}
            {value.cancelling && live && (
                <p className="mt-3 text-ink-soft">
                    Cancellation requested. Work already handed to an agent may still finish as an ordinary operation.
                </p>
            )}

            <Section title="Steps">
                {steps.length === 0 && (
                    <p className="py-2 text-ink-mute">No step was started; the run ended before its steps.</p>
                )}
                {steps.length > 0 && (
                    <Ledger label="Steps" columns={["#", "Kind", "State", "Attempt", "Code", "Message", "Started"]}>
                        {steps.map(step => (
                            <tr key={step.position}>
                                <Cell>{step.position + 1}</Cell>
                                <Cell label="Kind">{step.kind}</Cell>
                                <Cell label="State"><Status tone={stepTone(step.state)}>{step.state}</Status></Cell>
                                <Cell label="Attempt">{step.attempt}</Cell>
                                <Cell label="Code">{step.code ?? ""}</Cell>
                                <Cell label="Message">{step.message ?? ""}</Cell>
                                <Cell label="Started">
                                    {step.startedAt === undefined ? "" : <Moment at={step.startedAt} />}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>

            <Section title="Targets">
                {targets.length === 0 && (
                    <p className="py-2 text-ink-mute">No instance matched the targets when this run started.</p>
                )}
                {targets.length > 0 && (
                    <Ledger label="Run targets" columns={["Instance", "Application", "Matched by"]}>
                        {targets.map(target => (
                            <tr key={target.instanceId}>
                                <Cell>
                                    <Link
                                        to="/$workspace/instances/$instanceId"
                                        params={{workspace: slug, instanceId: target.instanceId}}
                                        className="font-medium decoration-edge underline-offset-3 hover:underline"
                                    >
                                        {target.name}
                                    </Link>
                                </Cell>
                                <Cell label="Application">
                                    <ScopeLink scopeId={target.applicationId} environmentId={target.environmentId} />
                                </Cell>
                                <Cell label="Matched by">
                                    {target.origins.map(origin => (
                                        <span
                                            key={`${origin.kind}:${origin.id}`}
                                            className="mr-2 inline-block text-note text-ink-soft"
                                        >
                                            {origin.kind === "scope" ? "Scope " : "Instance "}
                                            {origin.name ?? origin.id}
                                        </span>
                                    ))}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>

            <Section
                title="Results"
                note="Every step records a result for each instance: succeeded, failed, refused, skipped, or cancelled."
            >
                {results.length === 0 && <p className="py-2 text-ink-mute">No result rows exist for this run.</p>}
                {steps.map(step => {
                    const rows = results.filter(result => result.position === step.position);

                    if (rows.length === 0) {
                        return null;
                    }

                    return (
                        <div key={step.position} className="mt-6 first:mt-0">
                            <h3 className="mb-1.5 font-semibold">
                                Step {step.position + 1} · {step.kind}
                            </h3>
                            <Ledger
                                label={`Results for step ${step.position + 1}`}
                                columns={["Instance", "State", "Attempt", "Code", "Message", "Reference"]}
                            >
                                {rows.map(result => (
                                    <tr key={result.instanceId}>
                                        <Cell>
                                            <Link
                                                to="/$workspace/instances/$instanceId"
                                                params={{workspace: slug, instanceId: result.instanceId}}
                                                className="decoration-edge underline-offset-3 hover:underline"
                                            >
                                                {names.get(result.instanceId) ?? result.instanceId}
                                            </Link>
                                        </Cell>
                                        <Cell label="State">
                                            <Status tone={resultTone(result.state)}>{result.state}</Status>
                                        </Cell>
                                        <Cell label="Attempt">{result.attempt}</Cell>
                                        <Cell label="Code">{result.code ?? ""}</Cell>
                                        <Cell label="Message">{result.message ?? ""}</Cell>
                                        <Cell label="Reference">
                                            {result.operationId !== undefined && (
                                                <Link
                                                    to="/$workspace/operations/$operationId"
                                                    params={{workspace: slug, operationId: result.operationId}}
                                                    className="font-mono text-note underline decoration-edge
                                                        underline-offset-3"
                                                >
                                                    operation
                                                </Link>
                                            )}
                                            {result.deploymentId !== undefined && (
                                                <Link
                                                    to="/$workspace/deployments/$deploymentId"
                                                    params={{workspace: slug, deploymentId: result.deploymentId}}
                                                    className="ml-2 font-mono text-note underline decoration-edge
                                                        underline-offset-3"
                                                >
                                                    deployment
                                                </Link>
                                            )}
                                            {result.backupId !== undefined && (
                                                <span className="ml-2 font-mono text-note text-ink-soft">
                                                    backup {result.backupId.slice(0, 8)}
                                                </span>
                                            )}
                                        </Cell>
                                    </tr>
                                ))}
                            </Ledger>
                        </div>
                    );
                })}
            </Section>
            {value.scheduleId !== undefined && (
                <p className="mt-6 text-note text-ink-mute">Triggered by schedule {value.scheduleId}.</p>
            )}
            {value.retryOf !== undefined && (
                <p className="mt-6 text-note text-ink-mute">
                    Retry of run{" "}
                    <Link
                        to="/$workspace/workflow-runs/$runId"
                        params={{workspace: slug, runId: value.retryOf}}
                        className="font-mono underline decoration-edge underline-offset-3"
                    >
                        {value.retryOf.slice(0, 8)}
                    </Link>
                    .
                </p>
            )}
        </Page>
    );
}
