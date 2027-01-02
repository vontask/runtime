import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {reachesIncluded, type ScopeNode} from "@/api/access";
import {api, settle, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {countNoun} from "@/features/groups/group-text";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Item} from "@/ui/menu";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {EffectDialog} from "./grant-dialog";
import {labelRole, nameRole} from "./roles";

type Grant = Schema<"Grant">;

export function GrantList({grants}: {readonly grants: readonly Grant[]}): ReactElement {
    const {name, findScope, findEnvironment, can} = useWorkspace();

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
                            <div className="flex min-h-6 items-center gap-x-2">
                                <span className="min-w-0 text-ink-soft">
                                    <span className="mr-2 font-medium text-ink">{label}</span>
                                    {node === undefined
                                        ? "on something you cannot see"
                                        : `on ${describePath(node, name).replace(/^All/, "all")}`}
                                    {environmentId !== undefined
                                        && `, ${findEnvironment(environmentId)?.name ?? "one environment"} only`}
                                    {mappingId !== undefined && ", from an identity provider's group"}
                                </span>
                            </div>
                            {node?.scope.kind === "group" && reachesIncluded(node) && (
                                <EffectLine grant={grant} node={node} editable={editable} />
                            )}
                        </li>
                    );
                })}
            </ul>
        </>
    );
}

interface ItemsProps {
    readonly grants: readonly Grant[];
    readonly onRevoke: (grant: Grant) => void;
}

/** One entry of a row's menu for each role that can be taken away there. */
export function RevokeItems({grants, onRevoke}: ItemsProps): ReactElement {
    const {name, findScope, can} = useWorkspace();

    return (
        <>
            {grants
                .filter(({mappingId, scopeId, environmentId}) =>
                    mappingId === undefined && can("access.manage", {scopeId, environmentId}))
                .map(grant => {
                    const node = findScope(grant.scopeId);

                    return (
                        <Item key={grant.id} danger icon="remove" onSelect={() => onRevoke(grant)}>
                            Remove {labelRole(grant.role, grant.roleName)}
                            {node !== undefined && ` on ${describePath(node, name).replace(/^All/, "all")}`}
                        </Item>
                    );
                })}
        </>
    );
}

interface RemoveRoleProps {
    readonly grant: Grant;
    readonly onClose: () => void;
}

export function RemoveRoleDialog({grant, onClose}: RemoveRoleProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const title = `Remove ${labelRole(grant.role, grant.roleName)} from ${grant.subject.name}?`;

    const removal = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/grants/{grantId}", {
            params: {path: {workspaceId: id, grantId: grant.id}},
        })),
        onSuccess: onClose,
        onError: error => {
            if (!needsApproval(error)) {
                announce(error.message, true);
            }
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "grant"]}),
    });

    if (needsApproval(removal.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "grant.delete", resourceId: grant.id}}}
                refusal={removal.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action="Remove access"
                tone="danger"
                busy={removal.isPending}
                error={removal.error}
                onSubmit={() => removal.mutate()}
                onCancel={onClose}
            >
                <p>
                    What this role allowed stops at once. Other roles they hold still apply, and you can give it again
                    later.
                </p>
            </Form>
        </Dialog>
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
