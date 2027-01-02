import type {ReactElement} from "react";

import {traceLineage, type Permission, type ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {Field, Select} from "@/ui/field";

/** A scope, optionally limited to one environment. */
export interface PlaceValue {
    readonly scopeId: string;
    readonly environmentId: string | undefined;
}

interface PlaceProps {
    readonly value: PlaceValue;
    /** Only places where the viewer holds this permission are offered. */
    readonly permission: Permission;
    readonly hint: string;
    readonly onChange: (value: PlaceValue) => void;
}

/** Names a scope by its position, because two groups can hold applications with the same name. */
export function describePath(node: ScopeNode, workspace: string): string {
    const names: readonly string[] = traceLineage(node).slice(1).map(ancestor => ancestor.scope.name);

    return names.length === 0 ? `All of ${workspace}` : names.join(" / ");
}

export function PlaceField({value, permission, hint, onChange}: PlaceProps): ReactElement {
    const {name, tree, environments, can} = useWorkspace();
    const {scopeId, environmentId} = value;

    const scopes: readonly ScopeNode[] = [...tree.nodes.values()].filter(node => {
        const place = {scopeId: node.scope.id};

        return can(permission, place) || environments.some(item => can(permission, {...place, environmentId: item.id}));
    });

    return (
        <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Application or group" hint={hint}>
                {links => (
                    <Select
                        {...links}
                        value={scopeId}
                        onChange={event => onChange({scopeId: event.target.value, environmentId: undefined})}
                    >
                        <option value="" disabled>Choose one</option>
                        {scopes.map(node => (
                            <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                        ))}
                    </Select>
                )}
            </Field>
            <Field label="Environment">
                {links => (
                    <Select
                        {...links}
                        value={environmentId ?? ""}
                        onChange={event => onChange({scopeId, environmentId: event.target.value || undefined})}
                    >
                        <option value="" disabled={scopeId !== "" && !can(permission, {scopeId})}>
                            All environments
                        </option>
                        {environments.map(item => (
                            <option
                                key={item.id}
                                value={item.id}
                                disabled={!can(permission, {scopeId, environmentId: item.id})}
                            >
                                {item.name}
                            </option>
                        ))}
                    </Select>
                )}
            </Field>
        </div>
    );
}
