import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {describeProgress, describeState, explainTransfer, isFinished, nameTransfer} from "./transfer-text";

type Transfer = Schema<"Transfer">;

interface BarProps {
    readonly label: string;
    readonly done: number;
    readonly size: number | undefined;
    /** Blue marks the person's own work. */
    readonly own?: boolean;
}

/** Without a size only the amount is announced, because a share would be a guess. */
export function ProgressBar({label, done, size, own = true}: BarProps): ReactElement | null {
    if (size === undefined) {
        return null;
    }

    const share: number = size === 0 ? 100 : Math.min(100, Math.floor(done / size * 100));

    return (
        <div
            role="progressbar"
            aria-label={label}
            aria-valuenow={share}
            aria-valuemin={0}
            aria-valuemax={100}
            className="mt-1.5 h-1.5 bg-rule"
        >
            <div className={`h-full ${own ? "bg-action" : "bg-ink-soft"}`} style={{width: `${share}%`}} />
        </div>
    );
}

interface TransferProps {
    readonly transfer: Transfer;
}

export function TransferStatus({transfer}: TransferProps): ReactElement {
    const [tone, label] = describeState(transfer);
    const detail: string | undefined = explainTransfer(transfer);

    return (
        <>
            <Status tone={tone}>{label}</Status>
            {detail !== undefined && <span className="block max-w-prose text-note text-ink-soft">{detail}</span>}
        </>
    );
}

export function TransferProgress({transfer}: TransferProps): ReactElement {
    const {principal} = useWorkspace();
    const {received, size, rate} = transfer;
    const finished: boolean = isFinished(transfer);

    return (
        <>
            <span>{describeProgress({done: received, size, rate: finished ? 0 : rate})}</span>
            {!finished && (
                <ProgressBar
                    label={`Progress of ${nameTransfer(transfer)}`}
                    done={received}
                    size={size}
                    own={transfer.author.id === principal.id}
                />
            )}
        </>
    );
}

type Step = "pause" | "resume" | "cancel";

const OUTCOMES: Readonly<Record<Step, string>> = {
    pause: "paused",
    resume: "resumed",
    cancel: "cancelled",
};

export function TransferControls({transfer}: TransferProps): ReactElement | null {
    const {id} = useWorkspace();
    const [asking, setCancelAsked] = useState(false);
    const client = useQueryClient();
    const announce = useToast();
    const {id: transferId, state} = transfer;
    const params = {path: {workspaceId: id, transferId}};
    const name: string = nameTransfer(transfer);

    const mutation = useMutation({
        mutationFn: async (step: Step): Promise<void> => {
            switch (step) {
                case "pause":
                    await unwrap(api.POST("/workspaces/{workspaceId}/transfers/{transferId}/pause", {params}));

                    break;
                case "resume":
                    await unwrap(api.POST("/workspaces/{workspaceId}/transfers/{transferId}/resume", {params}));

                    break;
                case "cancel":
                    await settle(api.DELETE("/workspaces/{workspaceId}/transfers/{transferId}", {params}));

                    break;
            }
        },
        onSuccess: (_, step) => {
            announce(`${name} ${OUTCOMES[step]}`);

            setCancelAsked(false);
        },
        onError: (error, step) => step !== "cancel" && announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "transfer"]}),
    });

    // Once a file is being put in place, the outcome can no longer be changed.
    if (isFinished(transfer) || state === "placing") {
        return null;
    }

    const paused: boolean = state === "paused";

    return (
        <span className="flex flex-wrap items-center gap-1 sm:flex-nowrap sm:justify-end">
            <Button
                small
                busy={mutation.isPending}
                aria-label={`${paused ? "Resume" : "Pause"} ${name}`}
                onClick={() => mutation.mutate(paused ? "resume" : "pause")}
            >
                {paused ? "Resume" : "Pause"}
            </Button>
            <Button small tone="quiet" aria-label={`Cancel ${name}`} onClick={() => setCancelAsked(true)}>
                Cancel
            </Button>
            {asking && (
                <Dialog open title="Cancel this transfer?" onClose={() => setCancelAsked(false)}>
                    <Form
                        action="Cancel transfer"
                        tone="danger"
                        busy={mutation.isPending}
                        error={mutation.error}
                        dismissal="Keep it"
                        onSubmit={() => mutation.mutate("cancel")}
                        onCancel={() => setCancelAsked(false)}
                    >
                        <p>
                            What has arrived of <span className="font-mono text-code break-all">{name}</span> is
                            deleted. Nothing that exists at its destination changes.
                        </p>
                    </Form>
                </Dialog>
            )}
        </span>
    );
}
