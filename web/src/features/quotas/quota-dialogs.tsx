import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {membersQuery, tokensQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {useToast} from "@/ui/toast";

import {QUOTA_RESOURCES, quotaPrincipal, quotaResourceLabel, quotaScope} from "./quota-text";

type Quota = Schema<"Quota">;

interface CreateProps {
    readonly scopes: readonly Schema<"Scope">[];
    readonly onClose: () => void;
}

export function CreateDialog({scopes, onClose}: CreateProps): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {id} = workspace;
    const client = useQueryClient();
    const announce = useToast();
    const members = useQuery(membersQuery(id));
    const tokens = useQuery(tokensQuery(id));
    const [scopeId, setScope] = useState(workspace.tree.root?.scope.id ?? "");
    const [principalKind, setPrincipalKind] = useState("");
    const [principalId, setPrincipal] = useState("");
    const [resource, setResource] = useState<Schema<"QuotaResource">>("instances");
    const [limit, setLimit] = useState("1");
    const parsed = Number(limit);
    const validLimit = Number.isSafeInteger(parsed) && parsed >= 0;
    const validPrincipal = principalKind === "" || principalId !== "";

    const body: Schema<"QuotaCreate"> = {
        scopeId,
        resource,
        limit: parsed,
        ...(principalKind === ""
            ? {}
            : {principalKind: principalKind as Schema<"QuotaPrincipalKind">, principalId}),
    };

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/quotas", {
            params: {path: {workspaceId: id}},
            body,
        })),
        onSuccess: async () => {
            announce("Quota created");
            onClose();
            await client.invalidateQueries({queryKey: [id, "quota"]});
        },
    });

    const principals: readonly {readonly id: string; readonly name: string}[] = principalKind === "user"
        ? (members.data ?? []).map(member => ({id: member.userId, name: member.name}))
        : principalKind === "token"
            ? (tokens.data ?? []).map(token => ({id: token.id, name: token.name}))
            : [];

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "quota.create", quota: body}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="New quota" onClose={onClose}>
            <Form
                action="Create quota"
                busy={mutation.isPending}
                blocked={scopeId === "" || !validLimit || !validPrincipal}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Where">
                    {links => (
                        <Select {...links} value={scopeId} onChange={event => setScope(event.target.value)}>
                            {scopes.map(scope => (
                                <option key={scope.id} value={scope.id}>
                                    {quotaScope(scope.path) === "/" ? "Workspace root" : scope.path}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="For" hint="“Everyone” includes tokens.">
                    {links => (
                        <Select
                            {...links}
                            value={principalKind}
                            onChange={event => {
                                setPrincipalKind(event.target.value);
                                setPrincipal("");
                            }}
                        >
                            <option value="">Everyone</option>
                            <option value="user">One user</option>
                            <option value="token">One token</option>
                        </Select>
                    )}
                </Field>
                {principalKind !== "" && (
                    <Field label={principalKind === "user" ? "User" : "Token"}>
                        {links => (
                            <Select {...links} value={principalId} onChange={event => setPrincipal(event.target.value)}>
                                <option value="">Choose one</option>
                                {principals.map(item => (
                                    <option key={item.id} value={item.id}>{item.name}</option>
                                ))}
                            </Select>
                        )}
                    </Field>
                )}
                <Field label="Resource">
                    {links => (
                        <Select
                            {...links}
                            value={resource}
                            onChange={event => setResource(event.target.value as Schema<"QuotaResource">)}
                        >
                            {QUOTA_RESOURCES.map(item => (
                                <option key={item} value={item}>{quotaResourceLabel(item)}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field
                    label="Limit"
                    error={validLimit ? undefined : "Enter a whole number of zero or more."}
                    hint={resource === "backup_bytes" || resource === "asset_bytes"
                        ? "In bytes."
                        : "In resources."}
                >
                    {links => (
                        <Input
                            {...links}
                            type="number"
                            min={0}
                            step={1}
                            value={limit}
                            onChange={event => setLimit(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

/** Names the quota in the proposal dialog. The server replaces it with its own description. */
function describeSubject({resource, unit, scopeId, scopePath}: Quota): Schema<"QuotaSubject"> {
    return {resource, unit, scopeId, scopePath};
}

interface EditProps {
    readonly quota: Quota;
    readonly onClose: () => void;
}

export function EditDialog({quota, onClose}: EditProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [limit, setLimit] = useState(String(quota.limit));
    const parsed = Number(limit);
    const validLimit = Number.isSafeInteger(parsed) && parsed >= 0;

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/quotas/{quotaId}", {
            params: {path: {workspaceId: id, quotaId: quota.id}},
            body: {limit: parsed},
        })),
        onSuccess: async () => {
            announce("Quota updated");
            onClose();
            await client.invalidateQueries({queryKey: [id, "quota"]});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {
                    action: "quota.update",
                    resourceId: quota.id,
                    quotaUpdate: {limit: parsed},
                    quotaSubject: describeSubject(quota),
                }}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    const summary = `${quotaScope(quota.scopePath)} - `
        + quotaPrincipal(quota.principalKind, quota.principalId, quota.principalName);

    return (
        <Dialog
            open
            title={`Change ${quotaResourceLabel(quota.resource)} limit`}
            summary={summary}
            onClose={onClose}
        >
            <Form
                action="Save limit"
                busy={mutation.isPending}
                blocked={!validLimit}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field
                    label="Limit"
                    error={validLimit ? undefined : "Enter a whole number of zero or more."}
                    hint={quota.unit === "bytes" ? "In bytes." : "In resources."}
                >
                    {links => (
                        <Input
                            {...links}
                            type="number"
                            min={0}
                            step={1}
                            value={limit}
                            onChange={event => setLimit(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface RemoveProps {
    readonly quota: Quota;
    readonly onClose: () => void;
}

export function RemoveDialog({quota, onClose}: RemoveProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/quotas/{quotaId}", {
            params: {path: {workspaceId: id, quotaId: quota.id}},
        })),
        onSuccess: async () => {
            announce("Quota removed");
            onClose();
            await client.invalidateQueries({queryKey: [id, "quota"]});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {
                    action: "quota.delete",
                    resourceId: quota.id,
                    quotaSubject: describeSubject(quota),
                }}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="Remove this quota?" onClose={onClose}>
            <Form
                action="Remove quota"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {quotaResourceLabel(quota.resource)} at{" "}
                    <code className="font-mono text-code">{quotaScope(quota.scopePath)}</code>{" "}
                    for {quotaPrincipal(quota.principalKind, quota.principalId, quota.principalName)} will no longer
                    be limited. Existing resources remain.
                </p>
            </Form>
        </Dialog>
    );
}
