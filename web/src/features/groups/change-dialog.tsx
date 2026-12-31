import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import type {ReactElement, ReactNode} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {groupPreviewQuery, groupQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import type {ButtonTone} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {useToast} from "@/ui/toast";

import {GroupPreview} from "./group-preview";

export type GroupChange = Omit<Schema<"GroupUpdate">, "version">;

interface DialogProps {
    readonly title: string;
    readonly action: string;
    readonly tone?: ButtonTone;
    /** Said once the change has been made. */
    readonly outcome: string;
    /** Empty until a group has been chosen. */
    readonly groupId: string;
    /** Undefined while the change is not complete enough to preview. */
    readonly change: GroupChange | undefined;
    readonly children?: ReactNode;
    readonly onClose: () => void;
}

/** Changes what a group includes. Every such change shows its effect on members and access before it is made. */
export function ChangeDialog(props: DialogProps): ReactElement {
    const {title, action, tone = "primary", outcome, groupId, change, children, onClose} = props;
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const contents = useQuery({...groupQuery(id, groupId), enabled: groupId !== ""});

    const update: Schema<"GroupUpdate"> | undefined = change === undefined || contents.data === undefined
        ? undefined
        : {...change, version: contents.data.version};

    const preview = useQuery({
        ...groupPreviewQuery(id, groupId, update ?? {version: 1}),
        enabled: update !== undefined,
    });

    const mutation = useMutation({
        mutationFn: (body: Schema<"GroupUpdate">) => unwrap(api.PATCH(
            "/workspaces/{workspaceId}/scopes/{scopeId}/contents",
            {params: {path: {workspaceId: id, scopeId: groupId}}, body},
        )),
        onSuccess: () => {
            announce(outcome);

            onClose();
        },
        onSettled: () => Promise.all(["scope", "group", "grant", "instance_access"].map(resource =>
            client.invalidateQueries({queryKey: [id, resource]}))),
    });

    if (needsApproval(mutation.error) && mutation.variables !== undefined) {
        return (
            <ProposeDialog
                subject={{
                    kind: "change",
                    change: {action: "group.update", resourceId: groupId, group: mutation.variables},
                }}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action={action}
                tone={tone}
                busy={mutation.isPending}
                blocked={update === undefined || preview.data === undefined}
                error={mutation.error ?? contents.error}
                onSubmit={() => update !== undefined && mutation.mutate(update)}
                onCancel={onClose}
            >
                {children}
                {update !== undefined && <GroupPreview query={preview} />}
            </Form>
        </Dialog>
    );
}
