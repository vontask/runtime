import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {instancesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Field, Select} from "@/ui/field";

type WorkflowTarget = Schema<"WorkflowTarget">;

const TARGET_LIMIT = 100;

interface TargetsProps {
    readonly targets: readonly WorkflowTarget[];
    readonly onChange: (targets: readonly WorkflowTarget[]) => void;
}

/** Chooses which instances a workflow runs on, as whole applications and groups or one by one. */
export function TargetFields({targets, onChange}: TargetsProps): ReactElement {
    const {id, name, tree, holds} = useWorkspace();
    const instances = useQuery({...instancesQuery(id), enabled: holds("instance.read")});
    const chosen: ReadonlySet<string> = new Set(targets.map(target => target.id));
    const scopes: readonly ScopeNode[] = [...tree.nodes.values()].filter(node => !chosen.has(node.scope.id));
    const others: readonly Schema<"Instance">[] = (instances.data ?? []).filter(item => !chosen.has(item.id));
    const full: boolean = targets.length >= TARGET_LIMIT;

    function nameTarget({kind, id: targetId, name: known}: WorkflowTarget): string {
        const node: ScopeNode | undefined = tree.nodes.get(targetId);

        if (kind === "scope" && node !== undefined) {
            return describePath(node, name);
        }

        return instances.data?.find(item => item.id === targetId)?.name ?? known ?? "Removed or not visible";
    }

    return (
        <fieldset className="min-w-0">
            <legend className="font-medium">Runs on</legend>
            <p className="mb-2 text-note text-ink-mute">
                A group or application stands for all of its instances at the time of each run, including ones that are
                added later.
            </p>
            {targets.length > 0 && (
                <ul className="mb-3 border-t border-edge">
                    {targets.map(target => (
                        <li
                            key={target.id}
                            className="flex items-center justify-between gap-3 border-b border-rule py-1"
                        >
                            <span className="min-w-0 break-words">
                                {nameTarget(target)}
                                {target.kind === "instance" && <span className="ml-2 text-ink-mute">Instance</span>}
                            </span>
                            <Button
                                small
                                tone="quiet"
                                icon="remove"
                                aria-label={`Remove ${nameTarget(target)}`}
                                onClick={() => onChange(targets.filter(item => item.id !== target.id))}
                            />
                        </li>
                    ))}
                </ul>
            )}
            <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Add a group or application">
                    {links => (
                        <Select
                            {...links}
                            value=""
                            disabled={full}
                            onChange={event => onChange([...targets, {kind: "scope", id: event.target.value}])}
                        >
                            <option value="" disabled>Choose where it runs</option>
                            {scopes.map(node => (
                                <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Add one instance" error={instances.error?.message}>
                    {links => (
                        <Select
                            {...links}
                            value=""
                            disabled={full || others.length === 0}
                            onChange={event => onChange([...targets, {kind: "instance", id: event.target.value}])}
                        >
                            <option value="" disabled>Choose an instance</option>
                            {others.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                        </Select>
                    )}
                </Field>
            </div>
        </fieldset>
    );
}
