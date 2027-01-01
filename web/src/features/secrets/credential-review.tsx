import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {useToast} from "@/ui/toast";

import {useCredentialGate} from "./credential-gate";

interface ReviewProps {
    readonly draftId: string;
    readonly change: Schema<"Change">;
}

/** Decides about credentials in a change that was drafted before the rules for its place changed. */
export function CredentialReview({draftId, change}: ReviewProps): ReactElement {
    const {id} = useWorkspace();
    const gate = useCredentialGate();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => gate(change, ({credentials = {}}) => unwrap(api.PUT(
            "/workspaces/{workspaceId}/drafts/{draftId}/changes/{changeId}/credentials",
            {params: {path: {workspaceId: id, draftId, changeId: change.id}}, body: credentials},
        ))),
        onError: error => {
            if (!isCode(error, "credentials_undecided")) {
                announce(error.message, true);
            }
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });

    return (
        <Button
            small
            busy={mutation.isPending}
            aria-label={`Decide about ${change.path}`}
            onClick={() => mutation.mutate()}
        >
            Decide
        </Button>
    );
}
