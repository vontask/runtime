import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {useToast} from "@/ui/toast";

import {HookChooser} from "./hook-chooser";
import {PENDING_CHOICE, readSelection, type HookChoice} from "./hook-text";

interface DialogProps {
    readonly instance: Schema<"Instance">;
    readonly onClose: () => void;
}

/** Runs change hooks on one instance, without changing its files or restarting it. */
export function HooksDialog({instance: {id: instanceId, name}, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [choice, setHookChoice] = useState<HookChoice>(PENDING_CHOICE);
    const client = useQueryClient();
    const announce = useToast();
    const selection = readSelection(choice);

    const mutation = useMutation({
        mutationFn: (hooks: Schema<"HookSelection">) => unwrap(api.POST(
            "/workspaces/{workspaceId}/instances/{instanceId}/commands",
            {
                params: {path: {workspaceId: id, instanceId}, header: {"Idempotency-Key": createKey()}},
                body: {action: "run-hooks", hooks},
            },
        )),
        onSuccess: () => {
            announce(`Hooks queued for ${name}`);

            onClose();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    return (
        <Dialog open title={`Run hooks on ${name}?`} onClose={onClose}>
            <Form
                action="Run hooks"
                busy={mutation.isPending}
                blocked={selection === undefined}
                error={mutation.error}
                onSubmit={() => selection !== undefined && mutation.mutate(selection)}
                onCancel={onClose}
            >
                <p>The application keeps running. No file changes, and nothing else restarts or reloads.</p>
                <HookChooser choice={choice} onChange={setHookChoice} />
            </Form>
        </Dialog>
    );
}
