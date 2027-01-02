import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {labelPermission, PERMISSION_GROUPS, ROLES} from "@/features/settings/roles";
import {Button} from "@/ui/button";
import {Select} from "@/ui/field";
import {SearchField} from "@/ui/toolbar";

import {EMPTY_FILTER, type FilterState} from "./access-filter";
import {usePlaceName} from "./place-name";

interface Option {
    readonly value: string;
    readonly label: string;
}

interface FiltersProps {
    readonly value: FilterState;
    readonly self: boolean;
    readonly search: string;
    readonly onSearch: (search: string) => void;
    readonly members: readonly Schema<"Member">[];
    readonly roles: readonly Schema<"RoleDefinition">[];
    readonly scopes: readonly {readonly scope: Schema<"Scope">}[];
    readonly instances: readonly Schema<"Instance">[];
    readonly environments: readonly {readonly id: string; readonly name: string}[];
    readonly onChange: (value: FilterState) => void;
}

/** Who, what, and where come first. The narrower filters stay folded away until somebody needs them. */
export function AccessFilters(props: FiltersProps): ReactElement {
    const {value, self, search, members, roles, scopes, instances, environments, onChange, onSearch} = props;
    const [open, setMoreOpen] = useState(false);
    const placeName = usePlaceName();
    const changed: boolean = Object.values(value).some(item => item !== "");

    const places: readonly Option[] = scopes.map(({scope}) => ({
        value: scope.id,
        label: placeName(scope.id, scope.path),
    }));

    const groups: readonly Option[] = places.filter((_, index) => scopes[index]?.scope.kind !== "application");

    function filter(field: keyof FilterState, label: string, any: string, options: readonly Option[]): ReactElement {
        return (
            <Select
                aria-label={label}
                className="w-48 max-sm:w-full"
                value={value[field]}
                onChange={event => onChange({...value, [field]: event.target.value})}
            >
                <option value="">{any}</option>
                {options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </Select>
        );
    }

    return (
        <div role="search" aria-label="Filter access" className="mb-3">
            <div className="flex flex-wrap items-center gap-2">
                <SearchField
                    label="Find a person or place"
                    placeholder="Person or place"
                    className="w-60 max-sm:w-full"
                    value={search}
                    onChange={onSearch}
                />
                <div className={`flex flex-wrap gap-2 max-sm:w-full ${open ? "" : "max-sm:hidden"}`}>
                    {!self && filter("subjectId", "Person", "Anyone", members.map(({userId, name, email}) => ({
                        value: userId,
                        label: `${name} (${email})`,
                    })))}
                    {filter("scopeId", "Application or group", "Everywhere", places)}
                    {filter("role", "Role", "Any role", [
                        ...Object.entries(ROLES).map(([key, role]) => ({value: key, label: role.label})),
                        ...roles.map(role => ({value: role.name, label: role.name})),
                    ])}
                </div>
                <Button aria-expanded={open} onClick={() => setMoreOpen(!open)}>More filters</Button>
                {changed && <Button tone="quiet" onClick={() => onChange(EMPTY_FILTER)}>Clear filters</Button>}
            </div>
            {open && (
                <div className="mt-2 flex flex-wrap gap-2">
                    {filter("permission", "Can", "Do anything", [...new Set(
                        PERMISSION_GROUPS.flatMap(group => group.items.map(([key]) => key)),
                    )].map(key => ({value: key, label: labelPermission(key)})))}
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
            )}
        </div>
    );
}
