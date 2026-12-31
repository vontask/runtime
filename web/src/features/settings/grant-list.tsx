import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {reachesIncluded, type ScopeNode} from "@/api/access";
import {api, settle, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {countNoun} from "@/features/groups/group-text";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {EffectDialog} from "./grant-dialog";
import {labelRole, nameRole} from "./roles";

type Grant = Schema<"Grant">;

export function GrantList({grants}: {readonly grants: readonly Grant[]}): ReactElement {
    const {id, name, findScope, findEnvironment, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const removal = useMutation({
        mutationFn: (grantId: string) => settle(api.DELETE("/workspaces/{workspaceId}/grants/{grantId}", {
            params: {path: {workspaceId: id, grantId}},
        })),
        onError: error => {
            if (!needsApproval(error)) {
                announce(error.message, true);
            }
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "grant"]}),
    });

    if (grants.length === 0) {
        return <p className="text-warn">No access until someone grants it</p>;
    }

    return (
        <>
            <ul className="grid gap-1">
                {grants.map(grant => {
                    const {id: grantId, role, roleName, mappingId, scopeId, environmentId} = grant;
                    const node = findScope(scopeId);
                    const label: string = labelRole(role, roleName);
                    const editable: boolean = mappingId === undefined && can("access.manage", {scopeId, environmentId});

                    return (
                        <li key={grantId}>
                            {grant.warnings?.map(({permission, message}) => (
                                <p key={permission} className="text-note text-ink-soft">{message}</p>
                            ))}
                            <div className="flex min-h-7 flex-wrap items-center gap-x-2">
                                <span className="font-medium">{label}</span>
                                <span className="text-ink-soft">
                                    {node === undefined
                                        ? "on a scope you cannot see"
                                        : `on ${describePath(node, name).replace(/^All/, "all")}`}
                                    {environmentId !== undefined
                                        && `, ${findEnvironment(environmentId)?.name ?? "one environment"} only`}
                                    {mappingId !== undefined && ", from an identity provider's group"}
                                </span>
                                {editable && (
                                    <Button
                                        small
                                        tone="quiet"
                                        icon="close"
                                        aria-label={`Remove the ${label} grant`}
                                        disabled={removal.isPending}
                                        onClick={() => removal.mutate(grantId)}
                                    />
                                )}
                            </div>
                            {node?.scope.kind === "group" && reachesIncluded(node) && (
                                <EffectLine grant={grant} node={node} editable={editable} />
                            )}
                        </li>
                    );
                })}
            </ul>
            {needsApproval(removal.error) && removal.variables !== undefined && (
                <ProposeDialog
                    subject={{kind: "change", change: {action: "grant.delete", resourceId: removal.variables}}}
                    refusal={removal.error}
                    onClose={() => removal.reset()}
                />
            )}
        </>
    );
}

interface LineProps {
    readonly grant: Grant;
    readonly node: ScopeNode;
    readonly editable: boolean;
}

/** Both effects of a grant on a group beside each other. Only a group that includes something has two. */
function EffectLine({grant, node, editable}: LineProps): ReactElement {
    const {role, roleName, included, approved, waiting, subject} = grant;
    const [changing, setEffectOpen] = useState(false);

    return (
        <div className="mb-1.5 grid gap-x-6 gap-y-1 border-l border-edge pl-3 text-note sm:grid-cols-2">
            <p>
                <span className="block text-ink-mute">Lives there</span>
                The whole {nameRole(role, roleName)} role
            </p>
            <div>
                <span className="block text-ink-mute">Only included</span>
                <span className="inline-flex flex-wrap items-center gap-x-3">
                    {included === "none"
                        ? "Not covered"
                        : `Instance permissions on ${countNoun(approved, "instance")}`}
                    {included === "automatic" && " and later ones"}
                    {waiting > 0 && (
                        <Status tone="waiting">{waiting} {waiting === 1 ? "waits" : "wait"} for approval</Status>
                    )}
                    {editable && (
                        <button
                            type="button"
                            aria-label={`Change what ${subject.name} may do with included instances`}
                            onClick={() => setEffectOpen(true)}
                            className="underline decoration-edge underline-offset-3 hover:decoration-ink"
                        >
                            Change
                        </button>
                    )}
                </span>
            </div>
            {changing && <EffectDialog grant={grant} node={node} onClose={() => setEffectOpen(false)} />}
        </div>
    );
}
