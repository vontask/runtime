import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {rolesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {DataTable} from "@/ui/data-table";
import {Dialog, Form} from "@/ui/dialog";
import {Icon} from "@/ui/icon";
import {Item} from "@/ui/menu";
import {Failure, Pending} from "@/ui/notice";
import {PageActions, Section} from "@/ui/page";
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
            <PageActions>
                {manageable && (
                    <Button tone="primary" icon="add" onClick={() => setCreatorOpen(true)}>New role</Button>
                )}
            </PageActions>
            <Section
                title="Custom roles"
                note="A role with exactly the permissions you choose. Changing one changes everyone who holds it."
            >
                {custom.length === 0
                    ? (
                        <p className="border-t border-edge py-3.5 text-ink-soft">
                            None yet. The built-in roles cover most teams.
                        </p>
                    )
                    : (
                        <DataTable
                            label="Custom roles"
                            rows={custom}
                            identify={role => role.id ?? role.name}
                            describe={role => role.name}
                            order="role"
                            columns={[
                                {
                                    key: "role",
                                    label: "Role",
                                    sort: role => role.name,
                                    render: role => (
                                        <>
                                            <span className="font-medium break-words">{role.name}</span>
                                            <span className="block text-note break-words text-ink-mute">
                                                {role.description}
                                            </span>
                                        </>
                                    ),
                                },
                                {
                                    key: "allows",
                                    label: "Allows",
                                    render: role => (
                                        <>
                                            <details className="group">
                                                <summary className="flex cursor-pointer list-none items-center gap-1 [&::-webkit-details-marker]:hidden">
                                                    <Icon
                                                        name="down"
                                                        size={12}
                                                        className="-rotate-90 text-ink-mute group-open:rotate-0"
                                                    />
                                                    {countNoun(role.permissions.length, "permission")}
                                                </summary>
                                                <span className="text-ink-soft">
                                                    {role.permissions.map(labelPermission).join(", ")}
                                                </span>
                                            </details>
                                            {role.warnings?.map(({permission, message}) => (
                                                <p key={permission} className="text-note">{message}</p>
                                            ))}
                                        </>
                                    ),
                                },
                            ]}
                            {...(manageable && {
                                menu: (role: Definition) => (
                                    <>
                                        <Item onSelect={() => setEditedRole(role)}>Edit</Item>
                                        <Item danger icon="remove" onSelect={() => setRemovedRole(role)}>Delete</Item>
                                    </>
                                ),
                            })}
                        />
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
