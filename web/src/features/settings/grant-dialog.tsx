import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {rolesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {PlaceField, type PlaceValue} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";

import {labelPermission, ROLES} from "./roles";

type Role = keyof typeof ROLES;

export type GrantSubject = Schema<"Subject">;

interface DialogProps {
    readonly subject: GrantSubject;
    readonly onClose: () => void;
}

export function GrantDialog({subject, onClose}: DialogProps): ReactElement {
    const {id, tree, can} = useWorkspace();
    const roles = useQuery(rolesQuery(id));

    /** A built-in role by name, or a custom one by ID. */
    const [chosen, setGrantRole] = useState("viewer");

    const [place, setGrantPlace] = useState<PlaceValue>({
        scopeId: can("access.manage") ? tree.root?.scope.id ?? "" : "",
        environmentId: undefined,
    });

    const client = useQueryClient();
    const custom: readonly Schema<"RoleDefinition">[] = roles.data?.items.filter(item => item.role === "custom") ?? [];
    const definition: Schema<"RoleDefinition"> | undefined = custom.find(item => item.id === chosen);

    const grant: Schema<"GrantCreate"> = {
        subjectKind: subject.kind,
        subjectId: subject.id,
        ...(definition?.id === undefined ? {role: chosen as Role} : {role: "custom", roleId: definition.id}),
        scopeId: place.scopeId,
        ...(place.environmentId === undefined ? {} : {environmentId: place.environmentId}),
    };

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/grants", {
            params: {path: {workspaceId: id}},
            body: grant,
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "grant"]});

            onClose();
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "grant.create", grant}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Grant access to ${subject.name}`} onClose={onClose}>
            <Form
                action="Grant access"
                busy={mutation.isPending}
                blocked={place.scopeId === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field
                    label="Role"
                    hint={definition?.permissions.map(labelPermission).join(", ") ?? ROLES[chosen as Role].detail}
                >
                    {links => (
                        <Select {...links} value={chosen} onChange={event => setGrantRole(event.target.value)}>
                            {Object.entries(ROLES).map(([key, {label}]) => (
                                <option key={key} value={key}>{label}</option>
                            ))}
                            {custom.length > 0 && (
                                <optgroup label="Custom roles">
                                    {custom.map(({id: key, name}) => <option key={key} value={key}>{name}</option>)}
                                </optgroup>
                            )}
                        </Select>
                    )}
                </Field>
                <PlaceField
                    value={place}
                    permission="access.manage"
                    hint="Covers everything below it."
                    onChange={setGrantPlace}
                />
            </Form>
        </Dialog>
    );
}
