import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {rolesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Field, Select} from "@/ui/field";

import {labelPermission, nameRole, ROLES} from "./roles";

type Role = keyof typeof ROLES;

type Definition = Schema<"RoleDefinition">;

/** The role part of a grant or mapping. A built-in role goes by name, and a custom one by ID. */
export interface RoleChoice {
    readonly role: Schema<"Role">;
    readonly roleId?: string;
}

export function readRole(chosen: string): RoleChoice {
    return chosen in ROLES ? {role: chosen as Role} : {role: "custom", roleId: chosen};
}

/** Names a chosen role within a sentence. */
export function useRoleName(chosen: string): string {
    const {id} = useWorkspace();
    const {data} = useQuery(rolesQuery(id));

    return nameRole(readRole(chosen).role, data?.items.find(item => item.id === chosen)?.name);
}

interface FieldProps {
    readonly value: string;
    readonly onChange: (value: string) => void;
}

export function RoleField({value, onChange}: FieldProps): ReactElement {
    const {id} = useWorkspace();
    const roles = useQuery(rolesQuery(id));
    const custom: readonly Definition[] = roles.data?.items.filter(item => item.role === "custom") ?? [];
    const definition: Definition | undefined = roles.data?.items.find(item => (item.id ?? item.role) === value);

    const detail: string | undefined = definition?.permissions.map(labelPermission).join(", ")
        ?? ROLES[value as Role]?.detail;

    return (
        <Field label="Role" hint={[detail, ...definition?.warnings?.map(item => item.message) ?? []].join(" ")}>
            {links => (
                <Select {...links} value={value} onChange={event => onChange(event.target.value)}>
                    {Object.entries(ROLES).map(([key, {label}]) => <option key={key} value={key}>{label}</option>)}
                    {custom.length > 0 && (
                        <optgroup label="Custom roles">
                            {custom.map(({id: key, name}) => <option key={key} value={key}>{name}</option>)}
                        </optgroup>
                    )}
                </Select>
            )}
        </Field>
    );
}
