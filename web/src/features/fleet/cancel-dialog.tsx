import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {useToast} from "@/ui/toast";

interface CancelProps {
    readonly deployment: Schema<"Deployment">;
    readonly onClose: () => void;
}

export function CancelDialog({deployment, onClose}: CancelProps): ReactElement {
    const {id} = useWorkspace();
    const {id: deploymentId, kind, state} = deployment;
    const client = useQueryClient();
    const announce = useToast();
    const noun: string = kind === "restart" ? "restart" : "deployment";
    const waiting: boolean = state === "awaiting_approval" || state === "pending";

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/deployments/{deploymentId}/cancel", {
            params: {path: {workspaceId: id, deploymentId}},
        })),
        onSuccess: async () => {
            announce(`Cancelling the ${noun}`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "deployment"]});
        },
    });

    return (
        <Dialog open title={`Cancel this ${noun}?`} onClose={onClose}>
            <Form
                action={`Cancel ${noun}`}
                tone="danger"
                dismissal="Keep going"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {waiting
                    ? <p>It has not started, so no instance changes.</p>
                    : (
                        <p>
                            No further instances will start {kind === "restart" ? "restarting" : "updating"}. An
                            instance that is already changing finishes first.
                            {kind !== "restart" && " Instances that have been updated stay on the new release."}
                        </p>
                    )}
            </Form>
        </Dialog>
    );
}
