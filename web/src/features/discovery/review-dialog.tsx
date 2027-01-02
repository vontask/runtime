import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {REASON_LIMIT} from "@/features/loop/decision-dialog";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import type {FoundFile} from "./file-text";
import {OutcomeList} from "./outcome-list";

/** The most files that the server accepts in one request. */
export const FILE_LIMIT = 200;

interface DialogProps {
    readonly files: readonly FoundFile[];
    /** False returns dismissed files to the undecided ones. */
    readonly dismissed: boolean;
    readonly onDone: () => void;
    readonly onClose: () => void;
}

export function ReviewDialog({files, dismissed, onDone, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [reason, setReasonText] = useState("");
    const client = useQueryClient();
    const announce = useToast();
    const [first] = files;
    const subject: string = files.length === 1 ? first?.path ?? "" : countNoun(files.length, "file");

    function finish(): void {
        onClose();
        onDone();
    }

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/discovery/dismissals", {
            params: {path: {workspaceId: id}},
            body: {fileIds: files.map(file => file.id), dismissed, reason: reason.trim()},
        })),
        onSuccess: ({items}) => {
            const accepted: number = items.filter(item => item.accepted).length;

            if (accepted > 0) {
                announce(`${countNoun(accepted, "file")} ${dismissed ? "dismissed" : "returned"}`);
            }

            if (accepted === items.length) {
                finish();
            }
        },
        onSettled: () => refreshResources(client, id, resource => resource === "discovery" || resource === "audit"),
    });

    const refused: readonly Schema<"FileOutcome">[] = mutation.data?.items.filter(item => !item.accepted) ?? [];

    if (refused.length > 0) {
        return (
            <Dialog open title={`${countNoun(refused.length, "file")} refused`} onClose={finish}>
                <Form action="Done" busy={false} error={null} onSubmit={finish}>
                    <OutcomeList files={files} outcomes={refused} />
                </Form>
            </Dialog>
        );
    }

    return (
        <Dialog
            open
            title={dismissed ? "Dismiss?" : "Return to undecided?"}
            summary={<span className="break-all">{subject}</span>}
            onClose={onClose}
        >
            <Form
                action={dismissed ? "Dismiss" : "Return to undecided"}
                busy={mutation.isPending}
                blocked={reason.trim() === "" || files.length > FILE_LIMIT}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {dismissed
                        ? "Files on the instance stay as they are. Later searches find them again without asking for "
                            + "another decision. To leave out a whole folder, exclude it in the live change policy instead."
                        : "The files wait for a decision again and can be imported."}
                </p>
                {files.length > FILE_LIMIT && (
                    <Callout tone="warning">Choose at most {FILE_LIMIT} files at once.</Callout>
                )}
                <Field label="Reason" hint="Appears in the activity log.">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={2}
                            maxLength={REASON_LIMIT}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
