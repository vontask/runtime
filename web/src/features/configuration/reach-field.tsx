import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {Checkbox, Choice} from "@/ui/field";

import type {Reach} from "./layers";

type Mode = "all" | "include" | "exclude";

function readMode({include, exclude}: Reach): Mode {
    if (include.length > 0) {
        return "include";
    }

    return exclude.length > 0 ? "exclude" : "all";
}

function listDescendants(node: ScopeNode): readonly ScopeNode[] {
    return node.children.flatMap(child => [child, ...listDescendants(child)]);
}

interface FieldProps {
    readonly node: ScopeNode;
    readonly value: Reach;
    readonly onChange: (reach: Reach) => void;
}

/** Chooses which descendants a shared entry reaches and whether they may override it. */
export function ReachField({node, value, onChange}: FieldProps): ReactElement {
    const [mode, setReachMode] = useState<Mode>(() => readMode(value));
    const chosen: readonly string[] = mode === "include" ? value.include : value.exclude;
    const descendants: readonly ScopeNode[] = listDescendants(node);

    function apply(next: Mode, ids: readonly string[]): void {
        setReachMode(next);

        onChange({
            mandatory: value.mandatory,
            include: next === "include" ? ids : [],
            exclude: next === "exclude" ? ids : [],
            incomplete: next !== "all" && ids.length === 0,
        });
    }

    return (
        <div className="grid gap-3">
            {descendants.length > 0 && (
                <div className="grid justify-items-start gap-2">
                    <Choice
                        label="Reaches"
                        value={mode}
                        options={[
                            {value: "all", label: "Everything inside"},
                            {value: "include", label: "Only some"},
                            {value: "exclude", label: "All except"},
                        ]}
                        onChange={next => apply(next, next === "all" ? [] : chosen)}
                    />
                    {mode !== "all" && (
                        <div className="max-h-52 w-full max-w-md overflow-y-auto rounded-sm bg-sunk px-3 py-2">
                            {descendants.map(({scope, depth}) => (
                                <div key={scope.id} style={{paddingLeft: `${(depth - node.depth - 1) * 18}px`}}>
                                    <Checkbox
                                        label={scope.name}
                                        checked={chosen.includes(scope.id)}
                                        onChange={checked => apply(mode, checked
                                            ? [...chosen, scope.id]
                                            : chosen.filter(id => id !== scope.id))}
                                    />
                                </div>
                            ))}
                        </div>
                    )}
                </div>
            )}
            <Checkbox
                label="Mandatory"
                note="Groups and applications inside cannot replace, patch, or exclude it."
                checked={value.mandatory}
                onChange={mandatory => onChange({...value, mandatory})}
            />
        </div>
    );
}
