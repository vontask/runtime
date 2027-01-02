import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {Dialog, Form} from "@/ui/dialog";
import {useToast} from "@/ui/toast";

import {useDraft} from "./working-draft";

interface DiscardProps {
    readonly draft: Schema<"Draft">;
    readonly onClose: () => void;
    /** Runs before the lists refresh, so that a page of the draft can be left first. */
    readonly onDiscarded?: () => Promise<void>;
}

export function DiscardDialog({draft, onClose, onDiscarded}: DiscardProps): ReactElement {
    const {id} = useWorkspace();
    const {draft: working, select} = useDraft();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/drafts/{draftId}", {
            params: {path: {workspaceId: id, draftId: draft.id}},
        })),
        onSuccess: async () => {
            if (working?.id === draft.id) {
                select(undefined);
            }

            onClose();

            await onDiscarded?.();

            announce("Draft discarded");

            await client.invalidateQueries({queryKey: [id, "draft"]});
        },
    });

    return (
        <Dialog open title="Discard this draft?" summary={draft.title} onClose={onClose}>
            <Form
                action="Discard draft"
                tone="danger"
                dismissal="Keep draft"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {draft.changeCount === 0
                        ? "It contains no changes."
                        : `${countNoun(draft.changeCount, "unpublished change")} will be lost. You cannot undo this.`}
                    {" "}The published configuration and running instances stay as they are.
                </p>
            </Form>
        </Dialog>
    );
}
