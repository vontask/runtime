import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

type Instance = Schema<"Instance">;

const PATTERN = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

/** The identity that an application made for Pterodactyl or Pelican knows. */
export function IdentitySection({instance}: {readonly instance: Instance}): ReactElement {
    const {can} = useWorkspace();
    const [editing, setEditing] = useState(false);
    const {applicationId, environmentId, desired, serverUuid: {value, chosen, pending}} = instance;

    const editable: boolean = !desired.removed && can("target.write", {
        scopeId: applicationId,
        environmentId,
        instanceId: instance.id,
    });

    return (
        <Section
            title="Server UUID"
            note="What applications made for Pterodactyl or Pelican read as P_SERVER_UUID."
            actions={editable
                ? <Button small onClick={() => setEditing(true)}>Change</Button>
                : undefined}
        >
            <p className="py-2">
                <code className="mr-2 font-mono text-code break-all">{value}</code>
                <span className="text-ink-mute">
                    {chosen ? "Chosen for this instance" : "The ID of this instance"}
                </span>
            </p>
            {pending && (
                <Callout tone="warning">
                    The application still has the previous UUID. Deploy this instance to apply the change. A restart
                    is not enough.
                </Callout>
            )}
            {editing && <IdentityDialog instance={instance} onClose={() => setEditing(false)} />}
        </Section>
    );
}

interface DialogProps {
    readonly instance: Instance;
    readonly onClose: () => void;
}

function IdentityDialog({instance, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const {serverUuid} = instance;
    const [text, setText] = useState(serverUuid.chosen ? serverUuid.value : "");
    const client = useQueryClient();
    const announce = useToast();
    const entered: string = text.trim();
    const valid: boolean = entered === "" || PATTERN.test(entered);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/instances/{instanceId}/server-uuid", {
            params: {path: {workspaceId: id, instanceId: instance.id}},
            body: entered === "" ? {} : {serverUuid: entered},
        })),
        onSuccess: () => {
            announce("Server UUID saved");
            onClose();
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "instance"]}),
    });

    return (
        <Dialog open title={`Server UUID of ${instance.name}`} onClose={onClose}>
            <Form
                action="Save"
                busy={mutation.isPending}
                blocked={!valid}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field
                    label="Server UUID"
                    hint="Leave it empty to use the ID of this instance."
                    error={valid ? undefined : "Enter a complete UUID, such as 1f0c9a52-6f0e-4c0b-9a5e-2d7b1c3e4f50."}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            placeholder={instance.id}
                            value={text}
                            onChange={event => setText(event.target.value)}
                        />
                    )}
                </Field>
                <Callout>
                    Licences, data folders, and file names can depend on this UUID. The application receives the change
                    with its next deployment.
                </Callout>
            </Form>
        </Dialog>
    );
}
