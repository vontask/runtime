import {useMutation, useQueryClient, type UseMutationResult} from "@tanstack/react-query";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";

/** What a decision is about. Both kinds take the same decisions through different endpoints. */
export interface Matter {
    readonly kind: "proposal" | "deployment";
    readonly id: string;
}

export type Verdict =
    | {readonly action: "approve"; readonly body: Schema<"ApprovalCreate">}
    | {readonly action: "reject"; readonly body: Schema<"CommentCreate">}
    | {readonly action: "override"; readonly body: Schema<"OverrideCreate">};

function sendProposal(workspaceId: string, proposalId: string, {action, body}: Verdict): Promise<unknown> {
    const params = {path: {workspaceId, proposalId}};

    switch (action) {
        case "approve":
            return unwrap(api.POST("/workspaces/{workspaceId}/proposals/{proposalId}/approve", {params, body}));
        case "reject":
            return unwrap(api.POST("/workspaces/{workspaceId}/proposals/{proposalId}/reject", {params, body}));
        case "override":
            return unwrap(api.POST("/workspaces/{workspaceId}/proposals/{proposalId}/override", {params, body}));
    }
}

function sendDeployment(workspaceId: string, deploymentId: string, {action, body}: Verdict): Promise<unknown> {
    const params = {path: {workspaceId, deploymentId}};

    switch (action) {
        case "approve":
            return unwrap(api.POST("/workspaces/{workspaceId}/deployments/{deploymentId}/approve", {params, body}));
        case "reject":
            return unwrap(api.POST("/workspaces/{workspaceId}/deployments/{deploymentId}/reject", {params, body}));
        case "override":
            return unwrap(api.POST("/workspaces/{workspaceId}/deployments/{deploymentId}/override", {params, body}));
    }
}

/** Refreshes after a failure too, because most refusals mean that the page shows an earlier state. */
export function useVerdict(
    {kind, id: subject}: Matter,
    onDone: () => void,
): UseMutationResult<unknown, Error, Verdict> {
    const {id} = useWorkspace();
    const client = useQueryClient();

    return useMutation({
        mutationFn: verdict => kind === "proposal"
            ? sendProposal(id, subject, verdict)
            : sendDeployment(id, subject, verdict),
        onSuccess: onDone,
        onSettled: () => client.invalidateQueries({
            queryKey: [id],
            predicate: query => query.queryKey[1] !== "history",
        }),
    });
}
