import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {useToast} from "@/ui/toast";

import {describeCron, describeStep} from "./workflow-text";

type Workflow = Schema<"Workflow">;

interface StartProps {
    readonly workflow: Workflow;
    readonly onClose: () => void;
}

export function StartDialog({workflow, onClose}: StartProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {id: workflowId, name, steps} = workflow;
    const client = useQueryClient();
    const navigate = useNavigate();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/workflows/{workflowId}/runs", {
            params: {path: {workspaceId: id, workflowId}},
            body: {},
        })),
        onSuccess: async run => {
            onClose();

            await navigate({
                to: "/$workspace/workflow-runs/$runId",
                params: {workspace: slug, runId: run.id},
                search: previous => ({env: previous.env}),
            });

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
    });

    return (
        <Dialog
            open
            title={`Run ${name} now?`}
            summary="On every instance that the workflow covers, these steps run in order:"
            onClose={onClose}
        >
            <Form
                action="Run workflow"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <ol className="list-decimal pl-5">
                    {steps.map((step, index) => <li key={index} className="break-words">{describeStep(step)}</li>)}
                </ol>
                <p className="text-ink-soft">
                    The steps use your permissions. You can cancel the run, but work that a machine has already begun
                    still finishes.
                </p>
            </Form>
        </Dialog>
    );
}

interface CancelProps {
    readonly runId: string;
    readonly onClose: () => void;
}

export function CancelDialog({runId, onClose}: CancelProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/workflow-runs/{runId}/cancel", {
            params: {path: {workspaceId: id, runId}},
        })),
        onSuccess: async () => {
            announce("Cancelling the run");

            onClose();

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
    });

    return (
        <Dialog open title="Cancel this run?" onClose={onClose}>
            <Form
                action="Cancel run"
                tone="danger"
                dismissal="Keep running"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    No further work starts. Anything a machine has already begun still finishes, and steps that are done
                    are not undone.
                </p>
            </Form>
        </Dialog>
    );
}

interface DeleteProps {
    readonly workflow: Workflow;
    readonly onClose: () => void;
}

export function DeleteDialog({workflow, onClose}: DeleteProps): ReactElement {
    const {id, slug} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/workflows/{workflowId}", {
            params: {path: {workspaceId: id, workflowId: workflow.id}},
        })),
        onSuccess: async () => {
            onClose();

            await navigate({
                to: "/$workspace/workflows",
                params: {workspace: slug},
                search: previous => ({env: previous.env}),
            });

            announce(`${workflow.name} deleted`);

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
    });

    return (
        <Dialog open title={`Delete ${workflow.name}?`} onClose={onClose}>
            <Form
                action="Delete workflow"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Its schedules and the results of its runs are deleted with it, and this cannot be undone. Activity
                    still shows who ran it and when.
                </p>
            </Form>
        </Dialog>
    );
}

interface ScheduleProps {
    readonly schedule: Schema<"WorkflowSchedule">;
    readonly onClose: () => void;
}

export function ScheduleRemoval({schedule, onClose}: ScheduleProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/workflow-schedules/{scheduleId}", {
            params: {path: {workspaceId: id, scheduleId: schedule.id}},
        })),
        onSuccess: async () => {
            announce("Schedule deleted");

            onClose();

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
    });

    return (
        <Dialog
            open
            title="Delete this schedule?"
            summary={`${describeCron(schedule.cron) ?? schedule.cron}, ${schedule.timeZone}`}
            onClose={onClose}
        >
            <Form
                action="Delete schedule"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>The workflow no longer runs at these times. You can still run it by hand, and past runs are kept.</p>
            </Form>
        </Dialog>
    );
}
