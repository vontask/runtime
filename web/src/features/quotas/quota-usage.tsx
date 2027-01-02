import {queryOptions, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {membersQuery, tokensQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {usePlaceName} from "@/features/access/place-name";
import {Field, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";

import {quotaPrincipal, quotaResourceLabel, quotaValue} from "./quota-text";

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

/** What is left at one place for one user or token, and which limit decides it. */
export function QuotaUsage({scopes}: {readonly scopes: readonly Schema<"Scope">[]}): ReactElement {
    const workspace: Workspace = useWorkspace();
    const placeName = usePlaceName();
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
                                    {placeName(scope.id, scope.path)}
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

/** Only what has a limit is listed, because the rest says nothing. */
function PreviewTable({preview}: {readonly preview: QuotaPreview}): ReactElement {
    const placeName = usePlaceName();
    const limited = preview.resources.filter(({limits}) => limits.length > 0);

    return (
        <>
            {limited.length > 0 && (
                <Ledger label="Quota usage preview" columns={["Resource", "Where", "For", "Used", "Remaining"]}>
                    {limited.flatMap(usage => usage.limits.map(limit => (
                        <tr key={`${usage.resource}:${limit.quotaId}`}>
                            <Cell>{quotaResourceLabel(usage.resource)}</Cell>
                            <Cell label="Where">{placeName(limit.scopeId, limit.scopePath)}</Cell>
                            <Cell label="For">
                                {quotaPrincipal(limit.principalKind, limit.principalId, limit.principalName)}
                            </Cell>
                            <Cell label="Used">
                                {quotaValue(usage.unit, limit.used)} of {quotaValue(usage.unit, limit.limit)}
                                <UsageBar used={limit.used} limit={limit.limit} />
                            </Cell>
                            <Cell label="Remaining">{quotaValue(usage.unit, limit.remaining)}</Cell>
                        </tr>
                    )))}
                </Ledger>
            )}
            <p className="mt-2 text-ink-mute">
                {limited.length === 0 ? "Nothing is limited here." : "Everything else has no limit."}
            </p>
        </>
    );
}

/** The share of a limit that is taken. It turns amber when little is left. */
function UsageBar({used, limit}: {readonly used: number; readonly limit: number}): ReactElement {
    const share: number = limit === 0 ? 1 : Math.min(1, used / limit);

    return (
        <span aria-hidden="true" className="mt-1 block h-1 w-32 max-w-full rounded-xs bg-rule">
            <span
                className={`block h-full rounded-xs ${share >= 0.9 ? "bg-warn" : "bg-ink-mute"}`}
                style={{width: `${share * 100}%`}}
            />
        </span>
    );
}
