import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Divider, Item} from "@/ui/menu";
import {useToast} from "@/ui/toast";

type Agent = Schema<"Agent">;

interface MachineActions {
    readonly items: (agent: Agent) => ReactNode;
    readonly dialogs: ReactNode;
    readonly pause: (agents: readonly Agent[], cordoned: boolean) => void;
    readonly pausing: boolean;
}

interface Intent {
    readonly kind: "rename" | "revoke";
    readonly agent: Agent;
}

/** What can be done with a machine, shared by the list, its context menu, and the machine's own page. */
export function useMachineActions(onRevoked?: () => Promise<void>): MachineActions {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [intent, setIntent] = useState<Intent>();

    const cordon = useMutation({
        mutationFn: ({agents, cordoned}: {readonly agents: readonly Agent[]; readonly cordoned: boolean}) =>
            Promise.all(agents.map(agent => unwrap(api.PATCH("/workspaces/{workspaceId}/agents/{agentId}", {
                params: {path: {workspaceId: id, agentId: agent.id}},
                body: {cordoned},
            })))),
        onSuccess: (updated, {cordoned}) => {
            const subject: string = updated.length === 1 ? updated[0]?.name ?? "" : `${updated.length} machines`;
            const takes: string = updated.length === 1 ? "takes" : "take";

            announce(cordoned ? `${subject} ${takes} no new instances` : `${subject} ${takes} new instances again`);
        },
        onError: failure => announce(failure.message, true),
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "agent"]}),
            client.invalidateQueries({queryKey: [id, "capacity"]}),
        ]),
    });

    function pause(agents: readonly Agent[], cordoned: boolean): void {
        const affected = agents.filter(agent => agent.state !== "revoked" && agent.cordoned !== cordoned);

        if (affected.length > 0) {
            cordon.mutate({agents: affected, cordoned});
        }
    }

    function items(agent: Agent): ReactNode {
        if (agent.state === "revoked" || !can("agent.manage")) {
            return null;
        }

        return (
            <>
                <Item icon={agent.cordoned ? "start" : "hold"} onSelect={() => pause([agent], !agent.cordoned)}>
                    {agent.cordoned ? "Resume new instances" : "Pause new instances"}
                </Item>
                <Item icon="draft" onSelect={() => setIntent({kind: "rename", agent})}>Rename</Item>
                <Divider />
                <Item icon="remove" danger onSelect={() => setIntent({kind: "revoke", agent})}>Revoke access</Item>
            </>
        );
    }

    const close = (): void => setIntent(undefined);

    const dialogs: ReactElement = (
        <>
            {intent?.kind === "rename" && <RenameDialog agent={intent.agent} onClose={close} />}
            {intent?.kind === "revoke" && (
                <RevokeDialog agent={intent.agent} onClose={close} onRevoked={onRevoked} />
            )}
        </>
    );

    return {items, dialogs, pause, pausing: cordon.isPending};
}

interface DialogProps {
    readonly agent: Agent;
    readonly onClose: () => void;
}

function RenameDialog({agent, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setAgentName] = useState(agent.name);
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}/agents/{agentId}", {
            params: {path: {workspaceId: id, agentId: agent.id}},
            body: {name: name.trim()},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "agent"]});

            onClose();
        },
    });

    return (
        <Dialog open title="Rename machine" onClose={onClose}>
            <Form
                action="Rename"
                busy={mutation.isPending}
                blocked={name.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setAgentName(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function RevokeDialog(
    {agent, onClose, onRevoked}: DialogProps & {readonly onRevoked: (() => Promise<void>) | undefined},
): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/agents/{agentId}", {
            params: {path: {workspaceId: id, agentId: agent.id}},
        })),
        onSuccess: async () => {
            announce(`${agent.name} revoked`);
            onClose();

            await onRevoked?.();
            await client.invalidateQueries({queryKey: [id]});
        },
    });

    return (
        <Dialog open title={`Revoke ${agent.name}?`} onClose={onClose}>
            <Form
                action="Revoke"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Its credential stops working. Instances on the machine keep running, but Runtime can no longer see
                    or change them. To bring the machine back, add it again.
                </p>
            </Form>
        </Dialog>
    );
}
