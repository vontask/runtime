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
import {Dialog, Form} from "@/ui/dialog";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {EffectDialog} from "./grant-dialog";
import {labelRole, nameRole} from "./roles";

type Grant = Schema<"Grant">;

export function GrantList({grants}: {readonly grants: readonly Grant[]}): ReactElement {
    const {id, name, findScope, findEnvironment, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [revoked, setRevokedGrant] = useState<Grant>();

    const removal = useMutation({
        mutationFn: (grantId: string) => settle(api.DELETE("/workspaces/{workspaceId}/grants/{grantId}", {
            params: {path: {workspaceId: id, grantId}},
        })),
        onSuccess: () => setRevokedGrant(undefined),
        onError: error => {
            if (!needsApproval(error)) {
                announce(error.message, true);
            }
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "grant"]}),
    });

    if (grants.length === 0) {
        return <p className="text-warn">No access yet</p>;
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
                            <div className="flex min-h-7 items-center gap-x-2">
                                <span className="min-w-0 text-ink-soft">
                                    <span className="mr-2 font-medium text-ink">{label}</span>
                                    {node === undefined
                                        ? "on something you cannot see"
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
                                        aria-label={`Remove the ${label} role`}
                                        disabled={removal.isPending}
                                        onClick={() => setRevokedGrant(grant)}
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
            {revoked !== undefined && !needsApproval(removal.error) && (
                <Dialog
                    open
                    title={`Remove ${labelRole(revoked.role, revoked.roleName)} from ${revoked.subject.name}?`}
                    onClose={() => setRevokedGrant(undefined)}
                >
                    <Form
                        action="Remove access"
                        tone="danger"
                        busy={removal.isPending}
                        error={removal.error}
                        onSubmit={() => removal.mutate(revoked.id)}
                        onCancel={() => setRevokedGrant(undefined)}
                    >
                        <p>
                            What this role allowed stops at once. Other roles they hold still apply, and you can give
                            it again later.
                        </p>
                    </Form>
                </Dialog>
            )}
            {needsApproval(removal.error) && removal.variables !== undefined && (
                <ProposeDialog
                    subject={{kind: "change", change: {action: "grant.delete", resourceId: removal.variables}}}
                    refusal={removal.error}
                    onClose={() => {
                        removal.reset();
                        setRevokedGrant(undefined);
                    }}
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
