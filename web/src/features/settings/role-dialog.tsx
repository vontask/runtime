import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Permission} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {principalQuery, rolesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input} from "@/ui/field";

import {labelPermission, PERMISSION_GROUPS} from "./roles";

type Definition = Schema<"RoleDefinition">;

interface DialogProps {
    /** The role to change. Omit it to create one. */
    readonly role?: Definition;
    readonly onClose: () => void;
}

/** Permissions the role already has for work that this dashboard does not offer, which an edit must not drop. */
function listOthers(role: Definition | undefined): readonly Permission[] {
    const offered: ReadonlySet<Permission> = new Set(PERMISSION_GROUPS.flatMap(({items}) => items.map(([key]) => key)));

    return role?.permissions.filter(permission => !offered.has(permission)) ?? [];
}

export function RoleDialog({role, onClose}: DialogProps): ReactElement {
    const {id, can} = useWorkspace();
    const [name, setRoleName] = useState(role?.name ?? "");
    const [description, setRoleDescription] = useState(role?.description ?? "");
    const [chosen, setChosenPermissions] = useState<ReadonlySet<Permission>>(() => new Set(role?.permissions));
    const client = useQueryClient();
    const roles = useQuery(rolesQuery(id));
    const others: readonly Permission[] = listOthers(role);
    const permissions: Permission[] = [...chosen];
    const before: ReadonlySet<Permission> = new Set(role?.permissions);
    const altered: boolean = before.size !== chosen.size || permissions.some(permission => !before.has(permission));

    const update: Schema<"RoleUpdate"> = {
        version: role?.version ?? 0,
        name: name.trim(),
        description: description.trim(),
        ...(altered ? {permissions} : {}),
    };

    const mutation = useMutation({
        mutationFn: () => role?.id === undefined
            ? unwrap(api.POST("/workspaces/{workspaceId}/roles", {
                params: {path: {workspaceId: id}},
                body: {name: name.trim(), description: description.trim(), permissions},
            }))
            : unwrap(api.PATCH("/workspaces/{workspaceId}/roles/{roleId}", {
                params: {path: {workspaceId: id, roleId: role.id}},
                body: update,
            })),
        onSuccess: async () => {
            onClose();

            await Promise.all([
                client.invalidateQueries({queryKey: [id, "role"]}),
                client.invalidateQueries({queryKey: [id, "grant"]}),
                client.invalidateQueries({queryKey: principalQuery.queryKey}),
            ]);
        },
    });

    if (needsApproval(mutation.error) && role?.id !== undefined) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "role.update", resourceId: role.id, role: update}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    function toggle(permission: Permission, included: boolean): void {
        setChosenPermissions(previous => {
            const next = new Set(previous);

            if (included) {
                next.add(permission);
            } else {
                next.delete(permission);
            }

            return next;
        });
    }

    return (
        <Dialog
            open
            wide
            title={role === undefined ? "New role" : `Edit ${role.name}`}
            summary="You can include only permissions that you hold on the whole workspace."
            onClose={onClose}
        >
            <Form
                action={role === undefined ? "Create role" : "Save role"}
                busy={mutation.isPending}
                blocked={name.trim() === "" || chosen.size === 0}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Name">
                        {links => (
                            <Input
                                {...links}
                                autoFocus
                                maxLength={100}
                                value={name}
                                onChange={event => setRoleName(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Description (optional)">
                        {links => (
                            <Input
                                {...links}
                                maxLength={500}
                                value={description}
                                onChange={event => setRoleDescription(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
                <div className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
                    {PERMISSION_GROUPS.map(({label, items}) => (
                        <fieldset key={label} className="min-w-0">
                            <legend className="mb-1 font-medium">{label}</legend>
                            {items.map(([permission, text]) => (
                                <div key={permission}>
                                    <Checkbox
                                        label={text}
                                        checked={chosen.has(permission)}
                                        disabled={!can(permission) && !chosen.has(permission)}
                                        onChange={included => toggle(permission, included)}
                                    />
                                    {chosen.has(permission) && roles.data?.warnings?.map(item => (
                                        item.permission === permission && (
                                            <p key={permission} className="mb-2 ml-6 text-note text-ink-soft">
                                                {item.message}
                                            </p>
                                        )
                                    ))}
                                </div>
                            ))}
                        </fieldset>
                    ))}
                </div>
                {others.length > 0 && (
                    <p className="text-note text-ink-mute">
                        Also includes {others.map(labelPermission).join(", ")}, which the CLI and the API can change.
                    </p>
                )}
            </Form>
        </Dialog>
    );
}
