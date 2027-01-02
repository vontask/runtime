import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {backupExemptionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Failure, Pending, Refusal} from "@/ui/notice";

import {InstanceField} from "./backup-dialogs";

export type Policy = Schema<"BackupPolicy">;
type MissedRun = "skip" | "run_once";
type Overlap = "skip" | "cancel";

interface PolicyProps {
    readonly policy: Policy;
    readonly onClose: () => void;
}

function useRefresh(): () => Promise<void> {
    const {id} = useWorkspace();
    const client = useQueryClient();

    return () => client.invalidateQueries({queryKey: [id, "backup"]});
}

export function PolicyDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id, tree} = useWorkspace();
    const refresh = useRefresh();
    const rootId: string = tree.root?.scope.id ?? "";
    const [name, setName] = useState("");
    const [days, setDays] = useState(30);
    const [count, setCount] = useState(10);
    const [exclude, setExclude] = useState("");

    const creation = useMutation({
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
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog open title="New backup policy" summary="Applies to every instance in the workspace." onClose={onClose}>
            <Form
                action="Save policy"
                busy={creation.isPending}
                blocked={name.trim() === "" || rootId === ""}
                error={creation.error}
                onSubmit={() => creation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input {...links} autoFocus value={name} onChange={event => setName(event.target.value)} />
                    )}
                </Field>
                <div className="grid grid-cols-2 gap-3">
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
                </div>
                <Field label="Exclude, comma separated">
                    {links => (
                        <Input
                            {...links}
                            code
                            value={exclude}
                            placeholder="logs/**, *.tmp"
                            onChange={event => setExclude(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

export function ScheduleDialog({policy, onClose}: PolicyProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();
    const [cron, setCron] = useState(policy.schedule?.cron ?? "0 3 * * *");
    const [timeZone, setTimeZone] = useState(policy.schedule?.timeZone ?? "UTC");
    const [enabled, setEnabled] = useState(policy.schedule?.enabled ?? true);
    const [missedRun, setMissedRun] = useState<MissedRun>(policy.schedule?.missedRun ?? "skip");
    const [overlap, setOverlap] = useState<Overlap>(policy.schedule?.overlap ?? "skip");
    const params = {path: {workspaceId: id, backupPolicyId: policy.id}};

    async function finish(): Promise<void> {
        await refresh();
        onClose();
    }

    const save = useMutation({
        mutationFn: () => settle(api.PUT(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/schedule",
            {params, body: {cron, timeZone, enabled, missedRun, overlap}},
        )),
        onSuccess: finish,
    });

    const remove = useMutation({
        mutationFn: () => settle(api.DELETE(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/schedule",
            {params},
        )),
        onSuccess: finish,
    });

    return (
        <Dialog open title="Backup schedule" summary={policy.name} onClose={onClose}>
            <Form
                action="Save schedule"
                busy={save.isPending || remove.isPending}
                blocked={cron.trim() === "" || timeZone.trim() === ""}
                error={save.error ?? remove.error}
                onSubmit={() => save.mutate()}
                onCancel={onClose}
            >
                <Field label="Cron expression" hint="Minute, hour, day of month, month, day of week.">
                    {links => (
                        <Input
                            {...links}
                            code
                            value={cron}
                            placeholder="0 3 * * *"
                            onChange={event => setCron(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Time zone" hint="Such as Australia/Brisbane or Europe/Berlin.">
                    {links => (
                        <Input
                            {...links}
                            value={timeZone}
                            placeholder="UTC"
                            onChange={event => setTimeZone(event.target.value)}
                        />
                    )}
                </Field>
                <Checkbox label="Enabled" checked={enabled} onChange={setEnabled} />
                <Field label="When a run is missed">
                    {links => (
                        <Select
                            {...links}
                            value={missedRun}
                            onChange={event => setMissedRun(event.target.value as MissedRun)}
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
                            onChange={event => setOverlap(event.target.value as Overlap)}
                        >
                            <option value="skip">Skip this run</option>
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
                        <Button small tone="danger" busy={remove.isPending} onClick={() => remove.mutate()}>
                            Remove schedule
                        </Button>
                    </div>
                )}
            </Form>
        </Dialog>
    );
}

export function ExemptionDialog(
    {policy, manageable, instances, onClose}: PolicyProps & {
        readonly manageable: boolean;
        readonly instances: readonly Schema<"Instance">[];
    },
): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();
    const exemptions = useQuery(backupExemptionsQuery(id, policy.id));
    const [instanceId, setInstanceId] = useState("");
    const [reason, setReason] = useState("");

    const addition = useMutation({
        mutationFn: () => settle(api.POST(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/exemptions",
            {params: {path: {workspaceId: id, backupPolicyId: policy.id}}, body: {instanceId, reason}},
        )),
        onSuccess: async () => {
            setInstanceId("");
            setReason("");

            await refresh();
        },
    });

    const removal = useMutation({
        mutationFn: (exemptionId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/exemptions/{exemptionId}",
            {params: {path: {workspaceId: id, backupPolicyId: policy.id, exemptionId}}},
        )),
        onSuccess: refresh,
    });

    return (
        <Dialog open title="Exemptions" summary={`Instances that ${policy.name} leaves out.`} onClose={onClose}>
            <div className="grid min-h-0 gap-4 overflow-y-auto px-5 pt-1 pb-5">
                {exemptions.isPending && <Pending rows={2} />}
                {exemptions.error !== null && <Failure error={exemptions.error} subject="exemptions" />}
                {exemptions.data?.length === 0 && <p className="text-ink-mute">No instance is exempt.</p>}
                {exemptions.data !== undefined && exemptions.data.length > 0 && (
                    <ul className="border-t border-rule">
                        {exemptions.data.map(exemption => (
                            <li key={exemption.id} className="flex items-center gap-3 border-b border-rule py-2">
                                <span className="min-w-0 flex-1">
                                    <span className="font-medium">{exemption.instanceName}</span>
                                    <span className="block text-note text-ink-mute">{exemption.reason}</span>
                                </span>
                                {manageable && (
                                    <Button small tone="quiet" onClick={() => removal.mutate(exemption.id)}>
                                        Remove
                                    </Button>
                                )}
                            </li>
                        ))}
                    </ul>
                )}
                <Refusal error={removal.error ?? addition.error} />
                {manageable && (
                    <form
                        className="grid gap-3"
                        onSubmit={event => {
                            event.preventDefault();

                            if (instanceId !== "") {
                                addition.mutate();
                            }
                        }}
                    >
                        <InstanceField instances={instances} value={instanceId} onChange={setInstanceId} />
                        <Field label="Reason">
                            {links => (
                                <Input {...links} value={reason} onChange={event => setReason(event.target.value)} />
                            )}
                        </Field>
                        <Button
                            type="submit"
                            className="justify-self-start"
                            busy={addition.isPending}
                            disabled={instanceId === ""}
                        >
                            Add exemption
                        </Button>
                    </form>
                )}
            </div>
        </Dialog>
    );
}

export function PolicyDeletionDialog({policy, onClose}: PolicyProps): ReactElement {
    const {id} = useWorkspace();
    const refresh = useRefresh();

    const removal = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/backup-policies/{backupPolicyId}", {
            params: {path: {workspaceId: id, backupPolicyId: policy.id}},
        })),
        onSuccess: async () => {
            await refresh();
            onClose();
        },
    });

    return (
        <Dialog open title={`Delete the policy ${policy.name}?`} onClose={onClose}>
            <Form
                action="Delete policy"
                tone="danger"
                busy={removal.isPending}
                error={removal.error}
                onSubmit={() => removal.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    Its schedule and retention stop applying. Backups that already exist are not deleted by this.
                </p>
            </Form>
        </Dialog>
    );
}
