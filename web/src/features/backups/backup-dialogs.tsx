import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {importSourcesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";

export type Backup = Schema<"Backup">;
type ImportPanel = Schema<"BackupImport">["panel"];

interface BackupDialogProps {
    readonly backup: Backup;
    readonly instance: string;
    readonly onClose: () => void;
}

interface CreationProps {
    readonly instances: readonly Schema<"Instance">[];
    readonly onClose: () => void;
}

function useRefresh(): () => Promise<void> {
    const {id} = useWorkspace();
    const client = useQueryClient();

    return () => client.invalidateQueries({queryKey: [id, "backup"]});
}

export function CreateDialog({instances, onClose}: CreationProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();
    const [instanceId, setInstanceId] = useState("");
    const [label, setLabel] = useState("");
    const [volumes, setVolumes] = useState("");
    const [protect, setProtect] = useState(false);

    const creation = useMutation({
        mutationFn: () => {
            const selected: string[] = volumes.split(",").map(name => name.trim()).filter(name => name !== "");

            return settle(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/backups", {
                params: {path: {workspaceId: id, instanceId}},
                body: {
                    protect,
                    ...(label === "" ? {} : {label}),
                    ...(selected.length === 0 ? {} : {volumes: selected}),
                },
            }));
        },
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog open title="Back up an instance" summary="The instance keeps running." onClose={onClose}>
            <Form
                action="Back up"
                busy={creation.isPending}
                blocked={instanceId === ""}
                error={creation.error}
                onSubmit={() => creation.mutate()}
                onCancel={onClose}
            >
                <InstanceField instances={instances} value={instanceId} onChange={setInstanceId} />
                <Field label="Label" hint="Optional.">
                    {links => <Input {...links} value={label} onChange={event => setLabel(event.target.value)} />}
                </Field>
                <Field label="Volumes" hint="Names separated by commas. Leave empty for all volumes.">
                    {links => <Input {...links} value={volumes} onChange={event => setVolumes(event.target.value)} />}
                </Field>
                <Checkbox
                    label="Protect"
                    note="Retention never removes a protected backup."
                    checked={protect}
                    onChange={setProtect}
                />
            </Form>
        </Dialog>
    );
}

interface InstanceFieldProps {
    readonly instances: readonly Schema<"Instance">[];
    readonly value: string;
    readonly onChange: (instanceId: string) => void;
}

export function InstanceField({instances, value, onChange}: InstanceFieldProps): ReactElement {
    return (
        <Field label="Instance">
            {links => (
                <Select {...links} value={value} onChange={event => onChange(event.target.value)}>
                    <option value="">Choose an instance</option>
                    {instances.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                </Select>
            )}
        </Field>
    );
}

export function ImportDialog({instances, onClose}: CreationProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();
    const sources = useQuery(importSourcesQuery(id));
    const [instanceId, setInstanceId] = useState("");
    const [panel, setPanel] = useState<ImportPanel>("pterodactyl");
    const [panelBackupId, setPanelBackupId] = useState("");
    const [serverId, setServerId] = useState("");
    const [name, setName] = useState("");
    const [size, setSize] = useState("0");
    const [checksum, setChecksum] = useState("");
    const [completedAt, setCompletedAt] = useState(() => new Date().toISOString());
    const [locked, setLocked] = useState(false);
    const [profile, setProfile] = useState("");
    const [key, setKey] = useState("");

    const importing = useMutation({
        mutationFn: () => settle(api.POST("/workspaces/{workspaceId}/backups/imports", {
            params: {path: {workspaceId: id}},
            body: {
                instanceId, panel, panelBackupId, serverId, name, size: Number(size),
                completedAt: new Date(completedAt).toISOString(), locked, profile, key,
                ...(checksum === "" ? {} : {checksum}),
            },
        })),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog
            open
            wide
            title="Import a panel backup"
            summary="Records a backup that Pterodactyl or Pelican holds. The archive stays with the panel."
            onClose={onClose}
        >
            <Form
                action="Import backup"
                busy={importing.isPending}
                blocked={[instanceId, panelBackupId, serverId, name, completedAt, profile, key].includes("")}
                error={importing.error}
                onSubmit={() => importing.mutate()}
                onCancel={onClose}
            >
                <div className="grid gap-4 sm:grid-cols-2">
                    <InstanceField instances={instances} value={instanceId} onChange={setInstanceId} />
                    <Field label="Panel">
                        {links => (
                            <Select
                                {...links}
                                value={panel}
                                onChange={event => setPanel(event.target.value as ImportPanel)}
                            >
                                <option value="pterodactyl">Pterodactyl</option>
                                <option value="pelican">Pelican</option>
                            </Select>
                        )}
                    </Field>
                    <Field label="Panel backup ID">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={panelBackupId}
                                onChange={event => setPanelBackupId(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Server ID">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={serverId}
                                onChange={event => setServerId(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Name">
                        {links => <Input {...links} value={name} onChange={event => setName(event.target.value)} />}
                    </Field>
                    <Field label="Recorded size" hint="In bytes.">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                min={0}
                                value={size}
                                onChange={event => setSize(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Checksum" hint="Optional, as sha1:…">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={checksum}
                                onChange={event => setChecksum(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Completed at">
                        {links => (
                            <Input
                                {...links}
                                value={completedAt}
                                onChange={event => setCompletedAt(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field
                        label="Import source"
                        hint={sources.data?.length === 0
                            ? "Nothing is available yet. An administrator adds import profiles in the settings."
                            : undefined}
                        error={sources.error === null ? undefined : "The import sources could not be loaded."}
                    >
                        {links => (
                            <Select {...links} value={profile} onChange={event => setProfile(event.target.value)}>
                                <option value="">Choose a source</option>
                                {(sources.data ?? []).map(source => (
                                    <option key={source.reference} value={source.reference}>
                                        {source.origin === "workspace" ? source.name : `${source.name} (installation)`}
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                    <Field label="Archive key">
                        {links => (
                            <Input {...links} code value={key} onChange={event => setKey(event.target.value)} />
                        )}
                    </Field>
                </div>
                <Checkbox label="Locked in the panel" checked={locked} onChange={setLocked} />
            </Form>
        </Dialog>
    );
}

export function RestoreDialog({backup, instance, onClose}: BackupDialogProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();
    const [confirm, setConfirm] = useState(false);

    const restoring = useMutation({
        mutationFn: () => settle(api.POST("/workspaces/{workspaceId}/backups/{backupId}/restore", {
            params: {path: {workspaceId: id, backupId: backup.id}},
            body: {confirmUnverified: confirm},
        })),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog open title="Restore this backup?" summary={instance} onClose={onClose}>
            <Form
                action="Restore now"
                busy={restoring.isPending}
                error={restoring.error}
                onSubmit={() => restoring.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    The instance stops and its data is replaced with the archive. The previous data is kept until the
                    undo window ends, which starts when you accept the restore.
                </p>
                {backup.owner === "external" && backup.externalChecksum === undefined && (
                    <>
                        <p className="text-ink-soft">
                            The panel recorded no checksum for this archive. Check it against the panel first.
                        </p>
                        <Checkbox label="Restore without a panel checksum" checked={confirm} onChange={setConfirm} />
                    </>
                )}
            </Form>
        </Dialog>
    );
}

export function HandoverDialog({backup, instance, onClose}: BackupDialogProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();

    const handover = useMutation({
        mutationFn: () => settle(api.POST("/workspaces/{workspaceId}/backups/{backupId}/handover", {
            params: {path: {workspaceId: id, backupId: backup.id}},
            body: {},
        })),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog open title="Copy this panel backup into Runtime storage?" summary={instance} onClose={onClose}>
            <Form
                action="Hand over"
                busy={handover.isPending}
                error={handover.error}
                onSubmit={() => handover.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    Runtime copies the archive into backup storage and applies retention to the copy. The original stays
                    in the panel&apos;s storage.
                </p>
            </Form>
        </Dialog>
    );
}

export function DeleteDialog({backup, instance, onClose}: BackupDialogProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();

    const removal = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/backups/{backupId}", {
            params: {path: {workspaceId: id, backupId: backup.id}},
        })),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog open title="Delete this backup?" summary={instance} onClose={onClose}>
            <Form
                action="Delete backup"
                tone="danger"
                busy={removal.isPending}
                error={removal.error}
                onSubmit={() => removal.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    {backup.owner === "external"
                        ? "Only Runtime's record is removed. The panel keeps its archive and metadata."
                        : "The archive and its file list are removed from backup storage. This cannot be undone."}
                </p>
            </Form>
        </Dialog>
    );
}
