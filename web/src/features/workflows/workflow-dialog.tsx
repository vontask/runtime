import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {useToast} from "@/ui/toast";

import {draftStep, findGap, type StepDraft} from "./step-draft";
import {StepFields} from "./step-fields";
import {TargetFields} from "./target-fields";

type Workflow = Schema<"Workflow">;
type WorkflowTarget = Schema<"WorkflowTarget">;

interface WorkflowProps {
    /** The workflow to edit. Without one, the dialog creates a workflow. */
    readonly workflow?: Workflow;
    readonly onClose: () => void;
}

export function WorkflowDialog({workflow, onClose}: WorkflowProps): ReactElement {
    const {id, name: workspaceName, tree, can} = useWorkspace();
    const managed = [...tree.nodes.values()].filter(node => can("schedule.manage", {scopeId: node.scope.id}));
    const [name, setNameText] = useState(workflow?.name ?? "");
    const [description, setDescriptionText] = useState(workflow?.description ?? "");
    const [scopeId, setScopeId] = useState(workflow?.scopeId ?? managed[0]?.scope.id ?? "");
    const [enabled, setEnabledState] = useState(workflow?.enabled ?? true);
    const [batchSize, setBatchSize] = useState(workflow?.batchSize ?? 50);
    const [failureLimit, setFailureLimit] = useState(workflow?.failureLimit ?? 1);

    const [steps, setStepDrafts] = useState<readonly StepDraft[]>(
        () => (workflow?.steps ?? [{kind: "power", action: "restart"} as const]).map(draftStep),
    );

    const [targets, setTargetList] = useState<readonly WorkflowTarget[]>(workflow?.targets ?? []);
    const client = useQueryClient();
    const announce = useToast();
    const gaps: readonly (string | undefined)[] = steps.map(({step}) => findGap(step));
    const incomplete: number = gaps.findIndex(gap => gap !== undefined);

    const mutation = useMutation({
        mutationFn: () => {
            const body = {
                name: name.trim(),
                description: description.trim(),
                enabled,
                batchSize,
                failureLimit,
                steps: steps.map(({step}) => step),
                targets: targets.map(({kind, id: targetId}) => ({kind, id: targetId})),
            };

            return workflow === undefined
                ? unwrap(api.POST("/workspaces/{workspaceId}/workflows", {
                    params: {path: {workspaceId: id}},
                    body: {...body, scopeId},
                }))
                : unwrap(api.PUT("/workspaces/{workspaceId}/workflows/{workflowId}", {
                    params: {path: {workspaceId: id, workflowId: workflow.id}},
                    body,
                }));
        },
        onSuccess: async saved => {
            announce(workflow === undefined ? `${saved.name} created` : "Workflow saved");

            onClose();

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
    });

    return (
        <Dialog
            open
            wide
            title={workflow === undefined ? "New workflow" : `Edit ${workflow.name}`}
            summary={workflow === undefined
                ? "A list of steps that you can run by hand or on a schedule. Creating it runs nothing."
                : "Runs that have already started keep the steps they started with."}
            onClose={onClose}
        >
            <Form
                action={workflow === undefined ? "Create workflow" : "Save workflow"}
                busy={mutation.isPending}
                blocked={name.trim() === "" || scopeId === "" || targets.length === 0 || incomplete !== -1}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Name">
                        {links => (
                            <Input
                                {...links}
                                autoFocus
                                maxLength={200}
                                placeholder="Nightly restart"
                                value={name}
                                onChange={event => setNameText(event.target.value)}
                            />
                        )}
                    </Field>
                    {workflow === undefined && (
                        <Field label="Managed in" hint="Operators there can run, edit, and delete the workflow.">
                            {links => (
                                <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                                    {managed.map(node => (
                                        <option key={node.scope.id} value={node.scope.id}>
                                            {describePath(node, workspaceName)}
                                        </option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                    )}
                </div>
                <Field label="Description (optional)">
                    {links => (
                        <Input
                            {...links}
                            maxLength={2000}
                            value={description}
                            onChange={event => setDescriptionText(event.target.value)}
                        />
                    )}
                </Field>
                <TargetFields targets={targets} onChange={setTargetList} />
                <StepFields steps={steps} onChange={setStepDrafts} />
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field
                        label="Instances at the same time"
                        hint="A step works through the instances in batches of this size."
                    >
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                required
                                min={1}
                                max={1000}
                                value={Number.isNaN(batchSize) ? "" : batchSize}
                                onChange={event => setBatchSize(event.target.valueAsNumber)}
                            />
                        )}
                    </Field>
                    <Field
                        label="Stop after this many failures"
                        hint="Counts failed instances after each batch. With 0, every instance is attempted."
                    >
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                required
                                min={0}
                                max={100000}
                                value={Number.isNaN(failureLimit) ? "" : failureLimit}
                                onChange={event => setFailureLimit(event.target.valueAsNumber)}
                            />
                        )}
                    </Field>
                </div>
                <Checkbox
                    label="Enabled"
                    note="While a workflow is paused, nobody can run it and its schedules start nothing."
                    checked={enabled}
                    onChange={setEnabledState}
                />
                {workflow !== undefined && (
                    <p className="text-ink-soft">
                        After you save, scheduled runs use your permissions, because you are then the author of these
                        steps.
                    </p>
                )}
                {(targets.length === 0 || incomplete !== -1) && (
                    <p role="status" className="text-note text-ink-mute">
                        {targets.length === 0
                            ? "Choose at least one place where it runs."
                            : `In step ${incomplete + 1}, ${gaps[incomplete] ?? ""}`}
                    </p>
                )}
            </Form>
        </Dialog>
    );
}
