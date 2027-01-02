import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {restoresQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {explainCode} from "./backup-codes";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {formatExact, Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";

type Restore = Schema<"BackupRestore">;

const SECTION_NOTE = "The data that a restore replaces stays on the machine until its undo window ends.";

const DISPOSABLE_STATES: ReadonlySet<Restore["state"]> = new Set(["accepted", "undone", "failed"]);

interface SectionProps {
    readonly names: ReadonlyMap<string, string>;
    readonly onError: (error: unknown) => void;
}

interface DialogProps {
    readonly restore: Restore;
    readonly title: string;
    readonly onClose: () => void;
}

export function RestoreSection({names, onError}: SectionProps): ReactElement {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const restores = useQuery(restoresQuery(id));
    const [undoing, setUndoing] = useState<Restore | undefined>(undefined);
    const [deleting, setDeleting] = useState<Restore | undefined>(undefined);

    const acceptRestore = useMutation({
        mutationFn: (restore: Restore) => settle(api.POST(
            "/workspaces/{workspaceId}/restores/{restoreId}/accept",
            {params: {path: {workspaceId: id, restoreId: restore.id}}},
        )),
        onSuccess: () => client.invalidateQueries({queryKey: [id, "backup"]}),
        onError,
    });

    function nameInstance(restore: Restore): string {
        return names.get(restore.instanceId) ?? restore.instanceId;
    }

    return (
        <>
            <p className="mb-3 max-w-2xl text-ink-mute">{SECTION_NOTE}</p>
            {restores.error !== null && (
                <Failure error={restores.error} subject="restores" retry={restores.refetch} />
            )}
            {restores.isPending && <Pending rows={2} />}
            {restores.data !== undefined && restores.data.length === 0 && (
                <Empty title="No restores">Restore an available backup to see its progress here.</Empty>
            )}
            {restores.data !== undefined && restores.data.length > 0 && (
                <Ledger label="Restores" columns={["Instance", "State", "Replaced data", "Started", "Finished", ""]}>
                    {restores.data.map(restore => {
                        const permitted: boolean = can("backup.restore", {
                            scopeId: restore.applicationId,
                            environmentId: restore.environmentId,
                            instanceId: restore.instanceId,
                        });

                        return (
                            <tr key={restore.id}>
                                <Cell>{nameInstance(restore)}</Cell>
                                <Cell label="State">
                                    <span className="font-medium">{restore.state}</span>
                                    {restore.code !== undefined && (
                                        <span className="block text-note text-ink-mute">{explainCode(restore.code)}</span>
                                    )}
                                </Cell>
                                <Cell label="Replaced data"><KeptData restore={restore} /></Cell>
                                <Cell label="Started"><Moment at={restore.createdAt} /></Cell>
                                <Cell label="Finished">
                                    {restore.finishedAt === undefined ? "—" : <Moment at={restore.finishedAt} />}
                                </Cell>
                                <Cell>
                                    {permitted && (
                                        <div className="flex flex-wrap justify-end gap-1.5">
                                            {restore.state === "restored" && (
                                                <Button
                                                    small
                                                    tone="primary"
                                                    busy={acceptRestore.isPending}
                                                    onClick={() => acceptRestore.mutate(restore)}
                                                >
                                                    Accept
                                                </Button>
                                            )}
                                            {restore.undoable && (
                                                <Button small onClick={() => setUndoing(restore)}>Undo</Button>
                                            )}
                                            {isDisposable(restore) && (
                                                <Button small tone="quiet" onClick={() => setDeleting(restore)}>
                                                    Delete kept data
                                                </Button>
                                            )}
                                        </div>
                                    )}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            {undoing !== undefined && (
                <UndoDialog
                    restore={undoing}
                    title={`Undo the restore of ${nameInstance(undoing)}?`}
                    onClose={() => setUndoing(undefined)}
                />
            )}
            {deleting !== undefined && (
                <DeletionDialog
                    restore={deleting}
                    title={`Delete the data kept for ${nameInstance(deleting)}?`}
                    onClose={() => setDeleting(undefined)}
                />
            )}
        </>
    );
}

function isDisposable(restore: Restore): boolean {
    return restore.dataKept && !restore.dataDeleting && DISPOSABLE_STATES.has(restore.state);
}

function KeptData({restore}: {readonly restore: Restore}): ReactElement {
    if (restore.dataDeleting) {
        return <>Being deleted</>;
    }

    if (!restore.dataKept) {
        return <>{restore.dataDeletedAt === undefined ? "—" : "Deleted"}</>;
    }

    if (restore.keptUntil === undefined) {
        return <>{restore.state === "restored" ? "Kept until accepted" : "Kept"}</>;
    }

    return (
        <>
            {restore.undoable ? "Undo until " : "Kept until "}
            <time dateTime={restore.keptUntil}>{formatExact(restore.keptUntil)}</time>
        </>
    );
}

function UndoDialog({restore, title, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const [reason, setReasonText] = useState<string>("");

    const undoRestore = useMutation({
        mutationFn: () => settle(api.POST("/workspaces/{workspaceId}/restores/{restoreId}/undo", {
            params: {path: {workspaceId: id, restoreId: restore.id}},
            body: {reason: reason.trim()},
        })),
        onSuccess: async () => {
            onClose();

            await client.invalidateQueries({queryKey: [id, "backup"]});
        },
    });

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action="Undo restore"
                tone="danger"
                busy={undoRestore.isPending}
                blocked={reason.trim() === ""}
                error={undoRestore.error}
                onSubmit={() => undoRestore.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    The instance stops while the data from before the restore is put back. It starts again if it was
                    running.
                </p>
                <Callout tone="warning">
                    Everything the instance wrote since the restore is taken out of use. It stays on the machine for
                    another undo window and is then deleted. Runtime cannot put it back for you.
                </Callout>
                <Field label="Reason" hint="Appears in the activity log.">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={3}
                            maxLength={500}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function DeletionDialog({restore, title, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();

    const deleteData = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/restores/{restoreId}/data", {
            params: {path: {workspaceId: id, restoreId: restore.id}},
        })),
        onSuccess: async () => {
            onClose();

            await client.invalidateQueries({queryKey: [id, "backup"]});
        },
    });

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action="Delete kept data"
                tone="danger"
                busy={deleteData.isPending}
                error={deleteData.error}
                onSubmit={() => deleteData.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    {restore.state === "undone"
                        ? "This deletes what the instance wrote between the restore and its undo. "
                        : "This deletes the data that the restore replaced, so the restore can no longer be undone. "}
                    The data cannot be recovered, and the instance keeps running.
                </p>
            </Form>
        </Dialog>
    );
}
