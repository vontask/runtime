import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, createKey, unwrap, type Schema} from "@/api/client";
import {useWorkspace, type Environment} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";

interface DialogProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly target: Schema<"Target">;
    readonly onClose: () => void;
}

export function RestartDialog({node, environment, target, onClose}: DialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {scope} = node;
    const [key] = useState(createKey);
    const client = useQueryClient();
    const navigate = useNavigate();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST(
            "/workspaces/{workspaceId}/applications/{scopeId}/targets/{environmentId}/restarts",
            {
                params: {
                    path: {workspaceId: id, scopeId: scope.id, environmentId: environment.id},
                    header: {"Idempotency-Key": key},
                },
            },
        )),
        onSuccess: async deployment => {
            await Promise.all(["instance", "operation", "deployment"]
                .map(kind => client.invalidateQueries({queryKey: [id, kind]})));

            onClose();

            await navigate({
                to: "/$workspace/deployments/$deploymentId",
                params: {workspace: slug, deploymentId: deployment.id},
                search: previous => ({env: previous.env}),
            });
        },
    });

    return (
        <Dialog open title={`Restart ${scope.name} in ${environment.name}?`} onClose={onClose}>
            <Form
                action="Restart"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>{describeRestart(target)}</p>
                <p className="text-ink-soft">The release stays the same, and stopped instances stay stopped.</p>
            </Form>
        </Dialog>
    );
}

function describeRestart({replicas, maxUnavailable}: Schema<"Target">): string {
    if (replicas <= maxUnavailable) {
        return "Every running instance may restart at the same time, so the application is unavailable while they "
            + "restart.";
    }

    return `Running instances restart at most ${maxUnavailable} at a time, and each has to be ready before the next. `
        + "A failure stops the rest.";
}
