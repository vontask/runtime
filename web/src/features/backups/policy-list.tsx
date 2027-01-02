import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {backupPoliciesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Cell, Ledger} from "@/ui/ledger";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";

import {ExemptionDialog, PolicyDeletionDialog, ScheduleDialog, type Policy} from "./policy-dialogs";

interface Intent {
    readonly kind: "schedule" | "exemptions" | "delete";
    readonly policy: Policy;
}

export function PolicyList({instances}: {readonly instances: readonly Schema<"Instance">[]}): ReactElement {
    const {id, can, tree} = useWorkspace();
    const policies = useQuery(backupPoliciesQuery(id));
    const [intent, setIntent] = useState<Intent>();
    const manageable: boolean = can("schedule.manage", {scopeId: tree.root?.scope.id ?? ""});
    const close = (): void => setIntent(undefined);

    return (
        <>
            <p className="mb-3 max-w-2xl text-ink-mute">
                A policy on the workspace or a group covers every instance in it. Where several apply, a backup is kept
                while any of them keeps it.
            </p>
            {policies.error !== null && (
                <Failure error={policies.error} subject="backup policies" retry={policies.refetch} />
            )}
            {policies.isPending && <Pending rows={2} />}
            {policies.data?.length === 0 && (
                <Empty title="No backup policies">
                    A policy sets how long backups are kept, what they leave out, and when they run.
                </Empty>
            )}
            {policies.data !== undefined && policies.data.length > 0 && (
                <Ledger label="Backup policies" columns={["Name", "Keeps", "Schedule", ""]}>
                    {policies.data.map(policy => (
                        <tr key={policy.id}>
                            <Cell>
                                <span className="font-medium">{policy.name}</span>
                                {!policy.enabled && <span className="ml-2 text-note text-ink-mute">Disabled</span>}
                                {policy.protect && <span className="ml-2 text-note text-ink-mute">Protects</span>}
                                {policy.exclude.length > 0 && (
                                    <span className="block text-note text-ink-mute">
                                        Excludes {policy.exclude.join(", ")}
                                    </span>
                                )}
                            </Cell>
                            <Cell label="Keeps">{policy.retentionDays} days, {policy.retentionCount} backups</Cell>
                            <Cell label="Schedule">
                                {policy.schedule === undefined
                                    ? <span className="text-ink-mute">Manual</span>
                                    : (
                                        <>
                                            <span className="font-mono text-code">{policy.schedule.cron}</span>
                                            <span className="block text-note text-ink-mute">
                                                {policy.schedule.timeZone}
                                                {policy.schedule.enabled ? "" : " · disabled"}
                                                {policy.schedule.nextRunAt !== undefined && (
                                                    <> · next <Moment at={policy.schedule.nextRunAt} /></>
                                                )}
                                            </span>
                                        </>
                                    )}
                            </Cell>
                            <Cell>
                                <div className="flex justify-end gap-1">
                                    {manageable && (
                                        <Button small onClick={() => setIntent({kind: "schedule", policy})}>
                                            Schedule
                                        </Button>
                                    )}
                                    <Menu trigger={(
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="more"
                                            aria-label={`Actions for ${policy.name}`}
                                        />
                                    )}>
                                        <Item icon="exclusion" onSelect={() => setIntent({kind: "exemptions", policy})}>
                                            Exemptions
                                        </Item>
                                        {manageable && (
                                            <>
                                                <Divider />
                                                <Item
                                                    icon="remove"
                                                    danger
                                                    onSelect={() => setIntent({kind: "delete", policy})}
                                                >
                                                    Delete policy
                                                </Item>
                                            </>
                                        )}
                                    </Menu>
                                </div>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            {intent?.kind === "schedule" && <ScheduleDialog policy={intent.policy} onClose={close} />}
            {intent?.kind === "delete" && <PolicyDeletionDialog policy={intent.policy} onClose={close} />}
            {intent?.kind === "exemptions" && (
                <ExemptionDialog
                    policy={intent.policy}
                    manageable={manageable}
                    instances={instances}
                    onClose={close}
                />
            )}
        </>
    );
}
