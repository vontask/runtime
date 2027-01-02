import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Scope} from "@/api/access";
import {formerScopesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {DeleteDialog, RestoreDialog} from "@/features/scopes/archive-dialogs";
import {findBlocker, findUsed, listArchives, useFormer} from "@/features/scopes/former";
import {DataTable} from "@/ui/data-table";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

interface Intent {
    readonly kind: "restore" | "delete";
    readonly scope: Scope;
}

/** Applications and groups that are out of use, each of which can be restored or deleted for good. */
export function ArchivePanel(): ReactElement {
    const {id, can, findScope} = useWorkspace();
    const [intent, setDialogIntent] = useState<Intent>();
    const [search, setSearchText] = useState("");
    const query = useQuery(formerScopesQuery(id));
    const former = useFormer();
    const archives: readonly Scope[] = listArchives(former);

    function manages({kind, id: scopeId}: Scope): boolean {
        const place = {scopeId: findUsed(former, known => findScope(known) !== undefined, scopeId)};

        // Whoever manages groups may also do this to one in which nothing lives.
        const vacant: boolean = kind === "group"
            && ![...former.values()].some(item => item.parentId === scopeId && item.deletedAt === undefined);

        return place.scopeId !== undefined && (can("scope.manage", place) || (vacant && can("group.manage", place)));
    }

    function close(): void {
        setDialogIntent(undefined);
    }

    if (query.error !== null) {
        return <Failure error={query.error} subject="the archive" retry={query.refetch} />;
    }

    if (query.isPending) {
        return <Pending rows={3} />;
    }

    if (archives.length === 0) {
        return (
            <Empty title="Nothing is archived">
                Archive an application or group that you no longer run from its menu. It leaves every list, and its
                settings and history wait here until you restore or delete it.
            </Empty>
        );
    }

    return (
        <>
            <Section title="Applications and groups" note="Restoring a group restores what was archived with it.">
                <Toolbar label="Archive">
                    <SearchField
                        label="Find in the archive"
                        placeholder="Name or path"
                        value={search}
                        onChange={setSearchText}
                    />
                </Toolbar>
                <DataTable
                    label="Archived applications and groups"
                    rows={archives.filter(({name, path}) =>
                        `${name} ${path}`.toLowerCase().includes(search.trim().toLowerCase()))}
                    identify={scope => scope.id}
                    describe={scope => scope.name}
                    order="-archived"
                    columns={[
                        {
                            key: "name",
                            label: "Name",
                            sort: scope => scope.name,
                            render: scope => {
                                const blocker: Scope | undefined = findBlocker(former, scope);

                                return (
                                    <>
                                        <span className="font-medium break-words">{scope.name}</span>
                                        {blocker !== undefined && (
                                            <span className="block text-note text-ink-mute">
                                                Restore {blocker.name} first
                                            </span>
                                        )}
                                    </>
                                );
                            },
                        },
                        {
                            key: "path",
                            label: "Path",
                            sort: scope => scope.path,
                            render: scope => <code className="font-mono text-code break-all">{scope.path}</code>,
                        },
                        {
                            key: "archived",
                            label: "Archived",
                            sort: scope => scope.archivedAt,
                            render: scope => scope.archivedAt !== undefined && <Moment at={scope.archivedAt} />,
                        },
                    ]}
                    menu={scope => manages(scope) && (
                        <>
                            <Item
                                disabled={findBlocker(former, scope) !== undefined}
                                onSelect={() => setDialogIntent({kind: "restore", scope})}
                            >
                                Restore
                            </Item>
                            <Item danger icon="remove" onSelect={() => setDialogIntent({kind: "delete", scope})}>
                                Delete
                            </Item>
                        </>
                    )}
                />
            </Section>
            {intent?.kind === "restore" && <RestoreDialog scope={intent.scope} onClose={close} />}
            {intent?.kind === "delete" && <DeleteDialog scope={intent.scope} onClose={close} />}
        </>
    );
}
