import {queryOptions, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, collect, settle, unwrap, type Schema} from "@/api/client";
import {membersQuery, tokensQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {
    QUOTA_RESOURCES,
    quotaPrincipal,
    quotaResourceLabel,
    quotaScope,
    quotaValue,
    scopeOptions,
} from "./quota-text";

type Quota = Schema<"Quota">;
type QuotaPreview = Schema<"QuotaPreview">;

const QUOTAS_NOTE = "Quotas limit what delegated users and tokens may create. Every applicable quota applies "
    + "together; the tightest remaining room decides.";

const PREVIEW_NOTE = "Shows the limits you may manage at a scope and principal, with current use and where each "
    + "limit comes from.";

function quotasQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "quota"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/quotas", {
            signal,
            params: {path: {workspaceId}, query: {limit: 200, cursor}},
        }))),
    });
}

interface PreviewTarget {
    readonly scopeId: string | undefined;
    readonly principalKind: Schema<"QuotaPrincipalKind"> | undefined;
    readonly principalId: string | undefined;
}

function previewQuery(workspaceId: string, target: PreviewTarget) {
    return queryOptions({
        queryKey: [workspaceId, "quota", "preview", target.scopeId, target.principalKind, target.principalId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/quotas/preview", {
            signal,
            params: {
                path: {workspaceId},
                query: {
                    ...(target.scopeId === undefined ? {} : {scopeId: target.scopeId}),
                    ...(target.principalKind === undefined ? {} : {principalKind: target.principalKind}),
                    ...(target.principalId === undefined ? {} : {principalId: target.principalId}),
                },
            },
        })),
    });
}

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "edit" | "remove"; readonly quota: Quota};

export function QuotaPage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {id} = workspace;
    const quotas = useQuery(quotasQuery(id));
    const [intent, setDialogIntent] = useState<Intent>();
    const rootScope = workspace.tree.root?.scope.id;
    const [scopeId, setPreviewScope] = useState<string | undefined>(rootScope);
    const [principal, setPreviewPrincipal] = useState("");

    const kind: Schema<"QuotaPrincipalKind"> | undefined = principal === ""
        ? undefined
        : principal.startsWith("user:") ? "user" : "token";

    const principalId: string | undefined = principal === "" ? undefined : principal.slice(principal.indexOf(":") + 1);
    const preview = useQuery(previewQuery(id, {scopeId, principalKind: kind, principalId}));
    const scopes = scopeOptions(workspace.tree);

    if (quotas.error !== null) {
        return <Failure error={quotas.error} subject="quotas" retry={() => void quotas.refetch()} />;
    }

    if (quotas.data === undefined) {
        return <Pending />;
    }

    return (
        <>
            <Section
                title="Quotas"
                note={QUOTAS_NOTE}
                actions={(
                    <Button tone="primary" icon="add" onClick={() => setDialogIntent({kind: "create"})}>
                        New quota
                    </Button>
                )}
            >
                {quotas.data.length === 0
                    ? (
                        <Empty title="No quotas">
                            Nothing is limited yet. Add a quota at the workspace, a group, or an application, for
                            everyone or one user or token.
                        </Empty>
                    )
                    : (
                        <Ledger label="Quotas" columns={["Scope", "Principal", "Resource", "Limit", "", ""]}>
                            {quotas.data.map(quota => (
                                <tr key={quota.id}>
                                    <Cell>
                                        <code className="font-mono text-code">{quotaScope(quota.scopePath)}</code>
                                    </Cell>
                                    <Cell label="Principal">
                                        {quotaPrincipal(quota.principalKind, quota.principalId, quota.principalName)}
                                    </Cell>
                                    <Cell label="Resource">{quotaResourceLabel(quota.resource)}</Cell>
                                    <Cell label="Limit">{quotaValue(quota.unit, quota.limit)}</Cell>
                                    <Cell>
                                        <Button
                                            small
                                            aria-label={`Edit ${quotaResourceLabel(quota.resource)} quota`}
                                            onClick={() => setDialogIntent({kind: "edit", quota})}
                                        >
                                            Edit
                                        </Button>
                                    </Cell>
                                    <Cell>
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="remove"
                                            aria-label={`Delete ${quotaResourceLabel(quota.resource)} quota`}
                                            onClick={() => setDialogIntent({kind: "remove", quota})}
                                        />
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                    )}
            </Section>
            <Section
                title="Usage preview"
                note={PREVIEW_NOTE}
            >
                <div className="grid gap-4 border-t border-edge py-4 sm:grid-cols-2">
                    <Field label="Scope">
                        {links => (
                            <Select
                                {...links}
                                value={scopeId ?? rootScope ?? ""}
                                onChange={event => setPreviewScope(event.target.value)}
                            >
                                {scopes.map(scope => (
                                    <option key={scope.id} value={scope.id}>
                                        {scope.path === "" ? "Workspace root" : scope.path}
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                    <Field label="Principal">
                        {links => (
                            <PrincipalSelect
                                {...links}
                                value={principal}
                                onChange={setPreviewPrincipal}
                            />
                        )}
                    </Field>
                </div>
                {preview.error !== null && (
                    <Callout tone="warning">The preview could not be loaded for this principal.</Callout>
                )}
                {preview.data !== undefined && <PreviewTable preview={preview.data} />}
            </Section>
            {intent?.kind === "create" && <CreateDialog scopes={scopes} onClose={() => setDialogIntent(undefined)} />}
            {intent?.kind === "edit" && <EditDialog quota={intent.quota} onClose={() => setDialogIntent(undefined)} />}
            {intent?.kind === "remove" && (
                <RemoveDialog quota={intent.quota} onClose={() => setDialogIntent(undefined)} />
            )}
        </>
    );
}

interface PrincipalSelectProps {
    readonly id: string;
    readonly value: string;
    readonly onChange: (value: string) => void;
}

function PrincipalSelect({id, value, onChange}: PrincipalSelectProps): ReactElement {
    const workspace: Workspace = useWorkspace();
    const members = useQuery(membersQuery(workspace.id));
    const tokens = useQuery(tokensQuery(workspace.id));

    return (
        <Select id={id} value={value} onChange={event => onChange(event.target.value)}>
            <option value="">Everyone (or the caller)</option>
            <optgroup label="Users">
                {(members.data ?? []).map(member => (
                    <option key={member.userId} value={`user:${member.userId}`}>{member.name}</option>
                ))}
            </optgroup>
            <optgroup label="Tokens">
                {(tokens.data ?? []).map(token => (
                    <option key={token.id} value={`token:${token.id}`}>{token.name}</option>
                ))}
            </optgroup>
        </Select>
    );
}

function PreviewTable({preview}: {readonly preview: QuotaPreview}): ReactElement {
    return (
        <Ledger label="Quota usage preview" columns={["Resource", "Scope", "Principal", "Limit", "Used", "Remaining"]}>
            {preview.resources.flatMap(usage => {
                if (usage.limits.length === 0) {
                    return [
                        <tr key={usage.resource}>
                            <Cell>{quotaResourceLabel(usage.resource)}</Cell>
                            <Cell label="Scope">{quotaScope(preview.scopePath)}</Cell>
                            <Cell label="Principal">
                                {quotaPrincipal(preview.principalKind, preview.principalId, preview.principalName)}
                            </Cell>
                            <Cell label="Limit">No limit</Cell>
                            <Cell label="Used" />
                            <Cell label="Remaining" />
                        </tr>,
                    ];
                }

                return usage.limits.map(limit => (
                    <tr key={`${usage.resource}:${limit.quotaId}`}>
                        <Cell>{quotaResourceLabel(usage.resource)}</Cell>
                        <Cell label="Scope">
                            <code className="font-mono text-code">{quotaScope(limit.scopePath)}</code>
                        </Cell>
                        <Cell label="Principal">
                            {quotaPrincipal(limit.principalKind, limit.principalId, limit.principalName)}
                        </Cell>
                        <Cell label="Limit">{quotaValue(usage.unit, limit.limit)}</Cell>
                        <Cell label="Used">{quotaValue(usage.unit, limit.used)}</Cell>
                        <Cell label="Remaining">{quotaValue(usage.unit, limit.remaining)}</Cell>
                    </tr>
                ));
            })}
        </Ledger>
    );
}

interface CreateProps {
    readonly scopes: readonly Schema<"Scope">[];
    readonly onClose: () => void;
}

function CreateDialog({scopes, onClose}: CreateProps): ReactElement {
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
                <Field label="Scope">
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
                <Field label="Principal" hint="An unscoped quota applies to everyone, including the owner's tokens.">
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

function EditDialog({quota, onClose}: EditProps): ReactElement {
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

function RemoveDialog({quota, onClose}: RemoveProps): ReactElement {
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
