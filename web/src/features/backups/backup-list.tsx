import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle} from "@/api/client";
import {backupsQuery} from "@/api/queries";
import {formatBytes} from "@/features/configuration/layers";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {DetailPane, ListDetail} from "@/ui/detail-pane";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice} from "@/ui/field";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {explainCode} from "./backup-codes";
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

function describeColumns(
    nameOf: (backup: Backup) => string,
    onRestore: (backup: Backup) => void,
    onOpen: (backup: Backup) => void,
): readonly Column<Backup>[] {
    return [
        {
            key: "instance",
            label: "Instance",
            sort: nameOf,
            render: backup => (
                <>
                    <button
                        type="button"
                        onClick={() => onOpen(backup)}
                        className="text-left font-medium decoration-edge underline-offset-3 hover:underline"
                    >
                        {nameOf(backup)}
                    </button>
                    {backup.protected && <span className="ml-2 text-note text-ink-mute">Protected</span>}
                    {backup.label !== undefined && (
                        <span className="block text-note text-ink-mute">{backup.label}</span>
                    )}
                    {backup.volumes !== undefined && backup.volumes.length > 0 && (
                        <span className="block text-note text-ink-mute">Volumes: {backup.volumes.join(", ")}</span>
                    )}
                </>
            ),
        },
        {
            key: "state",
            label: "State",
            sort: backup => backup.state,
            render: backup => (
                <>
                    <Status tone={toneOf(backup.state)}>{capitalise(backup.state)}</Status>
                    {backup.code !== undefined && (
                        <span className="block text-note text-ink-mute">{explainCode(backup.code)}</span>
                    )}
                </>
            ),
        },
        {
            key: "holder",
            label: "Held by",
            above: "lg",
            sort: backup => backup.owner,
            render: backup => {
                const external: boolean = backup.owner === "external";

                return (
                    <>
                        {external ? capitalise(backup.externalPanel ?? "panel") : "Runtime"}
                        <span className="block text-note text-ink-mute">
                            {external
                                ? backup.externalName
                                : (backup.running ? "Taken while running" : "Taken while stopped")}
                        </span>
                    </>
                );
            },
        },
        {
            key: "size",
            label: "Size",
            numeric: true,
            sort: backup => backup.archiveSize,
            render: backup => backup.archiveSize === undefined
                ? "Unknown"
                : formatBytes(backup.archiveSize + (backup.manifestSize ?? 0)),
        },
        {
            key: "created",
            label: "Created",
            sort: backup => backup.createdAt,
            render: backup => <Moment at={backup.createdAt} />,
        },
        {
            key: "restore",
            label: "",
            render: backup => backup.state === "available" && (
                <Button small onClick={() => onRestore(backup)}>Restore</Button>
            ),
        },
    ];
}

interface DetailProps {
    readonly backup: Backup;
    readonly instance: string;
    readonly menu: ReactElement;
    readonly onRestore: () => void;
    readonly onClose: () => void;
}

function BackupDetail({backup, instance, menu, onRestore, onClose}: DetailProps): ReactElement {
    const {slug} = useWorkspace();
    const {state, code, owner, archiveSize, manifestSize = 0, createdAt, volumes = [], label} = backup;

    return (
        <DetailPane
            title={instance}
            summary={label}
            footer={(
                <>
                    <Menu trigger={<Button icon="more" aria-label="Backup actions">Actions</Button>}>{menu}</Menu>
                    {state === "available" && <Button tone="primary" onClick={onRestore}>Restore</Button>}
                </>
            )}
            onClose={onClose}
        >
            <dl className="border-t border-edge [&>div]:grid [&>div]:grid-cols-[7rem_minmax(0,1fr)] [&>div]:gap-3 [&>div]:border-b [&>div]:border-rule [&>div]:py-2.5 [&_dt]:text-ink-mute">
                <div>
                    <dt>State</dt>
                    <dd>
                        <Status tone={toneOf(state)}>{capitalise(state)}</Status>
                        {code !== undefined && <span className="block text-note text-ink-mute">{explainCode(code)}</span>}
                    </dd>
                </div>
                <div>
                    <dt>Held by</dt>
                    <dd>{owner === "external" ? capitalise(backup.externalPanel ?? "panel") : "Runtime"}</dd>
                </div>
                <div>
                    <dt>Size</dt>
                    <dd>{archiveSize === undefined ? "Unknown" : formatBytes(archiveSize + manifestSize)}</dd>
                </div>
                <div><dt>Created</dt><dd><Moment at={createdAt} /></dd></div>
                <div><dt>Volumes</dt><dd>{volumes.length === 0 ? "Server files" : volumes.join(", ")}</dd></div>
                <div><dt>Protected</dt><dd>{backup.protected ? "Yes, it cannot be deleted" : "No"}</dd></div>
            </dl>
            <Link
                to="/$workspace/instances/$instanceId"
                params={{workspace: slug, instanceId: backup.instanceId}}
                search={previous => ({env: previous.env})}
                className="w-fit underline decoration-edge underline-offset-3"
            >
                Open the instance
            </Link>
        </DetailPane>
    );
}

interface ListProps {
    readonly names: ReadonlyMap<string, string>;
    /** Limits the list to the backups of one instance. */
    readonly instanceId: string | undefined;
    /** Lists the backups of every instance again. */
    readonly onWiden: () => void;
}

export function BackupList({names, instanceId, onWiden}: ListProps): ReactElement {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [state, setState] = useState<StateFilter>("all");
    const [search, setSearch] = useState("");
    const [intent, setIntent] = useState<Intent>();

    const backups = useQuery(backupsQuery(id, {
        ...(state === "all" ? {} : {state}),
        ...(instanceId === undefined ? {} : {instanceId}),
    }));

    const [opened, setOpenedId] = useState<string>();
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

    function nameOf(backup: Backup): string {
        return names.get(backup.instanceId) ?? backup.instanceId;
    }

    function drawMenu(backup: Backup): ReactElement {
        return (
            <>
                <Item icon="lock" onSelect={() => protection.mutate(backup)}>
                    {backup.protected ? "Remove protection" : "Protect"}
                </Item>
                {backup.owner === "external" && backup.state === "available" && deletable && (
                    <Item icon="copy" onSelect={() => setIntent({kind: "handover", backup})}>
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
            </>
        );
    }

    const chosen: Backup | undefined = all.find(backup => backup.id === opened);
    const Selected = intent === undefined ? undefined : DIALOGS[intent.kind];

    return (
        <>
            <Toolbar label="Find backups">
                <SearchField
                    label="Search backups"
                    placeholder="Instance or label"
                    value={search}
                    onChange={setSearch}
                />
                <Choice label="State" value={state} options={STATE_FILTERS} onChange={setState} />
                {instanceId !== undefined && (
                    <span className="flex items-center gap-1 text-ink-soft">
                        Only {names.get(instanceId) ?? "one instance"}
                        <Button small tone="quiet" onClick={onWiden}>Show all instances</Button>
                    </span>
                )}
            </Toolbar>
            <ListDetail
                name="backups"
                label="Backup details"
                detail={chosen === undefined ? undefined : (
                    <BackupDetail
                        backup={chosen}
                        instance={nameOf(chosen)}
                        menu={drawMenu(chosen)}
                        onRestore={() => setIntent({kind: "restore", backup: chosen})}
                        onClose={() => setOpenedId(undefined)}
                    />
                )}
                onClose={() => setOpenedId(undefined)}
            >
                {backups.error !== null && all.length === 0
                    && <Failure error={backups.error} subject="backups" retry={backups.refetch} />}
                {backups.isPending && <Pending />}
                {backups.isSuccess && all.length === 0 && state === "all" && (
                    <Empty title={instanceId === undefined ? "No backups yet" : "This instance has no backups yet"}>
                        Back up an instance to keep a verified copy of its data.
                    </Empty>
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
                    <DataTable
                        label="Backups"
                        rows={list}
                        columns={describeColumns(
                            nameOf,
                            backup => setIntent({kind: "restore", backup}),
                            backup => setOpenedId(backup.id),
                        )}
                        identify={backup => backup.id}
                        describe={backup => `the backup of ${nameOf(backup)}`}
                        order="-created"
                        menu={drawMenu}
                    />
                )}
            </ListDetail>
            {intent !== undefined && Selected !== undefined && (
                <Selected
                    backup={intent.backup}
                    instance={nameOf(intent.backup)}
                    onClose={() => setIntent(undefined)}
                />
            )}
        </>
    );
}
