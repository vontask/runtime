import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {labelPermission, PERMISSION_GROUPS, ROLES} from "@/features/settings/roles";
import {Button} from "@/ui/button";
import {Field, Select} from "@/ui/field";

import {EMPTY_FILTER, type FilterState} from "./access-filter";

interface Option {
    readonly value: string;
    readonly label: string;
}

interface FiltersProps {
    readonly value: FilterState;
    readonly self: boolean;
    readonly members: readonly Schema<"Member">[];
    readonly roles: readonly Schema<"RoleDefinition">[];
    readonly scopes: readonly {readonly scope: Schema<"Scope">}[];
    readonly instances: readonly Schema<"Instance">[];
    readonly environments: readonly {readonly id: string; readonly name: string}[];
    readonly onChange: (value: FilterState) => void;
}

/** Who, what, and where come first. The narrower filters stay folded away until somebody needs them. */
export function AccessFilters(props: FiltersProps): ReactElement {
    const {value, self, members, roles, scopes, instances, environments, onChange} = props;
    const changed: boolean = Object.values(value).some(item => item !== "");

    const places: readonly Option[] = scopes.map(({scope}) => ({
        value: scope.id,
        label: scope.kind === "root" ? "Whole workspace" : scope.path,
    }));

    const groups: readonly Option[] = places.filter((_, index) => scopes[index]?.scope.kind !== "application");

    function filter(field: keyof FilterState, label: string, any: string, options: readonly Option[]): ReactElement {
        return (
            <Field label={label}>
                {links => (
                    <Select
                        {...links}
                        value={value[field]}
                        onChange={event => onChange({...value, [field]: event.target.value})}
                    >
                        <option value="">{any}</option>
                        {options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    </Select>
                )}
            </Field>
        );
    }

    return (
        <div role="search" aria-label="Filter access">
            <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                {!self && filter("subjectId", "Person", "Anyone", members.map(({userId, name, email}) => ({
                    value: userId,
                    label: `${name} (${email})`,
                })))}
                {filter("scopeId", "Application or group", "Everywhere", places)}
                {filter("permission", "Can", "Do anything", [...new Set(
                    PERMISSION_GROUPS.flatMap(group => group.items.map(([key]) => key)),
                )].map(key => ({value: key, label: labelPermission(key)})))}
                {filter("role", "Role", "Any role", [
                    ...Object.entries(ROLES).map(([key, role]) => ({value: key, label: role.label})),
                    ...roles.map(role => ({value: role.name, label: role.name})),
                ])}
            </div>
            <details className="mt-3">
                <summary className="cursor-pointer text-ink-soft">More filters</summary>
                <div className="mt-3 grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                    {filter("instanceId", "Instance", "Every instance", instances.map(({id, name}) => ({
                        value: id,
                        label: name,
                    })))}
                    {filter("environmentId", "Environment", "All environments", environments.map(({id, name}) => ({
                        value: id,
                        label: name,
                    })))}
                    {filter("groupId", "Group", "Every group", groups)}
                    {filter("origin", "How access was given", "Any way", [
                        {value: "direct", label: "Directly"},
                        {value: "mapped", label: "Through an identity provider group"},
                    ])}
                </div>
            </details>
            {changed && <Button small className="mt-3" onClick={() => onChange(EMPTY_FILTER)}>Clear filters</Button>}
        </div>
    );
}
