import type {ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Field, Select} from "@/ui/field";

interface FieldProps {
    readonly value: string;
    readonly onChange: (scopeId: string) => void;
}

/** Chooses where a template belongs, which decides who can use it. */
export function ScopeField({value, onChange}: FieldProps): ReactElement {
    const {name, tree, can} = useWorkspace();

    const nodes: readonly ScopeNode[] = [...tree.nodes.values()].filter(({scope}) => scope.kind !== "application"
        && can("config.write", {scopeId: scope.id}));

    return (
        <Field label="Belongs to" hint="It can be used here and in everything inside.">
            {links => (
                <Select {...links} value={value} onChange={event => onChange(event.target.value)}>
                    <option value="" disabled>Choose a scope</option>
                    {nodes.map(node => (
                        <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                    ))}
                </Select>
            )}
        </Field>
    );
}

/** The scope that a new template belongs to unless somebody chooses another one. */
export function useInitial(): string {
    const {tree, can} = useWorkspace();
    const scopeId: string = tree.root?.scope.id ?? "";

    return can("config.write", {scopeId}) ? scopeId : "";
}

/** The places that a template reaches where the reader may create an application. */
export function useParents(scopeId: string): readonly ScopeNode[] {
    const {tree, can} = useWorkspace();

    return [...tree.nodes.values()].filter(node => node.scope.kind !== "application"
        && traceLineage(node).some(({scope}) => scope.id === scopeId)
        && can("scope.manage", {scopeId: node.scope.id})
        && can("config.write", {scopeId: node.scope.id}));
}
