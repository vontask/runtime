import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {BulkActions} from "@/features/bulk/bulk-dialog";
import type {BulkAction} from "@/features/bulk/bulk-text";
import {countNoun} from "@/features/groups/group-text";
import {IncludeDialog} from "@/features/groups/include-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";
import {SelectionBar} from "@/ui/toolbar";

type Instance = Schema<"Instance">;

/** The most instances the server accepts in one command. */
const LIMIT = 100;

interface BarProps {
    readonly chosen: readonly Instance[];
    readonly onClear: () => void;
}

/** Stays in view while a long list scrolls beneath it. */
export function BatchBar({chosen, onClear}: BarProps): ReactElement {
    const {holds} = useWorkspace();
    const [opened, setBatchDialog] = useState<"reinstall" | "include">();

    const offered = ["start", "restart", "stop", "hold", "release", "run-hooks"] as const;

    const actions = offered.filter((action: BulkAction) => {
        switch (action) {
            case "start":
                return chosen.some(({desired}) => !desired.running);
            case "restart":
            case "stop":
            case "run-hooks":
                return chosen.some(({desired}) => desired.running);
            case "release":
                return chosen.some(instance => (instance.holds?.length ?? 0) > 0);
            case "hold":
                return true;
        }
    });

    return (
        <div className={chosen.length === 0 ? "" : "sticky top-0 z-10 bg-sheet"}>
            <SelectionBar count={chosen.length} noun="instance" onClear={onClear}>
                <BulkActions
                    selection={{instanceIds: chosen.map(instance => instance.id)}}
                    actions={actions}
                    onDone={onClear}
                />
                <Button small icon="deployment" onClick={() => setBatchDialog("reinstall")}>Reinstall</Button>
                {holds("group.manage") && (
                    <Button small icon="link" onClick={() => setBatchDialog("include")}>Add to group</Button>
                )}
            </SelectionBar>
            {opened === "reinstall" && (
                <BatchDialog
                    instances={chosen}
                    onDone={onClear}
                    onClose={() => setBatchDialog(undefined)}
                />
            )}
            {opened === "include" && (
                <IncludeDialog
                    subject={{kind: "instances", items: chosen}}
                    onClose={() => setBatchDialog(undefined)}
                />
            )}
        </div>
    );
}

interface DialogProps {
    readonly instances: readonly Instance[];
    readonly onDone: () => void;
    readonly onClose: () => void;
}

/** Reinstalls the chosen instances at once. */
function BatchDialog({instances, onDone, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [key] = useState(createKey);
    const client = useQueryClient();
    const announce = useToast();
    const excess: boolean = instances.length > LIMIT;
    const names = new Map(instances.map(instance => [instance.id, instance.name]));

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/instances/commands", {
            params: {path: {workspaceId: id}, header: {"Idempotency-Key": key}},
            body: {action: "reinstall", instanceIds: instances.map(instance => instance.id)},
        })),
        onSuccess: ({items}) => {
            const queued: number = items.filter(item => item.operation !== undefined).length;

            if (queued > 0) {
                announce(`Reinstall queued for ${countNoun(queued, "instance")}`);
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
            <Dialog open title={`${countNoun(refused.length, "instance")} refused`} onClose={onClose}>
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
                                <span className="font-medium">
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
        <Dialog open title={`Reinstall ${countNoun(instances.length, "instance")}?`} onClose={onClose}>
            <Form
                action="Reinstall"
                tone="danger"
                busy={mutation.isPending}
                blocked={excess}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Each instance runs its installation again, which replaces the files that it produced before. Volumes
                    and other files stay.
                </p>
                {excess && <Callout tone="warning">Choose at most {LIMIT} instances at once.</Callout>}
            </Form>
        </Dialog>
    );
}
