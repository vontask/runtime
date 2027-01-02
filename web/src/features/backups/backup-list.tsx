import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle} from "@/api/client";
import {backupsQuery} from "@/api/queries";
import {formatBytes} from "@/features/configuration/layers";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Choice, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {DeleteDialog, HandoverDialog, RestoreDialog, type Backup} from "./backup-dialogs";

const STATE_FILTERS = [
    {value: "all", label: "All"},
    {value: "available", label: "Available"},
    {value: "failed", label: "Failed"},
] as const;

type StateFilter = (typeof STATE_FILTERS)[number]["value"];
type IntentKind = "restore" | "handover" | "delete";

interface Intent {
    readonly kind: IntentKind;
    readonly backup: Backup;
}

const DIALOGS = {restore: RestoreDialog, handover: HandoverDialog, delete: DeleteDialog} as const;

function toneOf(state: Backup["state"]): StatusTone {
    switch (state) {
        case "available":
            return "settled";
        case "failed":
        case "missing":
            return "failed";
        case "archived":
            return "idle";
        default:
            return "moving";
    }
}

function capitalise(word: string): string {
    return word.charAt(0).toUpperCase() + word.slice(1).replaceAll("_", " ");
}

export function BackupList({names}: {readonly names: ReadonlyMap<string, string>}): ReactElement {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [state, setState] = useState<StateFilter>("all");
    const [search, setSearch] = useState("");
    const [intent, setIntent] = useState<Intent>();
    const backups = useQuery(backupsQuery(id, state === "all" ? {} : {state}));
    const deletable: boolean = can("backup.delete") || can("backup.delete", {scopeId: ""});

    const protection = useMutation({
        mutationFn: (backup: Backup) => settle(api.POST("/workspaces/{workspaceId}/backups/{backupId}/protect", {
            params: {path: {workspaceId: id, backupId: backup.id}},
            body: {protected: !backup.protected},
        })),
        onSuccess: () => client.invalidateQueries({queryKey: [id, "backup"]}),
        onError: error => announce(error.message, true),
    });

    const needle: string = search.trim().toLowerCase();
    const all: readonly Backup[] = backups.data ?? [];

    const list: readonly Backup[] = all.filter(backup => [
        names.get(backup.instanceId) ?? backup.instanceId,
        backup.label ?? "",
        backup.externalName ?? "",
    ].some(text => text.toLowerCase().includes(needle)));

    const Selected = intent === undefined ? undefined : DIALOGS[intent.kind];

    return (
        <>
            <div className="mb-3 flex flex-wrap items-center gap-3">
                <Input
                    type="search"
                    aria-label="Search backups"
                    placeholder="Search by instance or label"
                    value={search}
                    className="max-w-72"
                    onChange={event => setSearch(event.target.value)}
                />
                <Choice label="State" value={state} options={STATE_FILTERS} onChange={setState} />
            </div>
            {backups.error !== null && all.length === 0
                && <Failure error={backups.error} subject="backups" retry={backups.refetch} />}
            {backups.isPending && <Pending />}
            {backups.isSuccess && all.length === 0 && state === "all" && (
                <Empty title="No backups yet">Back up an instance to keep a verified copy of its data.</Empty>
            )}
            {backups.isSuccess && list.length === 0 && (all.length > 0 || state !== "all") && (
                <Empty
                    title="No backups match"
                    action={(
                        <Button
                            onClick={() => {
                                setSearch("");
                                setState("all");
                            }}
                        >
                            Clear filters
                        </Button>
                    )}
                />
            )}
            {list.length > 0 && (
                <Ledger label="Backups" columns={["Instance", "State", "Held by", "Size", "Created", ""]}>
                    {list.map(backup => {
                        const instance: string = names.get(backup.instanceId) ?? backup.instanceId;
                        const external: boolean = backup.owner === "external";
                        const available: boolean = backup.state === "available";

                        return (
                            <tr key={backup.id}>
                                <Cell>
                                    <span className="font-medium">{instance}</span>
                                    {backup.protected && (
                                        <span className="ml-2 text-note text-ink-mute">Protected</span>
                                    )}
                                    {backup.label !== undefined && (
                                        <span className="block text-note text-ink-mute">{backup.label}</span>
                                    )}
                                    {backup.volumes !== undefined && backup.volumes.length > 0 && (
                                        <span className="block text-note text-ink-mute">
                                            Volumes: {backup.volumes.join(", ")}
                                        </span>
                                    )}
                                </Cell>
                                <Cell label="State">
                                    <Status tone={toneOf(backup.state)}>{capitalise(backup.state)}</Status>
                                    {backup.code !== undefined && (
                                        <span className="block text-note text-ink-mute">{backup.code}</span>
                                    )}
                                </Cell>
                                <Cell label="Held by">
                                    {external ? capitalise(backup.externalPanel ?? "panel") : "Runtime"}
                                    <span className="block text-note text-ink-mute">
                                        {external
                                            ? backup.externalName
                                            : (backup.running ? "Taken while running" : "Taken while stopped")}
                                    </span>
                                </Cell>
                                <Cell label="Size">
                                    {backup.archiveSize === undefined
                                        ? "Unknown"
                                        : formatBytes(backup.archiveSize + (backup.manifestSize ?? 0))}
                                </Cell>
                                <Cell label="Created"><Moment at={backup.createdAt} /></Cell>
                                <Cell>
                                    <div className="flex justify-end gap-1">
                                        {available && (
                                            <Button small onClick={() => setIntent({kind: "restore", backup})}>
                                                Restore
                                            </Button>
                                        )}
                                        <Menu trigger={(
                                            <Button
                                                small
                                                tone="quiet"
                                                icon="more"
                                                aria-label={`Actions for the backup of ${instance}`}
                                            />
                                        )}>
                                            <Item icon="lock" onSelect={() => protection.mutate(backup)}>
                                                {backup.protected ? "Remove protection" : "Protect"}
                                            </Item>
                                            {external && available && deletable && (
                                                <Item
                                                    icon="copy"
                                                    onSelect={() => setIntent({kind: "handover", backup})}
                                                >
                                                    Hand over to Runtime
                                                </Item>
                                            )}
                                            <Divider />
                                            <Item
                                                icon="remove"
                                                danger
                                                disabled={backup.protected}
                                                note={backup.protected ? "Remove protection first." : undefined}
                                                onSelect={() => setIntent({kind: "delete", backup})}
                                            >
                                                Delete
                                            </Item>
                                        </Menu>
                                    </div>
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            {intent !== undefined && Selected !== undefined && (
                <Selected
                    backup={intent.backup}
                    instance={names.get(intent.backup.instanceId) ?? intent.backup.instanceId}
                    onClose={() => setIntent(undefined)}
                />
            )}
        </>
    );
}
