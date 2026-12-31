import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {rolesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {RoleDialog} from "./role-dialog";
import {labelPermission, ROLES} from "./roles";

type Definition = Schema<"RoleDefinition">;

export function RolePanel(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(rolesQuery(id));
    const [creating, setCreatorOpen] = useState(false);
    const [edited, setEditedRole] = useState<Definition>();
    const [removed, setRemovedRole] = useState<Definition>();
    const manageable: boolean = can("access.manage");

    if (error !== null) {
        return <Failure error={error} subject="roles" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    const custom: readonly Definition[] = data.items.filter(({role}) => role === "custom");

    return (
        <>
            <Section
                title="Custom roles"
                note="A role with exactly the permissions you choose. Changing one changes everyone who holds it."
                actions={manageable && (
                    <Button tone="primary" icon="add" onClick={() => setCreatorOpen(true)}>New role</Button>
                )}
            >
                {custom.length === 0
                    ? (
                        <p className="border-t border-edge py-3.5 text-ink-soft">
                            None yet. The built-in roles cover most teams.
                        </p>
                    )
                    : (
                        <ul className="border-t border-edge">
                            {custom.map(role => (
                                <li
                                    key={role.id}
                                    className="grid gap-x-8 gap-y-2 border-b border-rule py-3.5 lg:grid-cols-[16rem_minmax(0,1fr)_auto]"
                                >
                                    <div className="min-w-0">
                                        <p className="font-semibold break-words">{role.name}</p>
                                        {role.description !== undefined && role.description !== "" && (
                                            <p className="text-note break-words text-ink-mute">{role.description}</p>
                                        )}
                                    </div>
                                    <div>
                                        <p className="text-ink-soft">{role.permissions.map(labelPermission).join(", ")}</p>
                                        {role.warnings?.map(({permission, message}) => (
                                            <p key={permission} className="text-note">{message}</p>
                                        ))}
                                    </div>
                                    {manageable && (
                                        <div className="flex items-start gap-1">
                                            <Button
                                                small
                                                aria-label={`Edit ${role.name}`}
                                                onClick={() => setEditedRole(role)}
                                            >
                                                Edit
                                            </Button>
                                            <Button
                                                small
                                                tone="quiet"
                                                icon="remove"
                                                aria-label={`Delete ${role.name}`}
                                                onClick={() => setRemovedRole(role)}
                                            />
                                        </div>
                                    )}
                                </li>
                            ))}
                        </ul>
                    )}
            </Section>
            <Section title="Built-in roles">
                <dl className="border-t border-edge">
                    {Object.entries(ROLES).map(([key, {label, detail}]) => (
                        <div
                            key={label}
                            className="grid gap-x-8 gap-y-1 border-b border-rule py-3.5 lg:grid-cols-[16rem_minmax(0,1fr)]"
                        >
                            <dt className="font-semibold">{label}</dt>
                            <dd className="text-ink-soft">
                                {detail}
                                {data.items.find(item => item.role === key)?.warnings?.map(({permission, message}) => (
                                    <p key={permission} className="text-note">{message}</p>
                                ))}
                            </dd>
                        </div>
                    ))}
                </dl>
            </Section>
            {creating && <RoleDialog onClose={() => setCreatorOpen(false)} />}
            {edited !== undefined && <RoleDialog role={edited} onClose={() => setEditedRole(undefined)} />}
            {removed !== undefined && <RemovalDialog role={removed} onClose={() => setRemovedRole(undefined)} />}
        </>
    );
}

interface RemovalProps {
    readonly role: Definition;
    readonly onClose: () => void;
}

function RemovalDialog({role, onClose}: RemovalProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/roles/{roleId}", {
            params: {path: {workspaceId: id, roleId: role.id ?? ""}},
        })),
        onSuccess: async () => {
            announce(`${role.name} deleted`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "role"]});
        },
    });

    return (
        <Dialog open title={`Delete ${role.name}?`} onClose={onClose}>
            <Form
                action="Delete"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>This works only while nobody holds the role. It cannot be undone.</p>
            </Form>
        </Dialog>
    );
}
