import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

type Instance = Schema<"Instance">;
type Action = Schema<"InstanceBatch">["action"];

/** The most instances the server accepts in one command. */
const LIMIT = 100;

const VERBS: Readonly<Record<Action, string>> = {
    start: "Start", stop: "Stop", restart: "Restart", reinstall: "Reinstall",
};

function countInstances(count: number): string {
    return count === 1 ? "1 instance" : `${count} instances`;
}

interface BarProps {
    /** Every listed instance that can be chosen. */
    readonly choices: readonly Instance[];
    readonly chosen: readonly Instance[];
    readonly onChoose: (instances: readonly Instance[]) => void;
}

export function BatchBar({choices, chosen, onChoose}: BarProps): ReactElement {
    const [action, setBatchAction] = useState<Action>();
    const selected: boolean = chosen.length > 0;

    return (
        <div className="mb-2 flex min-h-9 flex-wrap items-center gap-2">
            <span role="status" className="text-ink-soft">
                {selected ? `${countInstances(chosen.length)} chosen` : ""}
            </span>
            {selected && (
                <>
                    {chosen.some(instance => !instance.desired.running) && (
                        <Button small icon="start" onClick={() => setBatchAction("start")}>Start</Button>
                    )}
                    <Button small icon="restart" onClick={() => setBatchAction("restart")}>Restart</Button>
                    {chosen.some(instance => instance.desired.running) && (
                        <Button small icon="stop" onClick={() => setBatchAction("stop")}>Stop</Button>
                    )}
                    <Button small icon="deployment" onClick={() => setBatchAction("reinstall")}>Reinstall</Button>
                </>
            )}
            {chosen.length < choices.length && (
                <Button small tone="quiet" onClick={() => onChoose(choices)}>Choose all {choices.length}</Button>
            )}
            {selected && <Button small tone="quiet" onClick={() => onChoose([])}>Clear</Button>}
            {action !== undefined && (
                <BatchDialog
                    action={action}
                    instances={chosen}
                    onDone={() => onChoose([])}
                    onClose={() => setBatchAction(undefined)}
                />
            )}
        </div>
    );
}

interface DialogProps {
    readonly action: Action;
    readonly instances: readonly Instance[];
    readonly onDone: () => void;
    readonly onClose: () => void;
}

function BatchDialog({action, instances, onDone, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [key] = useState(createKey);
    const client = useQueryClient();
    const announce = useToast();
    const excess: boolean = instances.length > LIMIT;
    const names = new Map(instances.map(instance => [instance.id, instance.name]));

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/instances/commands", {
            params: {path: {workspaceId: id}, header: {"Idempotency-Key": key}},
            body: {action, instanceIds: instances.map(instance => instance.id)},
        })),
        onSuccess: ({items}) => {
            const queued: number = items.filter(item => item.operation !== undefined).length;

            if (queued > 0) {
                announce(`${VERBS[action]} queued for ${countInstances(queued)}`);
            }

            // Refusals stay on screen until they have been read.
            if (queued === items.length) {
                onClose();
                onDone();
            }
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    const refused = (mutation.data?.items ?? []).filter(item => item.error !== undefined);

    if (refused.length > 0) {
        return (
            <Dialog open title={`${countInstances(refused.length)} refused`} onClose={onClose}>
                <Form
                    action="Done"
                    busy={false}
                    error={null}
                    onSubmit={() => {
                        onClose();
                        onDone();
                    }}
                >
                    <ul className="border-t border-rule">
                        {refused.map(({instanceId, error}) => (
                            <li key={instanceId} className="border-b border-rule py-2">
                                <span className="font-mono text-code font-semibold">
                                    {names.get(instanceId) ?? instanceId.slice(0, 8)}
                                </span>
                                <span className="block text-ink-soft">{error?.message}</span>
                            </li>
                        ))}
                    </ul>
                </Form>
            </Dialog>
        );
    }

    return (
        <Dialog open title={`${VERBS[action]} ${countInstances(instances.length)}?`} onClose={onClose}>
            <Form
                action={VERBS[action]}
                tone={action === "stop" || action === "reinstall" ? "danger" : "primary"}
                busy={mutation.isPending}
                blocked={excess}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>{describeEffect(action)}</p>
                {excess && <Callout tone="warning">Choose at most {LIMIT} instances at once.</Callout>}
            </Form>
        </Dialog>
    );
}

function describeEffect(action: Action): string {
    switch (action) {
        case "start":
            return "Each instance starts on the release it already has.";
        case "stop":
            return "They stay stopped until someone starts them again. Their files stay where they are.";
        case "restart":
            return "They all restart now, regardless of how many instances their applications can spare. "
                + "To keep an application available, restart it from its own page.";
        case "reinstall":
            return "Each instance runs its installation again, which replaces the files that it produced before. "
                + "Volumes and other files stay.";
    }
}
