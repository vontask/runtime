import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {useToast} from "@/ui/toast";

import {labelRole} from "./roles";

export function GrantList({grants}: {readonly grants: readonly Schema<"Grant">[]}): ReactElement {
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
                {grants.map(({id: grantId, role, roleName, mappingId, scopeId, environmentId}) => {
                    const node = findScope(scopeId);
                    const label: string = labelRole(role, roleName);

                    return (
                        <li key={grantId} className="flex min-h-7 flex-wrap items-center gap-x-2">
                            <span className="font-medium">{label}</span>
                            <span className="text-ink-soft">
                                {node === undefined
                                    ? "on a scope you cannot see"
                                    : `on ${describePath(node, name).replace(/^All/, "all")}`}
                                {environmentId !== undefined
                                    && `, ${findEnvironment(environmentId)?.name ?? "one environment"} only`}
                                {mappingId !== undefined && ", from an identity provider's group"}
                            </span>
                            {mappingId === undefined && can("access.manage", {scopeId, environmentId}) && (
                                <Button
                                    small
                                    tone="quiet"
                                    icon="close"
                                    aria-label={`Remove the ${label} grant`}
                                    disabled={removal.isPending}
                                    onClick={() => removal.mutate(grantId)}
                                />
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
