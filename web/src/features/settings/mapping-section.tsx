import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {mappingsQuery, methodsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {describePath, PlaceField, type PlaceValue} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {DataTable} from "@/ui/data-table";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {Item} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {readRole, RoleField} from "./role-field";
import {labelRole} from "./roles";

type Mapping = Schema<"GroupMapping">;

/** Roles that a workspace gives to the groups an identity provider reports. */
export function MappingSection(): ReactElement {
    const {id, name, findScope, findEnvironment, can} = useWorkspace();
    const {data, error, refetch} = useQuery(mappingsQuery(id));
    const [adding, setMappingOpen] = useState(false);
    const [removing, setRemovedMapping] = useState<Mapping>();

    const add: ReactElement | false = can("access.manage") && (
        <Button icon="add" onClick={() => setMappingOpen(true)}>Map a group</Button>
    );

    return (
        <Section
            title="Identity provider groups"
            note="Everyone in a mapped group gets its role when they next sign in through the provider, and loses it at
                the first sign-in after leaving the group."
            actions={data !== undefined && data.length > 0 && add}
        >
            {error !== null && <Failure error={error} subject="group mappings" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={2} />}
            {data?.length === 0 && (
                <Empty title="No mapped groups" action={add || undefined}>
                    Map a group to give access by membership at the provider instead of one person at a time.
                </Empty>
            )}
            {data !== undefined && data.length > 0 && (
                <DataTable
                    label="Group mappings"
                    rows={data}
                    identify={mapping => mapping.id}
                    describe={mapping => mapping.group}
                    order="group"
                    columns={[
                        {
                            key: "group",
                            label: "Group",
                            sort: mapping => mapping.group,
                            render: mapping => <span className="font-medium break-all">{mapping.group}</span>,
                        },
                        {
                            key: "provider",
                            label: "Provider",
                            sort: mapping => mapping.providerName,
                            render: mapping => mapping.providerName,
                        },
                        {key: "role", label: "Role", render: ({role, roleName}) => labelRole(role, roleName)},
                        {
                            key: "where",
                            label: "Where",
                            render: ({scopeId, environmentId}) => {
                                const node = findScope(scopeId);

                                return (
                                    <>
                                        {node === undefined ? "Something you cannot see" : describePath(node, name)}
                                        {environmentId !== undefined
                                            && `, ${findEnvironment(environmentId)?.name ?? "one environment"} only`}
                                    </>
                                );
                            },
                        },
                    ]}
                    menu={mapping => can("access.manage", {
                        scopeId: mapping.scopeId,
                        environmentId: mapping.environmentId,
                    }) && (
                        <Item danger icon="remove" onSelect={() => setRemovedMapping(mapping)}>Delete mapping</Item>
                    )}
                />
            )}
            {adding && <MappingDialog onClose={() => setMappingOpen(false)} />}
            {removing !== undefined && (
                <RemovalDialog mapping={removing} onClose={() => setRemovedMapping(undefined)} />
            )}
        </Section>
    );
}

function MappingDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id, tree, can} = useWorkspace();
    const methods = useQuery(methodsQuery);
    const [provider, setProviderChoice] = useState("");
    const [group, setGroupName] = useState("");
    const [chosen, setMappedRole] = useState("viewer");

    const [place, setMappedPlace] = useState<PlaceValue>({
        scopeId: can("access.manage") ? tree.root?.scope.id ?? "" : "",
        environmentId: undefined,
    });

    const client = useQueryClient();
    const announce = useToast();
    const providers: readonly Schema<"ProviderOption">[] = methods.data?.providers ?? [];
    const providerId: string = provider || (providers[0]?.id ?? "");

    const mapping: Schema<"GroupMappingCreate"> = {
        providerId,
        group,
        ...readRole(chosen),
        scopeId: place.scopeId,
        ...(place.environmentId === undefined ? {} : {environmentId: place.environmentId}),
    };

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/group-mappings", {
            params: {path: {workspaceId: id}},
            body: mapping,
        })),
        onSuccess: async () => {
            announce(`${group} mapped`);

            onClose();

            await client.invalidateQueries({queryKey: mappingsQuery(id).queryKey});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "group_mapping.create", mapping}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="Map a group" onClose={onClose}>
            <Form
                action="Map group"
                busy={mutation.isPending}
                blocked={providerId === "" || group === "" || place.scopeId === ""}
                error={methods.error ?? mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field
                    label="Identity provider"
                    hint={methods.data !== undefined && providers.length === 0
                        ? "No provider is enabled. An installation administrator can add one in the settings."
                        : undefined}
                >
                    {links => (
                        <Select {...links} value={providerId} onChange={event => setProviderChoice(event.target.value)}>
                            {providers.map(option => <option key={option.id} value={option.id}>{option.name}</option>)}
                        </Select>
                    )}
                </Field>
                <Field label="Group" hint="Exactly as the provider reports it, including capitals.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            code
                            maxLength={500}
                            value={group}
                            onChange={event => setGroupName(event.target.value)}
                        />
                    )}
                </Field>
                <RoleField value={chosen} onChange={setMappedRole} />
                <PlaceField
                    value={place}
                    permission="access.manage"
                    hint="Covers everything below it."
                    onChange={setMappedPlace}
                />
            </Form>
        </Dialog>
    );
}

interface RemovalProps {
    readonly mapping: Mapping;
    readonly onClose: () => void;
}

function RemovalDialog({mapping, onClose}: RemovalProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/group-mappings/{mappingId}", {
            params: {path: {workspaceId: id, mappingId: mapping.id}},
        })),
        onSuccess: async () => {
            announce("Group mapping deleted");

            onClose();

            await Promise.all(["group_mapping", "grant", "member"].map(resource => client.invalidateQueries({
                queryKey: [id, resource],
            })));
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "group_mapping.delete", resourceId: mapping.id}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Delete the mapping for ${mapping.group}?`} onClose={onClose}>
            <Form
                action="Delete mapping"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Every grant it made is removed now, and people who were members only through it lose their
                    membership. Grants made directly or by other mappings stay.
                </p>
            </Form>
        </Dialog>
    );
}
