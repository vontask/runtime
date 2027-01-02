import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {releaseQuery, releasesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Field, Input, Select} from "@/ui/field";
import {formatExact} from "@/ui/moment";

import {createStep, draftStep, type StepDraft} from "./step-draft";
import {POWER_ACTIONS, STEP_KINDS} from "./workflow-text";

type WorkflowStep = Schema<"WorkflowStep">;
type StepKind = Schema<"WorkflowStepKind">;
type PowerAction = Schema<"WorkflowPowerAction">;

const DEFAULT_LIMIT = 300;
const STEP_LIMIT = 50;
const KINDS = Object.keys(STEP_KINDS) as readonly StepKind[];
const ACTIONS = Object.keys(POWER_ACTIONS) as readonly PowerAction[];

interface StepsProps {
    readonly steps: readonly StepDraft[];
    readonly onChange: (steps: readonly StepDraft[]) => void;
}

/** The steps of a workflow in the order in which they run. */
export function StepFields({steps, onChange}: StepsProps): ReactElement {
    function replaceStep(index: number, step: WorkflowStep): void {
        onChange(steps.map((draft, position) => position === index ? {...draft, step} : draft));
    }

    function moveStep(index: number, offset: number): void {
        const moved: StepDraft[] = [...steps];
        const [draft] = moved.splice(index, 1);

        if (draft === undefined) {
            return;
        }

        moved.splice(index + offset, 0, draft);

        onChange(moved);
    }

    return (
        <fieldset className="min-w-0">
            <legend className="font-medium">Steps</legend>
            <p className="mb-2 text-note text-ink-mute">
                They run in this order. A step starts once the one before it has finished on every instance.
            </p>
            <ol className="border-t border-edge">
                {steps.map(({key, step}, index) => (
                    <li
                        key={key}
                        className="grid grid-cols-[minmax(0,1fr)] gap-3 border-b border-rule py-3 sm:grid-cols-[minmax(0,1fr)_auto]"
                    >
                        <StepEditor
                            position={index + 1}
                            step={step}
                            onChange={next => replaceStep(index, next)}
                        />
                        <div className="flex items-start gap-1">
                            <Button
                                small
                                tone="quiet"
                                icon="up"
                                aria-label={`Move step ${index + 1} up`}
                                disabled={index === 0}
                                onClick={() => moveStep(index, -1)}
                            />
                            <Button
                                small
                                tone="quiet"
                                icon="down"
                                aria-label={`Move step ${index + 1} down`}
                                disabled={index === steps.length - 1}
                                onClick={() => moveStep(index, 1)}
                            />
                            <Button
                                small
                                tone="quiet"
                                icon="remove"
                                aria-label={`Remove step ${index + 1}`}
                                disabled={steps.length === 1}
                                onClick={() => onChange(steps.filter(draft => draft.key !== key))}
                            />
                        </div>
                    </li>
                ))}
            </ol>
            <Button
                small
                icon="add"
                className="mt-2"
                disabled={steps.length >= STEP_LIMIT}
                onClick={() => onChange([...steps, draftStep(createStep("power"))])}
            >
                Add step
            </Button>
        </fieldset>
    );
}

interface EditorProps {
    readonly position: number;
    readonly step: WorkflowStep;
    readonly onChange: (step: WorkflowStep) => void;
}

function showNumber(value: number): number | string {
    return Number.isNaN(value) ? "" : value;
}

function StepEditor({position, step, onChange}: EditorProps): ReactElement {
    const {kind, timeoutSeconds = DEFAULT_LIMIT, retries = 0} = step;

    function changeRelease(releaseId: string | undefined): void {
        onChange({kind, timeoutSeconds, retries, ...(releaseId === undefined ? {} : {releaseId})});
    }

    return (
        <div className="grid min-w-0 gap-3">
            <div className="grid gap-3 sm:grid-cols-2">
                <Field label={`Step ${position}`}>
                    {links => (
                        <Select
                            {...links}
                            value={kind}
                            onChange={event => onChange(createStep(event.target.value as StepKind))}
                        >
                            {KINDS.map(value => <option key={value} value={value}>{STEP_KINDS[value]}</option>)}
                        </Select>
                    )}
                </Field>
                <StepDetail step={step} onChange={onChange} />
            </div>
            {kind === "deploy" && (
                <ReleaseFields releaseId={step.releaseId} onChange={changeRelease} />
            )}
            {kind !== "wait" && (
                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Time limit in seconds" hint="For each attempt on each instance.">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                required
                                min={1}
                                max={86400}
                                value={showNumber(timeoutSeconds)}
                                onChange={event => onChange({...step, timeoutSeconds: event.target.valueAsNumber})}
                            />
                        )}
                    </Field>
                    <Field label="Further attempts" hint="After a failure that may pass, such as a time limit.">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                required
                                min={0}
                                max={10}
                                value={showNumber(retries)}
                                onChange={event => onChange({...step, retries: event.target.valueAsNumber})}
                            />
                        )}
                    </Field>
                </div>
            )}
        </div>
    );
}

interface DetailProps {
    readonly step: WorkflowStep;
    readonly onChange: (step: WorkflowStep) => void;
}

function StepDetail({step, onChange}: DetailProps): ReactElement | null {
    switch (step.kind) {
        case "power":
            return (
                <Field label="Action">
                    {links => (
                        <Select
                            {...links}
                            value={step.action}
                            onChange={event => onChange({...step, action: event.target.value as PowerAction})}
                        >
                            {ACTIONS.map(value => <option key={value} value={value}>{POWER_ACTIONS[value]}</option>)}
                        </Select>
                    )}
                </Field>
            );
        case "command":
            return (
                <Field label="Command" hint="One line, as you would type it in the console.">
                    {links => (
                        <Input
                            {...links}
                            code
                            maxLength={4096}
                            placeholder="save-all"
                            value={step.command ?? ""}
                            onChange={event => onChange({...step, command: event.target.value})}
                        />
                    )}
                </Field>
            );
        case "backup":
            return (
                <Field label="Label (optional)">
                    {links => (
                        <Input
                            {...links}
                            maxLength={200}
                            placeholder="Before the update"
                            value={step.label ?? ""}
                            onChange={event => onChange({...step, label: event.target.value})}
                        />
                    )}
                </Field>
            );
        case "wait":
            return (
                <Field label="Seconds">
                    {links => (
                        <Input
                            {...links}
                            type="number"
                            required
                            min={1}
                            max={86400}
                            value={showNumber(step.seconds ?? NaN)}
                            onChange={event => {
                                const seconds: number = event.target.valueAsNumber;
                                // A wait fails once it exceeds its own time limit, so the limit has to follow.
                                const limit: number = Math.max(step.timeoutSeconds ?? DEFAULT_LIMIT, seconds || 1);

                                onChange({...step, seconds, timeoutSeconds: limit});
                            }}
                        />
                    )}
                </Field>
            );
        case "deploy":
            return null;
    }
}

interface ReleaseProps {
    readonly releaseId: string | undefined;
    readonly onChange: (releaseId: string | undefined) => void;
}

interface ReleasePlace {
    readonly applicationId: string;
    readonly environmentId: string;
}

/** A release belongs to one application and environment, so those are chosen first. */
function ReleaseFields({releaseId, onChange}: ReleaseProps): ReactElement {
    const {id, name, tree, environments} = useWorkspace();
    const [place, setReleasePlace] = useState<ReleasePlace>();
    const {data: chosen} = useQuery({...releaseQuery(id, releaseId ?? ""), enabled: releaseId !== undefined});
    const {applicationId = "", environmentId = ""} = place ?? chosen ?? {};
    const located: boolean = applicationId !== "" && environmentId !== "";
    const releases = useInfiniteQuery({...releasesQuery(id, {applicationId, environmentId}), enabled: located});
    const listed = releases.data?.pages.flatMap(page => page.items) ?? [];
    const nodes: readonly ScopeNode[] = [...tree.nodes.values()];
    const applications: readonly ScopeNode[] = nodes.filter(node => node.scope.kind === "application");
    // An older release may lie beyond the first page.
    const older: boolean = chosen !== undefined && !listed.some(release => release.id === chosen.id);

    function choosePlace(next: ReleasePlace): void {
        setReleasePlace(next);

        onChange(undefined);
    }

    return (
        <div className="grid gap-3 sm:grid-cols-3">
            <Field label="Application">
                {links => (
                    <Select
                        {...links}
                        value={applicationId}
                        onChange={event => choosePlace({applicationId: event.target.value, environmentId})}
                    >
                        <option value="" disabled>Choose an application</option>
                        {applications.map(node => (
                            <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                        ))}
                    </Select>
                )}
            </Field>
            <Field label="Environment">
                {links => (
                    <Select
                        {...links}
                        value={environmentId}
                        onChange={event => choosePlace({applicationId, environmentId: event.target.value})}
                    >
                        <option value="" disabled>Choose an environment</option>
                        {environments.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                    </Select>
                )}
            </Field>
            <Field
                label="Release"
                error={releases.error?.message}
                hint={located && releases.isSuccess && listed.length === 0
                    ? "Nothing has been built for this application and environment yet."
                    : undefined}
            >
                {links => (
                    <Select
                        {...links}
                        value={releaseId ?? ""}
                        disabled={!located || releases.isPending}
                        onChange={event => onChange(event.target.value)}
                    >
                        <option value="" disabled>Choose a release</option>
                        {older && chosen !== undefined && (
                            <option value={chosen.id}>{`Revision ${chosen.revision}`}</option>
                        )}
                        {listed.map(release => (
                            <option key={release.id} value={release.id}>
                                {`Revision ${release.revision}, built ${formatExact(release.createdAt)}`}
                            </option>
                        ))}
                    </Select>
                )}
            </Field>
        </div>
    );
}
