import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {FormEvent, ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {
    backupBatchesQuery,
    backupExemptionsQuery,
    backupPoliciesQuery,
    backupsQuery,
    backupSummaryQuery,
    importSourcesQuery,
    instancesQuery,
    restoresQuery,
} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Choice, Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";

type Backup = Schema<"Backup">;
type Policy = Schema<"BackupPolicy">;
type Restore = Schema<"BackupRestore">;
type ImportPanel = Schema<"BackupImport">["panel"];

const STATE_FILTERS = [
    {value: "all", label: "All"},
    {value: "available", label: "Available"},
    {value: "failed", label: "Failed"},
] as const;

const INSTANCE_NOTE = [
    "Backups are taken while the application runs.",
    "Protected backups are never removed by retention.",
    "Imported panel backups stay with the panel until handed over.",
].join(" ");

const EXTERNAL_DELETE_NOTE = [
    "Only the Runtime record is removed.",
    "The panel's original archive and its metadata stay where they are.",
].join(" ");

const RUNTIME_DELETE_NOTE = [
    "The archive and its file list are removed from backup storage.",
    "This cannot be undone.",
].join(" ");

type StateFilter = (typeof STATE_FILTERS)[number]["value"];

function BackupState({backup}: {readonly backup: Backup}): ReactElement {
    const code: string = backup.code === undefined ? "" : ` (${backup.code})`;
    const running: string = backup.running ? "taken while running" : "taken while stopped";

    const external: string = backup.owner === "external"
        ? `${backup.externalPanel ?? "panel"} backup`
        : running;

    return (
        <>
            <span className="font-medium">{backup.state}</span>
            <span className="block text-note text-ink-mute">
                {backup.state === "failed" || backup.state === "missing" || backup.state === "archived"
                    ? `${code}`
                    : external}
            </span>
        </>
    );
}

export function BackupsPage(): ReactElement {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const [state, setState] = useState<StateFilter>("all");
    const [instanceId, setInstanceId] = useState<string>("");
    const [label, setLabel] = useState<string>("");
    const [volumes, setVolumes] = useState<string>("");
    const [protect, setProtect] = useState<boolean>(false);
    const [actionError, setActionError] = useState<unknown>(undefined);
    const [restoring, setRestoring] = useState<Backup | undefined>(undefined);
    const [deleting, setDeleting] = useState<Backup | undefined>(undefined);
    const [handingOver, setHandingOver] = useState<Backup | undefined>(undefined);
    const [confirmUnverified, setConfirmUnverified] = useState<boolean>(false);
    const [importing, setImporting] = useState<boolean>(false);
    const [panel, setPanel] = useState<ImportPanel>("pterodactyl");
    const [panelBackupId, setPanelBackupId] = useState<string>("");
    const [serverId, setServerId] = useState<string>("");
    const [name, setName] = useState<string>("");
    const [size, setSize] = useState<string>("0");
    const [checksum, setChecksum] = useState<string>("");
    const [completedAt, setCompletedAt] = useState<string>(new Date().toISOString());
    const [locked, setLocked] = useState<boolean>(false);
    const [profile, setProfile] = useState<string>("");
    const [key, setKey] = useState<string>("");

    const filter = state === "all" ? {} : {state};
    const summary = useQuery(backupSummaryQuery(id));
    const backups = useQuery(backupsQuery(id, filter));
    const instances = useQuery(instancesQuery(id));
    const policies = useQuery(backupPoliciesQuery(id));
    const restores = useQuery(restoresQuery(id));
    const batches = useQuery(backupBatchesQuery(id));
    const sources = useQuery({...importSourcesQuery(id), enabled: importing});

    const refresh = async (): Promise<void> => {
        await client.invalidateQueries({queryKey: [id, "backup"]});
    };

    const createBackup = useMutation({
        mutationFn: async () => {
            if (instanceId === "") {
                throw new Error("Choose an instance first.");
            }

            const selected = volumes.split(",").map(name => name.trim()).filter(name => name !== "");

            await settle(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/backups", {
                params: {path: {workspaceId: id, instanceId}},
                body: {
                    protect,
                    ...(label === "" ? {} : {label}),
                    ...(selected.length === 0 ? {} : {volumes: selected}),
                },
            }));
        },
        onSuccess: async () => {
            setActionError(undefined);
            setLabel("");
            setVolumes("");

            await refresh();
        },
        onError: error => setActionError(error),
    });

    const protectBackup = useMutation({
        mutationFn: async ({backup, value}: {readonly backup: Backup; readonly value: boolean}) => {
            await settle(api.POST("/workspaces/{workspaceId}/backups/{backupId}/protect", {
                params: {path: {workspaceId: id, backupId: backup.id}},
                body: {protected: value},
            }));
        },
        onSuccess: refresh,
        onError: error => setActionError(error),
    });

    const deleteBackup = useMutation({
        mutationFn: (backup: Backup) => settle(api.DELETE("/workspaces/{workspaceId}/backups/{backupId}", {
            params: {path: {workspaceId: id, backupId: backup.id}},
        })),
        onSuccess: async () => {
            setDeleting(undefined);

            await refresh();
        },
        onError: error => setActionError(error),
    });

    const restoreBackup = useMutation({
        mutationFn: ({backup, confirm}: {readonly backup: Backup; readonly confirm: boolean}) =>
            settle(api.POST("/workspaces/{workspaceId}/backups/{backupId}/restore", {
                params: {path: {workspaceId: id, backupId: backup.id}},
                body: {confirmUnverified: confirm},
            })),
        onSuccess: async () => {
            setRestoring(undefined);
            setConfirmUnverified(false);

            await refresh();
        },
        onError: error => setActionError(error),
    });

    const importBackup = useMutation({
        mutationFn: async () => {
            if (instanceId === "") {
                throw new Error("Choose an instance first.");
            }

            await settle(api.POST("/workspaces/{workspaceId}/backups/imports", {
                params: {path: {workspaceId: id}},
                body: {
                    instanceId, panel, panelBackupId, serverId, name, size: Number(size),
                    completedAt: new Date(completedAt).toISOString(), locked, profile, key,
                    ...(checksum === "" ? {} : {checksum}),
                },
            }));
        },
        onSuccess: async () => {
            setActionError(undefined);
            setImporting(false);
            setPanelBackupId("");
            setServerId("");
            setName("");
            setChecksum("");
            setSize("0");
            setKey("");

            await refresh();
        },
        onError: error => setActionError(error),
    });

    const handoverBackup = useMutation({
        mutationFn: (backup: Backup) => settle(api.POST(
            "/workspaces/{workspaceId}/backups/{backupId}/handover",
            {params: {path: {workspaceId: id, backupId: backup.id}}, body: {}},
        )),
        onSuccess: async () => {
            setHandingOver(undefined);

            await refresh();
        },
        onError: error => setActionError(error),
    });

    const acceptRestore = useMutation({
        mutationFn: (restore: Restore) => settle(api.POST(
            "/workspaces/{workspaceId}/restores/{restoreId}/accept",
            {params: {path: {workspaceId: id, restoreId: restore.id}}},
        )),
        onSuccess: refresh,
        onError: error => setActionError(error),
    });

    const names = new Map((instances.data ?? []).map(item => [item.id, item.name]));
    const totals = summary.data;
    const list: readonly Backup[] = backups.data ?? [];
    const canCreate: boolean = can("backup.create") || can("backup.create", {scopeId: ""});
    const canDelete: boolean = can("backup.delete") || can("backup.delete", {scopeId: ""});

    return (
        <Page
            title="Backups"
            summary="Verified archives of instance data, shared policies, retention, and restores."
        >
            <Refusal error={actionError} />
            {totals === undefined && summary.error === null && <Pending rows={2} />}
            {summary.error !== null && (
                <Failure error={summary.error} subject="the backup summary" retry={summary.refetch} />
            )}
            {totals !== undefined && (
                <dl className="grid grid-cols-2 gap-x-8 gap-y-3 border-y border-rule py-4 sm:grid-cols-4">
                    <Metric label="Instances covered" value={`${totals.covered} of ${totals.instances}`} />
                    <Metric label="Without a backup" value={String(totals.withoutBackup)} />
                    <Metric label="Available backups" value={String(totals.available)} />
                    <Metric label="Failed" value={String(totals.failed)} />
                    <Metric label="In progress" value={String(totals.inProgress)} />
                    <Metric label="Protected" value={String(totals.protected)} />
                    <Metric label="Storage used" value={formatBytes(totals.storageBytes)} />
                </dl>
            )}

            <Section
                title="Instance backups"
                note={INSTANCE_NOTE}
                actions={canCreate && (
                    <Button icon="add" onClick={() => setImporting(!importing)}>Import panel backup</Button>
                )}
            >
                {canCreate && (
                    <form
                        className="mb-4 grid items-end gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto_auto]"
                        onSubmit={(event: FormEvent) => {
                            event.preventDefault();
                            createBackup.mutate();
                        }}
                    >
                        <Field label="Instance">
                            {links => (
                                <Select
                                    {...links}
                                    value={instanceId}
                                    onChange={event => setInstanceId(event.target.value)}
                                >
                                    <option value="">Choose an instance</option>
                                    {(instances.data ?? []).map(item => (
                                        <option key={item.id} value={item.id}>{item.name}</option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                        <Field label="Label">
                            {links => (
                                <Input
                                    {...links}
                                    value={label}
                                    onChange={event => setLabel(event.target.value)}
                                    placeholder="Optional note"
                                />
                            )}
                        </Field>
                        <Field label="Volumes">
                            {links => (
                                <Input
                                    {...links}
                                    value={volumes}
                                    onChange={event => setVolumes(event.target.value)}
                                    placeholder="All volumes, or names separated by commas"
                                />
                            )}
                        </Field>
                        <Checkbox label="Protect" checked={protect} onChange={setProtect} />
                        <Button type="submit" tone="primary" icon="add" busy={createBackup.isPending}>
                            Back up
                        </Button>
                    </form>
                )}
                {canCreate && importing && (
                    <form
                        className="mb-4 grid gap-3 border-y border-rule py-4 sm:grid-cols-3"
                        onSubmit={(event: FormEvent) => {
                            event.preventDefault();
                            importBackup.mutate();
                        }}
                    >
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
                                    value={panelBackupId}
                                    onChange={event => setPanelBackupId(event.target.value)}
                                    required
                                />
                            )}
                        </Field>
                        <Field label="Server ID">
                            {links => (
                                <Input
                                    {...links}
                                    value={serverId}
                                    onChange={event => setServerId(event.target.value)}
                                    required
                                />
                            )}
                        </Field>
                        <Field label="Name">
                            {links => (
                                <Input
                                    {...links}
                                    value={name}
                                    onChange={event => setName(event.target.value)}
                                    required
                                />
                            )}
                        </Field>
                        <Field label="Recorded size">
                            {links => (
                                <Input
                                    {...links}
                                    type="number"
                                    min={0}
                                    value={size}
                                    onChange={event => setSize(event.target.value)}
                                    required
                                />
                            )}
                        </Field>
                        <Field label="Checksum">
                            {links => (
                                <Input
                                    {...links}
                                    value={checksum}
                                    onChange={event => setChecksum(event.target.value)}
                                    placeholder="sha1:..."
                                />
                            )}
                        </Field>
                        <Field label="Completed at">
                            {links => (
                                <Input
                                    {...links}
                                    value={completedAt}
                                    onChange={event => setCompletedAt(event.target.value)}
                                    required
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
                                <Select
                                    {...links}
                                    value={profile}
                                    onChange={event => setProfile(event.target.value)}
                                    required
                                >
                                    <option value="">Choose a source</option>
                                    {(sources.data ?? []).map(source => (
                                        <option key={source.reference} value={source.reference}>
                                            {source.origin === "workspace"
                                                ? source.name
                                                : `${source.name} (installation)`}
                                        </option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                        <Field label="Archive key">
                            {links => (
                                <Input
                                    {...links}
                                    value={key}
                                    onChange={event => setKey(event.target.value)}
                                    required
                                />
                            )}
                        </Field>
                        <div className="flex items-end">
                            <Checkbox label="Locked in the panel" checked={locked} onChange={setLocked} />
                        </div>
                        <div className="flex items-end sm:col-span-2">
                            <Button type="submit" tone="primary" busy={importBackup.isPending}>
                                Import backup
                            </Button>
                        </div>
                    </form>
                )}
                <div className="mb-3">
                    <Choice label="State" value={state} options={STATE_FILTERS} onChange={setState} />
                </div>
                {backups.error !== null && list.length === 0
                    && <Failure error={backups.error} subject="backups" retry={backups.refetch} />}
                {backups.isPending && <Pending />}
                {list.length === 0 && backups.isSuccess && (
                    <Empty title="No backups yet">
                        Choose an instance above to take its first verified backup.
                    </Empty>
                )}
                {list.length > 0 && (
                    <Ledger
                        label="Backups"
                        columns={["Instance", "Owner", "State", "Taken", "Size", "Protected", "Created", ""]}
                    >
                        {list.map(backup => (
                            <tr key={backup.id}>
                                <Cell>
                                    <span className="font-medium">{names.get(backup.instanceId) ?? backup.instanceId}</span>
                                    {backup.label !== undefined && (
                                        <span className="block text-note text-ink-mute">{backup.label}</span>
                                    )}
                                    {backup.volumes !== undefined && backup.volumes.length > 0 && (
                                        <span className="block text-note text-ink-mute">
                                            {`Volumes: ${backup.volumes.join(", ")}`}
                                        </span>
                                    )}
                                </Cell>
                                <Cell label="Owner">
                                    <span className="font-medium">{backup.owner === "external" ? "Panel" : "Runtime"}</span>
                                    {backup.owner === "external" && backup.externalName !== undefined && (
                                        <span className="block text-note text-ink-mute">{backup.externalName}</span>
                                    )}
                                </Cell>
                                <Cell label="State"><BackupState backup={backup} /></Cell>
                                <Cell label="Taken">
                                    {backup.owner === "external"
                                        ? (backup.externalPanel ?? "Panel")
                                        : (backup.running ? "Running" : "Stopped")}
                                </Cell>
                                <Cell label="Size">
                                    {backup.archiveSize === undefined
                                        ? "Unknown"
                                        : formatBytes(backup.archiveSize + (backup.manifestSize ?? 0))}
                                </Cell>
                                <Cell label="Protected">{backup.protected ? "Protected" : "No"}</Cell>
                                <Cell label="Created"><Moment at={backup.createdAt} /></Cell>
                                <Cell>
                                    <div className="flex flex-wrap justify-end gap-1">
                                        {backup.state === "available" && (
                                            <Button
                                                small
                                                tone="primary"
                                                onClick={() => {
                                                    setConfirmUnverified(false);
                                                    setRestoring(backup);
                                                }}
                                            >
                                                Restore
                                            </Button>
                                        )}
                                        {backup.owner === "external" && backup.state === "available" && canDelete && (
                                            <Button small tone="quiet" onClick={() => setHandingOver(backup)}>
                                                Hand over
                                            </Button>
                                        )}
                                        <Button
                                            small
                                            tone="quiet"
                                            onClick={() => protectBackup.mutate({backup, value: !backup.protected})}
                                        >
                                            {backup.protected ? "Unprotect" : "Protect"}
                                        </Button>
                                        {!backup.protected && (
                                            <Button
                                                small
                                                tone="danger"
                                                onClick={() => setDeleting(backup)}
                                            >
                                                Delete
                                            </Button>
                                        )}
                                    </div>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>

            {restoring !== undefined && (
                <Dialog
                    open
                    title="Restore this backup?"
                    summary={names.get(restoring.instanceId) ?? restoring.instanceId}
                    onClose={() => setRestoring(undefined)}
                >
                    <Form
                        action="Restore now"
                        busy={restoreBackup.isPending}
                        error={restoreBackup.error}
                        onSubmit={() => restoreBackup.mutate({backup: restoring, confirm: confirmUnverified})}
                        onCancel={() => setRestoring(undefined)}
                    >
                        <p className="text-ink-soft">
                            The instance is stopped, its data replaced with the verified archive, and its previous data
                            is kept until you accept the restore.
                        </p>
                        {restoring.owner === "external" && restoring.externalChecksum === undefined && (
                            <>
                                <p className="text-ink-soft">
                                    The panel recorded no checksum for this archive. Verify it against the panel before
                                    restoring, then confirm to use the archive anyway.
                                </p>
                                <Checkbox
                                    label="Restore without a panel checksum"
                                    checked={confirmUnverified}
                                    onChange={setConfirmUnverified}
                                />
                            </>
                        )}
                    </Form>
                </Dialog>
            )}
            {handingOver !== undefined && (
                <Dialog
                    open
                    title="Copy this panel backup into Runtime storage?"
                    summary={names.get(handingOver.instanceId) ?? handingOver.instanceId}
                    onClose={() => setHandingOver(undefined)}
                >
                    <Form
                        action="Hand over"
                        busy={handoverBackup.isPending}
                        error={handoverBackup.error}
                        onSubmit={() => handoverBackup.mutate(handingOver)}
                        onCancel={() => setHandingOver(undefined)}
                    >
                        <p className="text-ink-soft">
                            Runtime copies the archive and its verified file list into the backups profile and keeps
                            the original in the panel's storage. Retention then applies to the copy.
                        </p>
                    </Form>
                </Dialog>
            )}
            {deleting !== undefined && (
                <Dialog
                    open
                    title="Delete this backup?"
                    summary={names.get(deleting.instanceId) ?? deleting.instanceId}
                    onClose={() => setDeleting(undefined)}
                >
                    <Form
                        action="Delete backup"
                        tone="danger"
                        busy={deleteBackup.isPending}
                        error={deleteBackup.error}
                        onSubmit={() => deleteBackup.mutate(deleting)}
                        onCancel={() => setDeleting(undefined)}
                    >
                        <p className="text-ink-soft">
                            {deleting.owner === "external" ? EXTERNAL_DELETE_NOTE : RUNTIME_DELETE_NOTE}
                        </p>
                    </Form>
                </Dialog>
            )}

            <PolicySection policies={policies.data ?? []} loading={policies.isPending} error={policies.error} />

            <Section title="Restores" note="The replaced data is kept until a restore is accepted.">
                {restores.error !== null && (
                    <Failure error={restores.error} subject="restores" retry={restores.refetch} />
                )}
                {restores.isPending && <Pending rows={2} />}
                {restores.data !== undefined && restores.data.length === 0 && (
                    <Empty title="No restores">Restore an available backup to see its progress here.</Empty>
                )}
                {restores.data !== undefined && restores.data.length > 0 && (
                    <Ledger label="Restores" columns={["Instance", "State", "Started", "Finished", ""]}>
                        {restores.data.map(restore => (
                            <tr key={restore.id}>
                                <Cell>{names.get(restore.instanceId) ?? restore.instanceId}</Cell>
                                <Cell label="State">
                                    <span className="font-medium">{restore.state}</span>
                                    {restore.code !== undefined && (
                                        <span className="block text-note text-ink-mute">{restore.code}</span>
                                    )}
                                </Cell>
                                <Cell label="Started"><Moment at={restore.createdAt} /></Cell>
                                <Cell label="Finished">
                                    {restore.finishedAt === undefined ? "—" : <Moment at={restore.finishedAt} />}
                                </Cell>
                                <Cell>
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
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>

            <Section title="Batches" note="Fixed targets with a result for every instance.">
                {batches.data !== undefined && batches.data.length > 0 && (
                    <Ledger label="Backup batches" columns={["Action", "State", "Targets", "Created"]}>
                        {batches.data.map(batch => (
                            <tr key={batch.id}>
                                <Cell>{batch.action}</Cell>
                                <Cell label="State">{batch.state}</Cell>
                                <Cell label="Targets">{batch.items.length}</Cell>
                                <Cell label="Created"><Moment at={batch.createdAt} /></Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
                {batches.data !== undefined && batches.data.length === 0 && (
                    <Empty title="No batches">Use the CLI or API to back up or restore many instances at once.</Empty>
                )}
            </Section>
        </Page>
    );
}

function Metric({label, value}: {readonly label: string; readonly value: string}): ReactElement {
    return (
        <div>
            <dt className="text-note text-ink-mute">{label}</dt>
            <dd className="text-lead font-semibold">{value}</dd>
        </div>
    );
}

function PolicySection({
    policies,
    loading,
    error,
}: {
    readonly policies: readonly Policy[];
    readonly loading: boolean;
    readonly error: unknown;
}): ReactElement {
    const {id, can, tree} = useWorkspace();
    const client = useQueryClient();
    const rootId: string = tree.root?.scope.id ?? "";
    const [name, setName] = useState<string>("");
    const [instanceId, setInstanceId] = useState<string>("");
    const [days, setDays] = useState<number>(30);
    const [count, setCount] = useState<number>(10);
    const [exclude, setExclude] = useState<string>("");
    const [chosen, setChosen] = useState<string>("");
    const [reason, setReason] = useState<string>("");
    const [actionError, setActionError] = useState<unknown>(undefined);
    const [creating, setCreating] = useState<boolean>(false);
    const [scheduling, setScheduling] = useState<Policy | undefined>(undefined);

    const exemptions = useQuery({
        ...backupExemptionsQuery(id, chosen),
        enabled: chosen !== "",
    });

    const createPolicy = useMutation({
        mutationFn: () => settle(api.POST("/workspaces/{workspaceId}/backup-policies", {
            params: {path: {workspaceId: id}},
            body: {
                name,
                enabled: true,
                retentionDays: days,
                retentionCount: count,
                exclude: exclude.split(",").map(item => item.trim()).filter(item => item !== ""),
                protect: false,
                scopeId: rootId,
            },
        })),
        onSuccess: async () => {
            setActionError(undefined);
            setCreating(false);
            setName("");

            await client.invalidateQueries({queryKey: [id, "backup"]});
        },
        onError: error => setActionError(error),
    });

    const deletePolicy = useMutation({
        mutationFn: (policy: Policy) => settle(api.DELETE(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}",
            {params: {path: {workspaceId: id, backupPolicyId: policy.id}}},
        )),
        onSuccess: () => client.invalidateQueries({queryKey: [id, "backup"]}),
        onError: error => setActionError(error),
    });

    const addExemption = useMutation({
        mutationFn: async ({policy, instanceId}: {readonly policy: Policy; readonly instanceId: string}) => {
            await settle(api.POST(
                "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/exemptions",
                {params: {path: {workspaceId: id, backupPolicyId: policy.id}}, body: {instanceId, reason}},
            ));
        },
        onSuccess: async () => {
            setReason("");

            await client.invalidateQueries({queryKey: [id, "backup"]});
        },
        onError: error => setActionError(error),
    });

    const removeExemption = useMutation({
        mutationFn: ({policyId, exemptionId}: {readonly policyId: string; readonly exemptionId: string}) =>
            settle(api.DELETE(
                "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/exemptions/{exemptionId}",
                {params: {path: {workspaceId: id, backupPolicyId: policyId, exemptionId}}},
            )),
        onSuccess: () => client.invalidateQueries({queryKey: [id, "backup"]}),
        onError: error => setActionError(error),
    });

    const canManage: boolean = can("schedule.manage", {scopeId: rootId});

    return (
        <Section
            title="Backup policies"
            note="Policies on a workspace or group reach every instance in it. All add work; retention keeps the union."
            actions={canManage && (
                <Button icon="add" onClick={() => setCreating(!creating)}>New policy</Button>
            )}
        >
            <Refusal error={actionError} />
            {creating && canManage && (
                <form
                    className="mb-4 grid gap-3 sm:grid-cols-4"
                    onSubmit={(event: FormEvent) => {
                        event.preventDefault();

                        if (rootId === "") {
                            return;
                        }

                        createPolicy.mutate();
                    }}
                >
                    <Field label="Name">
                        {links => (
                            <Input {...links} value={name} onChange={event => setName(event.target.value)} required />
                        )}
                    </Field>
                    <Field label="Keep days">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                min={1}
                                max={3650}
                                value={days}
                                onChange={event => setDays(Number(event.target.value))}
                            />
                        )}
                    </Field>
                    <Field label="Keep count">
                        {links => (
                            <Input
                                {...links}
                                type="number"
                                min={1}
                                max={1000}
                                value={count}
                                onChange={event => setCount(Number(event.target.value))}
                            />
                        )}
                    </Field>
                    <Field label="Exclude, comma separated">
                        {links => (
                            <Input
                                {...links}
                                value={exclude}
                                onChange={event => setExclude(event.target.value)}
                                placeholder="logs/**, *.tmp"
                            />
                        )}
                    </Field>
                    <div className="sm:col-span-4">
                        <Button type="submit" tone="primary" busy={createPolicy.isPending}>Save policy</Button>
                    </div>
                </form>
            )}
            {error !== null && <Failure error={error} subject="backup policies" />}
            {loading && <Pending rows={2} />}
            {policies.length === 0 && !loading && (
                <Empty title="No backup policies">
                    A workspace policy sets retention and exclusions for every instance.
                </Empty>
            )}
            {policies.length > 0 && (
                <Ledger
                    label="Backup policies"
                    columns={["Name", "Enabled", "Keep days", "Keep count", "Protect", "Schedule", ""]}
                >
                    {policies.map(policy => (
                        <tr key={policy.id}>
                            <Cell>
                                <span className="font-medium">{policy.name}</span>
                                {policy.exclude.length > 0 && (
                                    <span className="block text-note text-ink-mute">
                                        Excludes {policy.exclude.join(", ")}
                                    </span>
                                )}
                            </Cell>
                            <Cell label="Enabled">{policy.enabled ? "Yes" : "No"}</Cell>
                            <Cell label="Keep days">{policy.retentionDays}</Cell>
                            <Cell label="Keep count">{policy.retentionCount}</Cell>
                            <Cell label="Protect">{policy.protect ? "Yes" : "No"}</Cell>
                            <Cell label="Schedule">
                                {policy.schedule === undefined
                                    ? <span className="text-ink-mute">Manual</span>
                                    : (
                                        <>
                                            <span className="font-mono text-code">{policy.schedule.cron}</span>
                                            <span className="block text-note text-ink-mute">
                                                {policy.schedule.timeZone}
                                                {policy.schedule.enabled ? "" : " · disabled"}
                                            </span>
                                            {policy.schedule.nextRunAt !== undefined && (
                                                <span className="block text-note text-ink-mute">
                                                    Next <Moment at={policy.schedule.nextRunAt} />
                                                </span>
                                            )}
                                        </>
                                    )}
                            </Cell>
                            <Cell>
                                <div className="flex flex-wrap justify-end gap-1">
                                    {canManage && (
                                        <Button small tone="quiet" onClick={() => setScheduling(policy)}>
                                            Schedule
                                        </Button>
                                    )}
                                    <Button small tone="quiet" onClick={() => setChosen(policy.id)}>Exemptions</Button>
                                    {canManage && (
                                        <Button small tone="danger" onClick={() => deletePolicy.mutate(policy)}>
                                            Delete
                                        </Button>
                                    )}
                                </div>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            {scheduling !== undefined && (
                <ScheduleDialog policy={scheduling} onClose={() => setScheduling(undefined)} />
            )}
            {chosen !== "" && (
                <div className="mt-5">
                    <h3 className="text-base font-semibold">Exemptions</h3>
                    {exemptions.data !== undefined && exemptions.data.length > 0 && (
                        <ul className="mt-2 border-t border-rule">
                            {exemptions.data.map(exemption => (
                                <li key={exemption.id} className="flex items-center gap-3 border-b border-rule py-2">
                                    <span className="min-w-0 flex-1">
                                        <span className="font-medium">{exemption.instanceName}</span>
                                        <span className="block text-note text-ink-mute">{exemption.reason}</span>
                                    </span>
                                    {canManage && (
                                        <Button
                                            small
                                            tone="quiet"
                                            onClick={() => removeExemption.mutate({
                                                policyId: chosen,
                                                exemptionId: exemption.id,
                                            })}
                                        >
                                            Remove
                                        </Button>
                                    )}
                                </li>
                            ))}
                        </ul>
                    )}
                    {canManage && (
                        <form
                            className="mt-3 flex flex-wrap items-end gap-2"
                            onSubmit={(event: FormEvent) => {
                                event.preventDefault();

                                const policy = policies.find(item => item.id === chosen);

                                if (policy === undefined) {
                                    return;
                                }

                                if (instanceId !== "") {
                                    addExemption.mutate({policy, instanceId});
                                }
                            }}
                        >
                            <Field label="Instance ID">
                                {links => (
                                    <Input
                                        {...links}
                                        value={instanceId}
                                        onChange={event => setInstanceId(event.target.value)}
                                    />
                                )}
                            </Field>
                            <Field label="Reason">
                                {links => (
                                    <Input
                                        {...links}
                                        value={reason}
                                        onChange={event => setReason(event.target.value)}
                                    />
                                )}
                            </Field>
                            <Button type="submit" busy={addExemption.isPending}>
                                Add exemption
                            </Button>

                        </form>
                    )}
                </div>
            )}
        </Section>
    );
}

function ScheduleDialog({policy, onClose}: {readonly policy: Policy; readonly onClose: () => void}): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const [cron, setCron] = useState(policy.schedule?.cron ?? "0 3 * * *");
    const [timeZone, setTimeZone] = useState(policy.schedule?.timeZone ?? "UTC");
    const [enabled, setEnabled] = useState(policy.schedule?.enabled ?? true);
    const [missedRun, setMissedRun] = useState<"skip" | "run_once">(policy.schedule?.missedRun ?? "skip");
    const [overlap, setOverlap] = useState<"skip" | "cancel">(policy.schedule?.overlap ?? "skip");

    const refresh = async (): Promise<void> => {
        await client.invalidateQueries({queryKey: [id, "backup"]});
    };

    const save = useMutation({
        mutationFn: () => settle(api.PUT(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/schedule",
            {
                params: {path: {workspaceId: id, backupPolicyId: policy.id}},
                body: {cron, timeZone, enabled, missedRun, overlap},
            },
        )),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    const remove = useMutation({
        mutationFn: () => settle(api.DELETE(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/schedule",
            {params: {path: {workspaceId: id, backupPolicyId: policy.id}}},
        )),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    const error = save.error ?? remove.error;

    return (
        <Dialog
            open
            title="Backup schedule"
            summary={policy.name}
            onClose={onClose}
        >
            <Form
                action="Save schedule"
                busy={save.isPending || remove.isPending}
                error={error}
                onSubmit={() => save.mutate()}
                onCancel={onClose}
            >
                <Field label="Cron expression" hint="Five fields: minute, hour, day of month, month, day of week.">
                    {links => (
                        <Input
                            {...links}
                            value={cron}
                            onChange={event => setCron(event.target.value)}
                            placeholder="0 3 * * *"
                            code
                            required
                        />
                    )}
                </Field>
                <Field label="Time zone" hint="An IANA name such as Australia/Brisbane or Europe/Berlin.">
                    {links => (
                        <Input
                            {...links}
                            value={timeZone}
                            onChange={event => setTimeZone(event.target.value)}
                            placeholder="UTC"
                            required
                        />
                    )}
                </Field>
                <Checkbox label="Enabled" checked={enabled} onChange={setEnabled} />
                <Field label="When an occurrence is missed">
                    {links => (
                        <Select
                            {...links}
                            value={missedRun}
                            onChange={event => setMissedRun(event.target.value as "skip" | "run_once")}
                        >
                            <option value="skip">Skip it</option>
                            <option value="run_once">Run one catch-up backup</option>
                        </Select>
                    )}
                </Field>
                <Field label="When an earlier backup is unfinished">
                    {links => (
                        <Select
                            {...links}
                            value={overlap}
                            onChange={event => setOverlap(event.target.value as "skip" | "cancel")}
                        >
                            <option value="skip">Skip this occurrence</option>
                            <option value="cancel">Cancel the earlier backup</option>
                        </Select>
                    )}
                </Field>
                {policy.schedule !== undefined && (
                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-rule pt-3">
                        <span className="text-note text-ink-mute">
                            {policy.schedule.nextRunAt === undefined
                                ? "No next run while disabled."
                                : <>Next run <Moment at={policy.schedule.nextRunAt} />.</>}
                        </span>
                        <Button
                            small
                            tone="danger"
                            busy={remove.isPending}
                            onClick={() => remove.mutate()}
                        >
                            Remove schedule
                        </Button>
                    </div>
                )}
            </Form>
        </Dialog>
    );
}
