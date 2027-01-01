import {useEffect, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Input, Select} from "@/ui/field";
import {useSettled} from "@/ui/settled";

import {useAddress} from "./address";

interface ScopeProps {
    readonly value: string | undefined;
    readonly onChange: (scopeId: string | undefined) => void;
}

/** Limits a list of the whole workspace to one group or application. */
export function ScopeSelect({value, onChange}: ScopeProps): ReactElement {
    const {name, tree} = useWorkspace();

    const scopes: readonly ScopeNode[] = [...tree.nodes.values()].filter(({scope}) => scope.kind !== "root");

    return (
        <Select
            aria-label="Group or application"
            className="sm:max-w-60"
            value={value ?? ""}
            onChange={event => onChange(event.target.value || undefined)}
        >
            <option value="">Every application</option>
            {scopes.map(node => (
                <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
            ))}
        </Select>
    );
}

interface PathProps {
    readonly value: string | undefined;
    readonly onChange: (path: string | undefined) => void;
}

/** Follows what somebody types once they pause, so that the address and the list do not change with every key. */
export function PathSearch({value = "", onChange}: PathProps): ReactElement {
    const [text, setSearchText] = useState(value);
    const settled: string = useSettled(text.trim());

    useEffect(() => {
        if (settled !== value) {
            onChange(settled === "" ? undefined : settled);
        }

        // Only a pause in typing is a reason to search. A change of the address on its own is not.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [settled]);

    return (
        <Input
            code
            type="search"
            aria-label="Find a path"
            placeholder="Path"
            className="sm:max-w-56"
            value={text}
            onChange={event => setSearchText(event.target.value)}
        />
    );
}

interface BarProps {
    /** Offers the scopes of the workspace, for a list that no page limits already. */
    readonly general: boolean;
    readonly children: ReactNode;
}

export function FilterBar({general, children}: BarProps): ReactElement {
    const [{scope, search}, updateAddress] = useAddress();

    return (
        <div className="mb-3 flex flex-wrap items-center gap-2">
            {children}
            <div className="flex w-full flex-wrap gap-2 sm:w-auto sm:flex-nowrap">
                {general && <ScopeSelect value={scope} onChange={value => updateAddress({scope: value})} />}
                <PathSearch value={search} onChange={value => updateAddress({search: value})} />
            </div>
        </div>
    );
}
