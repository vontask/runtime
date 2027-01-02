import {queryOptions, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {membersQuery, tokensQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {Field, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";

import {quotaPrincipal, quotaResourceLabel, quotaScope, quotaValue} from "./quota-text";

type QuotaPreview = Schema<"QuotaPreview">;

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

function describeScope(path: string): string {
    return quotaScope(path) === "/" ? "Whole workspace" : path;
}

/** What is left at one place for one user or token, and which limit decides it. */
export function QuotaUsage({scopes}: {readonly scopes: readonly Schema<"Scope">[]}): ReactElement {
    const workspace: Workspace = useWorkspace();
    const rootScope = workspace.tree.root?.scope.id;
    const [scopeId, setPreviewScope] = useState<string | undefined>(rootScope);
    const [principal, setPreviewPrincipal] = useState("");

    const kind: Schema<"QuotaPrincipalKind"> | undefined = principal === ""
        ? undefined
        : principal.startsWith("user:") ? "user" : "token";

    const principalId: string | undefined = principal === "" ? undefined : principal.slice(principal.indexOf(":") + 1);
    const preview = useQuery(previewQuery(workspace.id, {scopeId, principalKind: kind, principalId}));

    return (
        <Section title="Room left" note="Current use, what remains, and which quota sets each limit.">
            <div className="grid gap-4 border-t border-edge py-3 sm:grid-cols-2">
                <Field label="Where">
                    {links => (
                        <Select
                            {...links}
                            value={scopeId ?? rootScope ?? ""}
                            onChange={event => setPreviewScope(event.target.value)}
                        >
                            {scopes.map(scope => (
                                <option key={scope.id} value={scope.id}>
                                    {describeScope(scope.path)}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="For">
                    {links => <PrincipalSelect {...links} value={principal} onChange={setPreviewPrincipal} />}
                </Field>
            </div>
            {preview.error !== null && (
                <Callout tone="warning">Could not load the room left for this user or token.</Callout>
            )}
            {preview.data !== undefined && <PreviewTable preview={preview.data} />}
        </Section>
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
            <option value="">Everyone, or yourself</option>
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
        <Ledger label="Quota usage preview" columns={["Resource", "Where", "For", "Limit", "Used", "Remaining"]}>
            {preview.resources.flatMap(usage => {
                if (usage.limits.length === 0) {
                    return [
                        <tr key={usage.resource}>
                            <Cell>{quotaResourceLabel(usage.resource)}</Cell>
                            <Cell label="Where">{describeScope(preview.scopePath)}</Cell>
                            <Cell label="For">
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
                        <Cell label="Where">
                            {describeScope(limit.scopePath)}
                        </Cell>
                        <Cell label="For">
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
