import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, type Schema, unwrap} from "@/api/client";
import {workflowsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select, Textarea} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

type WorkflowStep = Schema<"WorkflowStep">;
type WorkflowTarget = Schema<"WorkflowTarget">;

const EXAMPLE_STEPS = JSON.stringify([{kind: "power", action: "restart"}], null, 2);

function describeSteps(steps: readonly WorkflowStep[]): string {
    return steps.map(step => step.kind).join(" · ");
}

function readList<Item>(text: string, label: string): Item[] {
    let parsed: unknown;

    try {
        parsed = JSON.parse(text);
    } catch {
        throw new Error(`${label} must be valid JSON.`);
    }

    if (!Array.isArray(parsed) || parsed.some(item => typeof item !== "object" || item === null)) {
        throw new Error(`${label} must be a JSON array of objects.`);
    }

    return parsed as Item[];
}

export function WorkflowsPage(): ReactElement {
    const {id, slug, tree} = useWorkspace();
    const query = useQuery(workflowsQuery(id));
    const [creating, setCreateOpen] = useState(false);
    const [running, setRunning] = useState<string | undefined>(undefined);
    const client = useQueryClient();
    const announce = useToast();

    const workflows = query.data;

    const start = useMutation({
        mutationFn: (workflowId: string) => unwrap(api.POST("/workspaces/{workspaceId}/workflows/{workflowId}/runs", {
            params: {path: {workspaceId: id, workflowId}},
            body: {},
        })),
        onMutate: workflowId => setRunning(workflowId),
        onSettled: () => setRunning(undefined),
        onSuccess: () => {
            announce("Workflow run queued.");
            void client.invalidateQueries({queryKey: [id, "workflow"]});
        },
        onError: error => announce(error instanceof Error ? error.message : "The workflow could not be started.", true),
    });

    const rootName: string = tree.root?.scope.name ?? "workspace";

    return (
        <Page
            title="Workflows"
            summary="Reusable sequences of steps that run on every instance of a workspace, group, or application."
            actions={<Button tone="primary" icon="add" onClick={() => setCreateOpen(true)}>New workflow</Button>}
        >
            {query.error !== null && <Failure error={query.error} subject="workflows" retry={query.refetch} />}
            {workflows === undefined && query.error === null && <Pending />}
            {workflows?.length === 0 && (
                <Empty title="No workflows yet">
                    Define a workflow once and schedule it, or run it by hand. Each run records a result for every
                    instance and step.
                </Empty>
            )}
            {workflows !== undefined && workflows.length > 0 && (
                <Ledger label="Workflows" columns={["Name", "Scope", "Enabled", "Steps", "Targets", "Updated", ""]}>
                    {workflows.map(workflow => (
                        <tr key={workflow.id}>
                            <Cell>
                                <Link
                                    to="/$workspace/workflows/$workflowId"
                                    params={{workspace: slug, workflowId: workflow.id}}
                                    className="font-medium decoration-edge underline-offset-3 hover:underline"
                                >
                                    {workflow.name}
                                </Link>
                                {workflow.description !== undefined && workflow.description !== "" && (
                                    <span className="block text-note text-ink-mute">{workflow.description}</span>
                                )}
                            </Cell>
                            <Cell label="Scope"><ScopeLink scopeId={workflow.scopeId} /></Cell>
                            <Cell label="Enabled">
                                <Status tone={workflow.enabled ? "settled" : "idle"}>
                                    {workflow.enabled ? "Enabled" : "Paused"}
                                </Status>
                            </Cell>
                            <Cell label="Steps">
                                <span className="text-ink-soft">{describeSteps(workflow.steps)}</span>
                            </Cell>
                            <Cell label="Targets">{workflow.targets.length}</Cell>
                            <Cell label="Updated"><Moment at={workflow.updatedAt} /></Cell>
                            <Cell>
                                <Button
                                    small
                                    icon="start"
                                    busy={running === workflow.id}
                                    disabled={!workflow.enabled}
                                    onClick={() => start.mutate(workflow.id)}
                                >
                                    Run
                                </Button>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            {creating && (
                <WorkflowCreateDialog
                    rootName={rootName}
                    scopes={[
                        ...(tree.root === undefined ? [] : [tree.root]),
                        ...Array.from(tree.nodes.values()).filter(node => node.scope.kind !== "root"),
                    ]}
                    rootId={tree.root?.scope.id ?? ""}
                    onClose={() => setCreateOpen(false)}
                />
            )}
        </Page>
    );
}

interface CreateDialogProps {
    readonly rootName: string;
    readonly rootId: string;
    readonly scopes: readonly {readonly scope: Schema<"Scope">}[];
    readonly onClose: () => void;
}

function WorkflowCreateDialog({rootName, rootId, scopes, onClose}: CreateDialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [name, setName] = useState("");
    const [scopeId, setScopeId] = useState(rootId);
    const [description, setDescription] = useState("");
    const [enabled, setEnabled] = useState(true);
    const [batchSize, setBatchSize] = useState(50);
    const [failureLimit, setFailureLimit] = useState(1);
    const [stepsText, setStepsText] = useState(EXAMPLE_STEPS);

    const [targetsText, setTargetsText] = useState(JSON.stringify(
        [{kind: "scope", id: rootId}], null, 2,
    ));

    const [localError, setLocalError] = useState<string | undefined>(undefined);

    const create = useMutation({
        mutationFn: (body: Schema<"WorkflowCreate">) => unwrap(api.POST("/workspaces/{workspaceId}/workflows", {
            params: {path: {workspaceId: id}},
            body,
        })),
        onSuccess: workflow => {
            announce(`Workflow ${workflow.name} created.`);
            void client.invalidateQueries({queryKey: [id, "workflow"]});
            onClose();
        },
    });

    function submit(): void {
        let steps: WorkflowStep[];
        let targets: WorkflowTarget[];

        try {
            steps = readList<WorkflowStep>(stepsText, "Steps");
            targets = readList<WorkflowTarget>(targetsText, "Targets");
        } catch (error) {
            setLocalError(error instanceof Error ? error.message : "The definition is not valid.");

            return;
        }

        if (name.trim() === "") {
            setLocalError("Name the workflow.");

            return;
        }

        setLocalError(undefined);

        create.mutate({
            scopeId,
            name: name.trim(),
            description,
            enabled,
            steps,
            targets,
            batchSize,
            failureLimit,
        });
    }

    return (
        <Dialog
            open
            wide
            title="New workflow"
            summary="Steps run in order for each targeted instance. Targets are resolved again each time a run starts."
            onClose={onClose}
        >
            <Form
                action="Create"
                busy={create.isPending}
                error={localError ?? create.error}
                onSubmit={submit}
                onCancel={onClose}
            >
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Name">
                        {links => (
                            <Input
                                {...links}
                                value={name}
                                maxLength={200}
                                placeholder="Nightly restart"
                                onChange={event => setName(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Defined at" hint="The scope whose operators manage this workflow.">
                        {links => (
                            <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                                {scopes.map(node => (
                                    <option key={node.scope.id} value={node.scope.id}>
                                        {node.scope.kind === "root"
                                            ? `${rootName} (workspace)`
                                            : `${node.scope.path} · ${node.scope.name}`}
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                </div>
                <Field label="Description">
                    {links => (
                        <Input
                            {...links}
                            value={description}
                            maxLength={2000}
                            onChange={event => setDescription(event.target.value)}
                        />
                    )}
                </Field>
                <div className="grid gap-4 sm:grid-cols-3">
                    <Field label="Batch size" hint="Instances worked on at once.">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                min={1}
                                max={1000}
                                value={batchSize}
                                onChange={event => setBatchSize(Number(event.target.value))}
                            />
                        )}
                    </Field>
                    <Field label="Failure limit" hint="0 means no limit.">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                min={0}
                                value={failureLimit}
                                onChange={event => setFailureLimit(Number(event.target.value))}
                            />
                        )}
                    </Field>
                    <div className="self-end pb-2">
                        <Checkbox label="Enabled" checked={enabled} onChange={setEnabled} />
                    </div>
                </div>
                <Field
                    label="Steps"
                    hint={"JSON array. Kinds: power {action}, command {command}, backup {label}, deploy {releaseId}, " +
                        "wait {seconds}; optional timeoutSeconds, retries."}
                >
                    {links => (
                        <Textarea
                            {...links}
                            code
                            rows={7}
                            value={stepsText}
                            onChange={event => setStepsText(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label="Targets"
                    hint={"JSON array of {\"kind\":\"scope\",\"id\":\"…\"} or {\"kind\":\"instance\",\"id\":\"…\"}. " +
                        "Overlapping targets act on an instance once."}
                >
                    {links => (
                        <Textarea
                            {...links}
                            code
                            rows={6}
                            value={targetsText}
                            onChange={event => setTargetsText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
